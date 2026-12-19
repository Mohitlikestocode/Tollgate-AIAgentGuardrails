using System.IdentityModel.Tokens.Jwt;
using System.Net;
using System.Net.Http.Headers;
using System.Net.Http.Json;
using System.Security.Claims;
using System.Security.Cryptography;
using System.Text.Json;
using Microsoft.AspNetCore.Authentication.JwtBearer;
using Microsoft.AspNetCore.Mvc.Testing;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.IdentityModel.Protocols;
using Microsoft.IdentityModel.Protocols.OpenIdConnect;
using Microsoft.IdentityModel.Tokens;
using Tollgate.PolicyApi;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

/// <summary>The API as it runs with a sign-in service, except that the service's public key is handed to it directly.</summary>
public sealed class OidcFactory : IDisposable
{
    public const string Issuer = "https://login.test/tenant/v2.0", Audience = "api://tollgate-test";
    public readonly RsaSecurityKey Key = new(RSA.Create(2048));
    public readonly WebApplicationFactory<Program> App;
    private readonly ApiFactory _base = new();

    public OidcFactory()
    {
        App = _base.WithWebHostBuilder(b => b.ConfigureServices(s => s.PostConfigure<JwtBearerOptions>(JwtBearerDefaults.AuthenticationScheme, o =>
        {
            var config = new OpenIdConnectConfiguration { Issuer = Issuer };
            config.SigningKeys.Add(Key);
            o.ConfigurationManager = new StaticConfigurationManager<OpenIdConnectConfiguration>(config); // no call to the sign-in service
        })));
        // Program reads its settings before the host is built, so they go in as environment variables, only while it starts.
        Environment.SetEnvironmentVariable("TG_OIDC_AUTHORITY", Issuer);
        Environment.SetEnvironmentVariable("TG_OIDC_AUDIENCE", Audience);
        try { App.CreateClient().Dispose(); }
        finally
        {
            Environment.SetEnvironmentVariable("TG_OIDC_AUTHORITY", null);
            Environment.SetEnvironmentVariable("TG_OIDC_AUDIENCE", null);
        }
    }

    public string Token(string? role, string audience = Audience, string issuer = Issuer, int minutes = 10, SecurityKey? key = null)
    {
        var claims = new List<Claim> { new("preferred_username", "asha@example.com") };
        if (role is not null) claims.Add(new("roles", role));
        var now = DateTime.UtcNow;
        return new JwtSecurityTokenHandler().WriteToken(new JwtSecurityToken(issuer, audience, claims, now.AddHours(-1), now.AddMinutes(minutes),
            new SigningCredentials(key ?? Key, SecurityAlgorithms.RsaSha256)));
    }

    public void Dispose() { App.Dispose(); _base.Dispose(); }
}

public class AuthTests
{
    [Theory]
    [InlineData("GET", "/v1/rollouts", Role.Viewer)]
    [InlineData("GET", "/v1/keys", Role.Admin)]
    [InlineData("GET", "/v1/projects/p/environments/dev/keys", Role.Admin)]
    [InlineData("POST", "/v1/keys", Role.Admin)]
    [InlineData("POST", "/v1/keys/x/revoke", Role.Admin)]
    [InlineData("POST", "/v1/policies", Role.Editor)]
    [InlineData("POST", "/v1/rollouts/x:rollback", Role.Editor)]
    [InlineData("POST", "/v1/projects/p/environments/dev/publish", Role.Editor)]
    [InlineData("POST", "/v1/something-new", Role.Admin)]
    public void EveryRouteHasALeastRole(string method, string path, Role needed) => Assert.Equal(needed, Auth.Needed(method, path));

    [Theory]
    [InlineData(new[] { "Tollgate.Viewer", "Tollgate.Approver" }, Role.Approver)]
    [InlineData(new[] { "Admin", "Other.Admin", "Tollgate.99", "Tollgate.admin" }, (Role)0)]
    public void OnlyTollgateRolesCount(string[] roles, Role expected) =>
        Assert.Equal(expected, Auth.FromClaims(new ClaimsPrincipal(new ClaimsIdentity(roles.Select(r => new Claim("roles", r))))).Role);

    private static async Task<HttpStatusCode> Send(OidcFactory f, string token, HttpMethod method, string path, object? body = null)
    {
        using var client = f.App.CreateClient();
        var req = new HttpRequestMessage(method, path) { Content = body is null ? null : JsonContent.Create(body) };
        req.Headers.Authorization = new AuthenticationHeaderValue("Bearer", token);
        return (await client.SendAsync(req)).StatusCode;
    }

    [NeedsDbFact]
    public async Task ASignedInPersonGetsOnlyWhatTheirRoleAllows()
    {
        using var f = new OidcFactory();
        Assert.Equal(HttpStatusCode.OK, await Send(f, f.Token("Tollgate.Viewer"), HttpMethod.Get, "/v1/policies"));
        Assert.Equal(HttpStatusCode.Forbidden, await Send(f, f.Token("Tollgate.Viewer"), HttpMethod.Post, "/v1/policies", new { spec = "x" }));
        Assert.Equal(HttpStatusCode.Forbidden, await Send(f, f.Token("Tollgate.Editor"), HttpMethod.Post, "/v1/projects/p/environments/prod/publish"));
        Assert.Equal(HttpStatusCode.Forbidden, await Send(f, f.Token("Tollgate.Editor"), HttpMethod.Post, "/v1/rollouts", new { policyKey = "k", version = 1, env = "prod" }));
        Assert.Equal(HttpStatusCode.Forbidden, await Send(f, f.Token("Tollgate.Approver"), HttpMethod.Get, "/v1/keys?env=prod"));
        Assert.Equal(HttpStatusCode.Forbidden, await Send(f, f.Token(null), HttpMethod.Get, "/v1/policies")); // signed in, no role
        Assert.Equal(HttpStatusCode.OK, await Send(f, ApiFactory.Token, HttpMethod.Get, "/v1/keys?env=prod"));
    }

    [NeedsDbFact]
    public async Task ATokenThatIsNotForThisApiIsRefused()
    {
        using var f = new OidcFactory();
        var admin = "Tollgate.Admin";
        foreach (var bad in new[]
        {
            f.Token(admin, audience: "api://another-app"),
            f.Token(admin, issuer: "https://login.test/another-tenant/v2.0"),
            f.Token(admin, minutes: -10),
            f.Token(admin, key: new RsaSecurityKey(RSA.Create(2048))),
            "not-a-token",
        })
            Assert.Equal(HttpStatusCode.Unauthorized, await Send(f, bad, HttpMethod.Get, "/v1/policies"));
    }

    [NeedsDbFact]
    public async Task TheSignedInNameIsWhoTheApiSaysYouAre()
    {
        using var f = new OidcFactory();
        using var client = f.App.CreateClient();
        client.DefaultRequestHeaders.Authorization = new AuthenticationHeaderValue("Bearer", f.Token("Tollgate.Editor"));
        var user = (await client.GetFromJsonAsync<JsonElement>("/v1/overview?env=dev")).GetProperty("user");
        Assert.Equal(("asha@example.com", "editor"), (user.GetProperty("name").GetString(), user.GetProperty("role").GetString()));
    }
}
