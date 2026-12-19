using System.Security.Claims;
using System.Security.Cryptography;
using System.Text;
using Microsoft.AspNetCore.Authentication;
using Microsoft.AspNetCore.Authentication.JwtBearer;
using Microsoft.IdentityModel.Tokens;

namespace Tollgate.PolicyApi;

/// <summary>What someone may do. Each role includes the ones before it.</summary>
public enum Role { Viewer = 1, Editor = 2, Approver = 3, Admin = 4 }

/// <summary>Who sent a request. The name goes into the audit log.</summary>
public sealed record Caller(string Name, Role Role);

/// <summary>
/// Two ways in (ADR 0020). The admin token from the settings is always an admin. When TG_OIDC_AUTHORITY is set, a token
/// from that sign-in service (Microsoft Entra ID or any OpenID Connect provider) is also accepted, and the roles in its
/// "roles" claim say what the person may do.
/// </summary>
public static class Auth
{
    private const string Item = "tg.caller";

    public static bool AddOidc(this WebApplicationBuilder builder)
    {
        var authority = builder.Configuration["TG_OIDC_AUTHORITY"];
        if (string.IsNullOrWhiteSpace(authority)) return false;
        var audience = builder.Configuration["TG_OIDC_AUDIENCE"];
        if (string.IsNullOrWhiteSpace(audience))
            throw new InvalidOperationException("Set TG_OIDC_AUDIENCE to this API's application ID. Without it a token meant for another app would be accepted.");

        builder.Services.AddAuthentication(JwtBearerDefaults.AuthenticationScheme).AddJwtBearer(o =>
        {
            o.Authority = authority;
            o.Audience = audience;
            o.MapInboundClaims = false; // keep the claim names as the provider sends them
            o.TokenValidationParameters.NameClaimType = "preferred_username";
            o.TokenValidationParameters.RoleClaimType = "roles";
            o.TokenValidationParameters.ValidAlgorithms = [SecurityAlgorithms.RsaSha256];
            o.Events = new JwtBearerEvents
            {
                OnMessageReceived = ctx =>
                {
                    if (WatchToken(ctx.Request) is { Length: > 0 } t) ctx.Token = t;
                    return Task.CompletedTask;
                },
            };
        });
        return true;
    }

    // A browser's EventSource cannot set headers, so the rollout watch stream also accepts the token as access_token.
    // It is read only for that one kind of route, because a token in a URL can end up in logs.
    private static string? WatchToken(HttpRequest r) =>
        r.Headers.Authorization.Count == 0 && (r.Path.Value ?? "").EndsWith("/watch", StringComparison.Ordinal)
            ? r.Query["access_token"].ToString() : null;

    /// <summary>Finds out who is calling, or returns null if nothing they sent can be trusted.</summary>
    public static async Task<Caller?> IdentifyAsync(HttpContext ctx, string adminToken, bool oidc)
    {
        const string prefix = "Bearer ";
        var header = ctx.Request.Headers.Authorization.ToString();
        var given = header.StartsWith(prefix, StringComparison.Ordinal) ? header[prefix.Length..] : WatchToken(ctx.Request) ?? "";
        if (given.Length == 0) return null;
        if (CryptographicOperations.FixedTimeEquals(SHA256.HashData(Encoding.UTF8.GetBytes(given)), SHA256.HashData(Encoding.UTF8.GetBytes(adminToken))))
            return new Caller("admin", Role.Admin);
        if (!oidc) return null;
        var result = await ctx.AuthenticateAsync(JwtBearerDefaults.AuthenticationScheme);
        return result.Succeeded ? FromClaims(result.Principal) : null;
    }

    /// <summary>The highest Tollgate role in the token. Role 0 means signed in, but not allowed to do anything.</summary>
    public static Caller FromClaims(ClaimsPrincipal user)
    {
        var role = (Role)0;
        foreach (var c in user.FindAll("roles"))
            if (c.Value.StartsWith("Tollgate.", StringComparison.Ordinal)
                && Enum.TryParse<Role>(c.Value["Tollgate.".Length..], out var r) && Enum.IsDefined(r) && r > role)
                role = r;
        // People have a user name. A pipeline signing in as itself has only its application or object ID.
        var name = user.FindFirst("preferred_username")?.Value ?? user.FindFirst("azp")?.Value ?? user.FindFirst("sub")?.Value ?? "unknown";
        return new Caller(name, role);
    }

    /// <summary>
    /// The least role a request needs, from its method and path. A change to production can need more, which the handler
    /// checks once it knows the environment. A write that is not listed here needs an admin.
    /// </summary>
    public static Role Needed(string method, string path)
    {
        var p = path.TrimEnd('/');
        if (p.StartsWith("/v1/keys", StringComparison.Ordinal) || p.EndsWith("/keys", StringComparison.Ordinal) || p == "/v1/members")
            return Role.Admin;
        if (HttpMethods.IsGet(method) || HttpMethods.IsHead(method)) return Role.Viewer;
        if (p == "/v1/changes" || p == "/v1/rollouts" || p.StartsWith("/v1/rollouts/", StringComparison.Ordinal)
            || p == "/v1/policies" || p.StartsWith("/v1/policies/", StringComparison.Ordinal) || p.EndsWith("/publish", StringComparison.Ordinal))
            return Role.Editor;
        return Role.Admin;
    }

    public static void Set(HttpContext ctx, Caller caller) => ctx.Items[Item] = caller;
    public static Caller Caller(this HttpContext ctx) => (Caller)ctx.Items[Item]!;

    /// <summary>Stops a change to production by someone below approver.</summary>
    public static void RequireApproverInProd(this HttpContext ctx, string environment)
    {
        if (environment == "prod" && ctx.Caller().Role < Role.Approver)
            throw new UserError("FORBIDDEN", "Changing what runs in production needs the approver role.", 403);
    }
}
