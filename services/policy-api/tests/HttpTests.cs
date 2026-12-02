using System.Net;
using System.Net.Http.Headers;
using System.Net.Http.Json;
using System.Text;
using System.Text.Json;
using Microsoft.AspNetCore.Mvc.Testing;
using Microsoft.Extensions.DependencyInjection;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

public sealed class ApiFactory : WebApplicationFactory<Program>
{
    public const string Token = "test-token-test-token-test-token-0123456789";

    public ApiFactory() : this(Token) { }

    internal ApiFactory(string token)
    {
        // Program reads these before the host is built, so environment variables are the reliable way in.
        Environment.SetEnvironmentVariable("TG_DATABASE_URL", Environment.GetEnvironmentVariable("TG_TEST_DATABASE"));
        Environment.SetEnvironmentVariable("TG_ADMIN_TOKEN", token);
        Environment.SetEnvironmentVariable("TG_CONTROLLER", "off"); // tests drive the controller themselves
        Environment.SetEnvironmentVariable("TG_INSIGHTS", "off");
        Environment.SetEnvironmentVariable("TG_COMPILER_URL", "http://compiler.invalid");
        Environment.SetEnvironmentVariable("TG_COMPILER_TOKEN", "compiler-token-compiler-token-0123456789");
    }

    protected override void ConfigureWebHost(Microsoft.AspNetCore.Hosting.IWebHostBuilder builder) =>
        builder.ConfigureServices(s => s.AddSingleton<ICompiler>(new FakeCompiler()));

    public HttpClient Authed()
    {
        var c = CreateClient();
        c.DefaultRequestHeaders.Authorization = new AuthenticationHeaderValue("Bearer", Token);
        return c;
    }
}

// The factory and the startup test both change process-wide environment variables, so they must not overlap.
[Collection("process-env")]
public class HttpTests : IClassFixture<ApiFactory>
{
    private readonly ApiFactory _f;
    public HttpTests(ApiFactory f) => _f = f;

    private static StringContent Body(string spec) =>
        new(JsonSerializer.Serialize(new { spec }), Encoding.UTF8, "application/json");

    private static string Policy(string key) =>
        $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: {key}, project: http }}\nspec: {{ type: flag }}\n";

    [NeedsDbFact]
    public async Task NoTokenOrWrongTokenIsUnauthorized()
    {
        Assert.Equal(HttpStatusCode.Unauthorized, (await _f.CreateClient().GetAsync("/v1/policies")).StatusCode);
        var c = _f.CreateClient();
        c.DefaultRequestHeaders.Authorization = new AuthenticationHeaderValue("Bearer", "nope");
        var res = await c.GetAsync("/v1/policies");
        Assert.Equal(HttpStatusCode.Unauthorized, res.StatusCode);
        var err = await res.Content.ReadFromJsonAsync<JsonElement>();
        Assert.Equal("UNAUTHENTICATED", err.GetProperty("code").GetString());
        Assert.False(string.IsNullOrEmpty(err.GetProperty("request_id").GetString()));
    }

    [NeedsDbFact]
    public async Task HealthIsOpen() =>
        Assert.Equal(HttpStatusCode.OK, (await _f.CreateClient().GetAsync("/healthz")).StatusCode);

    [NeedsDbFact]
    public async Task BadBodiesAreClientErrorsNotServerErrors()
    {
        var c = _f.Authed();
        var notJson = await c.PostAsync("/v1/policies", new StringContent("{nope", Encoding.UTF8, "application/json"));
        Assert.Equal(HttpStatusCode.BadRequest, notJson.StatusCode);
        var noSpec = await c.PostAsync("/v1/policies", new StringContent("{}", Encoding.UTF8, "application/json"));
        Assert.Equal(HttpStatusCode.BadRequest, noSpec.StatusCode);
        var wrongType = await c.PostAsync("/v1/policies", new StringContent("{\"spec\": 5}", Encoding.UTF8, "application/json"));
        Assert.Equal(HttpStatusCode.BadRequest, wrongType.StatusCode);
        var tooBig = await c.PostAsync("/v1/policies", Body(new string('a', PolicyStore.MaxSpecBytes + 10)));
        Assert.Equal(HttpStatusCode.RequestEntityTooLarge, tooBig.StatusCode);
    }

    [NeedsDbFact]
    public async Task InvalidPolicyIs422WithIssues()
    {
        var res = await _f.Authed().PostAsync("/v1/policies", Body("INVALID"));
        Assert.Equal((HttpStatusCode)422, res.StatusCode);
        var err = await res.Content.ReadFromJsonAsync<JsonElement>();
        Assert.Equal("INVALID_POLICY", err.GetProperty("code").GetString());
        Assert.Equal(3, err.GetProperty("details").GetProperty("issues")[0].GetProperty("line").GetInt32());
    }

    [NeedsDbFact]
    public async Task CreateThenRetryWithSameKeyReplaysTheAnswer()
    {
        var c = _f.Authed();
        var spec = Policy("http-" + Guid.NewGuid().ToString("N")[..8]);
        string idem = Guid.NewGuid().ToString();

        async Task<HttpResponseMessage> Send(string s)
        {
            var req = new HttpRequestMessage(HttpMethod.Post, "/v1/policies") { Content = Body(s) };
            req.Headers.Add("Idempotency-Key", idem);
            return await c.SendAsync(req);
        }

        var first = await Send(spec);
        var second = await Send(spec);
        Assert.Equal(HttpStatusCode.Created, first.StatusCode);
        Assert.Equal(HttpStatusCode.Created, second.StatusCode);
        Assert.Equal(JsonDocument.Parse(await first.Content.ReadAsStringAsync()).RootElement.GetProperty("createdAt").GetString(),
                     JsonDocument.Parse(await second.Content.ReadAsStringAsync()).RootElement.GetProperty("createdAt").GetString());

        var other = await Send(Policy("http-" + Guid.NewGuid().ToString("N")[..8]));
        Assert.Equal((HttpStatusCode)422, other.StatusCode);
    }

    [NeedsDbFact]
    public async Task PublishThenFetchTheBundle()
    {
        var c = _f.Authed();
        var project = "pub" + Guid.NewGuid().ToString("N")[..8];
        var spec = $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: r-{project}, project: {project} }}\nspec: {{ type: flag }}\n";
        Assert.Equal(HttpStatusCode.NotFound, (await c.PostAsync($"/v1/projects/{project}/environments/prod/publish", null)).StatusCode);
        Assert.Equal(HttpStatusCode.Created, (await c.PostAsync("/v1/policies", Body(spec))).StatusCode);
        Assert.Equal(HttpStatusCode.NotFound, (await c.GetAsync($"/v1/projects/{project}/environments/prod/bundle")).StatusCode);

        async Task<HttpResponseMessage> Publish(string? body = null)
        {
            var req = new HttpRequestMessage(HttpMethod.Post, $"/v1/projects/{project}/environments/prod/publish");
            if (body is not null) req.Content = new StringContent(body, Encoding.UTF8, "application/json");
            req.Headers.Add("Idempotency-Key", $"k-{project}-" + (body ?? "none"));
            return await c.SendAsync(req);
        }

        var first = await Publish();
        Assert.Equal(HttpStatusCode.Created, first.StatusCode);
        var again = await Publish();                       // same key, same request: same answer, no new version
        Assert.Equal(await first.Content.ReadAsStringAsync(), await again.Content.ReadAsStringAsync());
        var enforce = await Publish($"{{\"enforce\":[\"r-{project}\"]}}");
        Assert.Equal(2, (await enforce.Content.ReadFromJsonAsync<JsonElement>()).GetProperty("version").GetInt64());

        var bundle = await c.GetFromJsonAsync<JsonElement>($"/v1/projects/{project}/environments/prod/bundle");
        Assert.Equal(2, bundle.GetProperty("version").GetInt64());
        Assert.False(string.IsNullOrEmpty(bundle.GetProperty("signature").GetString()));

        var unknown = await c.PostAsync($"/v1/projects/{project}/environments/prod/publish", new StringContent("{\"enforce\":[\"nope\"]}", Encoding.UTF8, "application/json"));
        Assert.Equal(HttpStatusCode.BadRequest, unknown.StatusCode);
        var notJson = await c.PostAsync($"/v1/projects/{project}/environments/prod/publish", new StringContent("{nope", Encoding.UTF8, "application/json"));
        Assert.Equal(HttpStatusCode.BadRequest, notJson.StatusCode);
    }

    [NeedsDbFact]
    public async Task ATypoInAPublishBodyIsAnErrorNotASilentNothing()
    {
        var c = _f.Authed();
        var project = "typo" + Guid.NewGuid().ToString("N")[..8];
        var spec = $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: r-{project}, project: {project} }}\nspec: {{ type: flag }}\n";
        await c.PostAsync("/v1/policies", Body(spec));
        foreach (var body in new[] { "{\"enforced\":[\"x\"]}", "{\"enforce\":\"x\"}", "{\"enforce\":[null]}", "[1]" })
        {
            var res = await c.PostAsync($"/v1/projects/{project}/environments/prod/publish", new StringContent(body, Encoding.UTF8, "application/json"));
            Assert.Equal(HttpStatusCode.BadRequest, res.StatusCode);
        }
        Assert.Equal(HttpStatusCode.NotFound, (await c.GetAsync($"/v1/projects/{project}/environments/prod/bundle")).StatusCode); // nothing was published
    }

    [NeedsDbFact]
    public async Task EmptyBodyAndEmptyObjectAreTheSameRequestForIdempotency()
    {
        var c = _f.Authed();
        var project = "same" + Guid.NewGuid().ToString("N")[..8];
        var spec = $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: r-{project}, project: {project} }}\nspec: {{ type: flag }}\n";
        await c.PostAsync("/v1/policies", Body(spec));

        async Task<HttpResponseMessage> Send(string? body)
        {
            var req = new HttpRequestMessage(HttpMethod.Post, $"/v1/projects/{project}/environments/prod/publish");
            if (body is not null) req.Content = new StringContent(body, Encoding.UTF8, "application/json");
            req.Headers.Add("Idempotency-Key", "same-key-" + project);
            return await c.SendAsync(req);
        }

        var first = await Send(null);
        var second = await Send("{ }");
        var third = await Send("{\"enforce\":[],\"unenforce\":[]}");
        Assert.Equal(HttpStatusCode.Created, first.StatusCode);
        Assert.Equal(await first.Content.ReadAsStringAsync(), await second.Content.ReadAsStringAsync());
        Assert.Equal(await first.Content.ReadAsStringAsync(), await third.Content.ReadAsStringAsync());
    }

    [NeedsDbFact]
    public async Task ListAndGetWork()
    {
        var c = _f.Authed();
        var key = "http-" + Guid.NewGuid().ToString("N")[..8];
        Assert.Equal(HttpStatusCode.Created, (await c.PostAsync("/v1/policies", Body(Policy(key)))).StatusCode);
        Assert.Equal(HttpStatusCode.OK, (await c.PostAsync("/v1/policies", Body(Policy(key)))).StatusCode); // unchanged
        var list = await c.GetFromJsonAsync<JsonElement>("/v1/policies");
        Assert.Contains(list.GetProperty("items").EnumerateArray(), i => i.GetProperty("key").GetString() == key);
        Assert.Equal(HttpStatusCode.OK, (await c.GetAsync($"/v1/policies/{key}")).StatusCode);
        Assert.Equal(HttpStatusCode.NotFound, (await c.GetAsync("/v1/policies/does-not-exist")).StatusCode);
    }
}

[Collection("process-env")]
public class StartupTests
{
    [NeedsDbFact]
    public void AnEmptyOrShortAdminTokenStopsTheServer()
    {
        foreach (var token in new[] { "", "   ", "short" })
        {
            using var f = new ApiFactory(token);
            var ex = Assert.ThrowsAny<Exception>(() => f.CreateClient());
            Assert.Contains("TG_ADMIN_TOKEN", ex.ToString());
        }
        Environment.SetEnvironmentVariable("TG_ADMIN_TOKEN", ApiFactory.Token);
    }
}

public class HttpCompilerTests
{
    private sealed class Stub(HttpStatusCode code, string json) : HttpMessageHandler
    {
        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct) =>
            Task.FromResult(new HttpResponseMessage(code) { Content = new StringContent(json, Encoding.UTF8, "application/json") });
    }

    private static HttpCompiler With(HttpStatusCode code, string json) =>
        new(new HttpClient(new Stub(code, json)) { BaseAddress = new Uri("http://c") });

    [Fact]
    public async Task ReadsWhatTheGoCompilerSends()
    {
        var c = await With(HttpStatusCode.OK,
            "{\"valid\":true,\"issues\":[],\"key\":\"k1\",\"project\":\"p\",\"type\":\"flag\",\"contentHash\":\"abc\",\"specJson\":{\"a\":0.02,\"n\":2000}}")
            .CheckAsync("x");
        Assert.True(c.Valid);
        Assert.Equal("k1", c.Key);
        Assert.Equal("{\"a\":0.02,\"n\":2000}", c.SpecJson); // numbers stay numbers
    }

    [Fact]
    public async Task ReadsIssues()
    {
        var c = await With(HttpStatusCode.OK, "{\"valid\":false,\"issues\":[{\"line\":4,\"severity\":\"error\",\"message\":\"bad\"}]}").CheckAsync("x");
        Assert.False(c.Valid);
        Assert.Equal(4, c.Issues[0].Line);
    }

    [Fact]
    public async Task ACompilerErrorBecomesAnHonestBadGateway()
    {
        var err = await Assert.ThrowsAsync<UserError>(() => With(HttpStatusCode.InternalServerError, "{}").CheckAsync("x"));
        Assert.Equal(502, err.Status);
    }
}
