using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Npgsql;
using Tollgate.PolicyApi;

// `dotnet Tollgate.PolicyApi.dll healthcheck`: lets a container with no curl check itself. Exit code 0 means healthy.
if (args.Length > 0 && args[0] == "healthcheck")
{
    var listen = (Environment.GetEnvironmentVariable("ASPNETCORE_URLS") ?? "http://127.0.0.1:8080").Split(';')[0]
        .Replace("0.0.0.0", "127.0.0.1").Replace("+", "127.0.0.1").Replace("*", "127.0.0.1");
    try
    {
        using var probe = new HttpClient { Timeout = TimeSpan.FromSeconds(3) };
        return (await probe.GetAsync(listen.TrimEnd('/') + "/healthz")).IsSuccessStatusCode ? 0 : 1;
    }
    catch { return 1; }
}

var builder = WebApplication.CreateBuilder(args);

var connString = builder.Configuration["TG_DATABASE_URL"]
    ?? throw new InvalidOperationException("Set TG_DATABASE_URL to a Postgres connection string.");
var adminToken = builder.Configuration["TG_ADMIN_TOKEN"];
// An empty token would let every request in, because a missing header also hashes to "".
if (string.IsNullOrWhiteSpace(adminToken) || adminToken.Length < 32)
    throw new InvalidOperationException("Set TG_ADMIN_TOKEN to a secret of at least 32 characters.");
var compilerUrl = builder.Configuration["TG_COMPILER_URL"]
    ?? throw new InvalidOperationException("Set TG_COMPILER_URL, for example http://127.0.0.1:8081.");
// The compiler signs whatever it is asked to, so it only talks to callers that hold this token.
var compilerToken = builder.Configuration["TG_COMPILER_TOKEN"];
if (string.IsNullOrWhiteSpace(compilerToken) || compilerToken.Length < 32)
    throw new InvalidOperationException("Set TG_COMPILER_TOKEN to the same secret the compiler uses, at least 32 characters.");

const int MaxRequestBytes = 256 * 1024;

var dataSource = NpgsqlDataSource.Create(connString);
builder.Services.AddSingleton(dataSource);
builder.Services.AddSingleton<Db>();
builder.Services.AddHttpClient<ICompiler, HttpCompiler>(c =>
{
    c.BaseAddress = new Uri(compilerUrl);
    c.Timeout = TimeSpan.FromSeconds(10);
    c.DefaultRequestHeaders.Authorization = new System.Net.Http.Headers.AuthenticationHeaderValue("Bearer", compilerToken);
});
var oidc = builder.AddOidc();
builder.Services.AddSingleton<PolicyStore>();
// The rollout watch stream takes the token in the URL, so the line that logs each request's URL must not be written.
builder.Logging.AddFilter("Microsoft.AspNetCore.Hosting.Diagnostics", LogLevel.Warning);
builder.Services.AddSingleton<Publisher>();
builder.Services.AddSingleton<RolloutEngine>();
builder.Services.AddSingleton<ConsoleStore>();

// The rollout controller needs the canary judge. Without TG_JUDGE_URL rollouts still work, but only people move them.
var judgeUrl = builder.Configuration["TG_JUDGE_URL"];
if (!string.IsNullOrWhiteSpace(judgeUrl))
{
    var judgeToken = builder.Configuration["TG_JUDGE_TOKEN"];
    if (string.IsNullOrWhiteSpace(judgeToken) || judgeToken.Length < 32)
        throw new InvalidOperationException("Set TG_JUDGE_TOKEN to the secret the canary judge uses, at least 32 characters.");
    builder.Services.AddHttpClient<IJudge, HttpJudge>(c =>
    {
        c.BaseAddress = new Uri(judgeUrl);
        c.Timeout = TimeSpan.FromSeconds(15);
        c.DefaultRequestHeaders.Authorization = new System.Net.Http.Headers.AuthenticationHeaderValue("Bearer", judgeToken);
    });
    // These are chosen intervals, not measured values. Tests and demos shorten them.
    var tick = TimeSpan.FromMilliseconds(double.Parse(builder.Configuration["TG_CONTROLLER_TICK_MS"] ?? "2000"));
    var every = TimeSpan.FromMilliseconds(double.Parse(builder.Configuration["TG_CONTROLLER_EVALUATE_MS"] ?? "10000"));
    var stall = TimeSpan.FromHours(double.Parse(builder.Configuration["TG_CONTROLLER_STALL_HOURS"] ?? "24"));
    builder.Services.AddSingleton(new ControllerOptions(tick, every, stall));
    builder.Services.AddHostedService<RolloutController>();
}
else if (!string.Equals(builder.Configuration["TG_CONTROLLER"], "off", StringComparison.OrdinalIgnoreCase))
{
    // No judge: the controller still runs, but a rule with checks only waits, and is paused if it waits too long.
    builder.Services.AddSingleton<IJudge, NoJudge>();
    builder.Services.AddSingleton(new ControllerOptions(TimeSpan.FromSeconds(2), TimeSpan.FromSeconds(10)));
    builder.Services.AddHostedService<RolloutController>();
}
// Change Insights. TG_RANKER_URL points at the trained ranker (python -m tollgate_ranker.serve). Without it a simple rule orders the suspects.
var rankerUrl = builder.Configuration["TG_RANKER_URL"];
if (!string.IsNullOrWhiteSpace(rankerUrl))
{
    var rankerToken = builder.Configuration["TG_RANKER_TOKEN"];
    builder.Services.AddHttpClient<IRanker, HttpRanker>(c =>
    {
        c.BaseAddress = new Uri(rankerUrl);
        c.Timeout = TimeSpan.FromSeconds(10);
        if (!string.IsNullOrEmpty(rankerToken)) c.DefaultRequestHeaders.Authorization = new System.Net.Http.Headers.AuthenticationHeaderValue("Bearer", rankerToken);
    });
}
else builder.Services.AddSingleton<IRanker, RuleRanker>();
builder.Services.AddSingleton<InsightsStore>();
if (!string.Equals(builder.Configuration["TG_INSIGHTS"], "off", StringComparison.OrdinalIgnoreCase))
{
    var insightsTick = TimeSpan.FromSeconds(double.Parse(builder.Configuration["TG_INSIGHTS_TICK_SECONDS"] ?? "60"));
    builder.Services.AddHostedService(sp => new IncidentWorker(sp.GetRequiredService<NpgsqlDataSource>(), sp.GetRequiredService<InsightsStore>(), insightsTick, sp.GetRequiredService<ILogger<IncidentWorker>>()));
}
builder.Services.AddSingleton<KeyStore>();
builder.Services.AddSingleton<DecisionStore>();
builder.WebHost.ConfigureKestrel(k => k.Limits.MaxRequestBodySize = MaxRequestBytes);

var app = builder.Build();

await Migrator.RunAsync(dataSource);
await RoleCheck.RefuseRelayMembershipAsync(dataSource, builder.Configuration["TG_ALLOW_RELAY_MEMBER"] == "1");

// One error shape everywhere: code, message, request_id (SPEC section 6). Details is added when useful.
static IResult Error(HttpContext ctx, int status, string code, string message, object? details = null) =>
    Results.Json(new { code, message, request_id = ctx.TraceIdentifier, details }, statusCode: status);

app.Use(async (ctx, next) =>
{
    try { await next(); }
    catch (UserError e) { await Error(ctx, e.Status, e.Code, e.Message, e.Details).ExecuteAsync(ctx); }
    catch (JsonException) { await Error(ctx, 400, "INVALID_REQUEST", "The request body is not valid JSON.").ExecuteAsync(ctx); }
    catch (BadHttpRequestException e) { await Error(ctx, e.StatusCode, "INVALID_REQUEST", "The request was refused: it is malformed or too large.").ExecuteAsync(ctx); }
    catch (Exception e) when (e is not OperationCanceledException)
    {
        app.Logger.LogError(e, "Unhandled error for request {RequestId}", ctx.TraceIdentifier);
        await Error(ctx, 500, "INTERNAL", "Something went wrong on our side. Quote the request id if you contact support.").ExecuteAsync(ctx);
    }
});

app.MapGet("/healthz", () => Results.Ok(new { status = "ok" }));

var v1 = app.MapGroup("/v1");

// Sign-in and roles (ADR 0020). The check runs before every /v1 handler.
v1.AddEndpointFilter(async (inv, next) =>
{
    var ctx = inv.HttpContext;
    var caller = await Auth.IdentifyAsync(ctx, adminToken, oidc);
    if (caller is null) return Error(ctx, 401, "UNAUTHENTICATED", "Send your token as 'Authorization: Bearer <token>'.");
    var needed = Auth.Needed(ctx.Request.Method, ctx.Request.Path.Value ?? "");
    if (caller.Role < needed) return Error(ctx, 403, "FORBIDDEN", $"This needs the {needed.ToString().ToLowerInvariant()} role.");
    Auth.Set(ctx, caller);
    return await next(inv);
});

v1.MapConsoleApi();

// Create a rule or add a new version. Body: { "spec": "<policy YAML>" }.
v1.MapPost("/policies", async (HttpContext ctx, PolicyStore store, Db db, CancellationToken ct) =>
{
    using var reader = new StreamReader(ctx.Request.Body, Encoding.UTF8);
    var raw = await reader.ReadToEndAsync(ct);
    using var body = JsonDocument.Parse(raw);
    if (body.RootElement.ValueKind != JsonValueKind.Object
        || !body.RootElement.TryGetProperty("spec", out var specEl) || specEl.ValueKind != JsonValueKind.String)
        throw new UserError("INVALID_REQUEST", "Send a JSON body like {\"spec\": \"<policy YAML>\"}.");
    var spec = specEl.GetString()!;

    // Ask the compiler first, outside any database transaction, so a slow check never holds a lock.
    var check = await store.CheckAsync(spec, ct);

    var web = new JsonSerializerOptions(JsonSerializerDefaults.Web);
    return await WriteOnce(ctx, db, raw, async conn =>
    {
        var version = await PolicyStore.CreateVersionAsync(conn, Db.DefaultTenant, spec, check, ctx.Caller().Name, ct);
        return (version.Created ? 201 : 200, JsonSerializer.Serialize(version, web));
    }, ct);
});

// Publish the latest version of every rule in a project to one environment as a signed bundle.
// Body (optional): { "enforce": ["rule-key"], "unenforce": ["rule-key"] }. Rules start watched only (shadow).
v1.MapPost("/projects/{project}/environments/{env}/publish", async (string project, string env, HttpContext ctx, Publisher publisher, Db db, CancellationToken ct) =>
{
    using var reader = new StreamReader(ctx.Request.Body, Encoding.UTF8);
    var raw = await reader.ReadToEndAsync(ct);
    // A misspelt field such as "enforced" must be an error, not a silent "enforce nothing".
    var strict = new JsonSerializerOptions(JsonSerializerDefaults.Web) { UnmappedMemberHandling = System.Text.Json.Serialization.JsonUnmappedMemberHandling.Disallow };
    PublishRequest req;
    try
    {
        req = string.IsNullOrWhiteSpace(raw)
            ? new PublishRequest(null, null)
            : JsonSerializer.Deserialize<PublishRequest>(raw, strict) ?? throw new UserError("INVALID_REQUEST", "The request body must be a JSON object.");
    }
    catch (JsonException)
    {
        throw new UserError("INVALID_REQUEST", "The body must look like {\"enforce\": [\"rule-key\"], \"unenforce\": [\"rule-key\"]}, with no other fields.");
    }
    if ((req.Enforce ?? []).Concat(req.Unenforce ?? []).Any(k => k is null))
        throw new UserError("INVALID_REQUEST", "Rule keys cannot be null.");
    // Publishing changes what an environment runs, so production needs an approver.
    ctx.RequireApproverInProd(env);
    // The idempotency hash covers the meaning of the request, not its spelling: an empty body, {} and { } are the same.
    var normalised = JsonSerializer.Serialize(new { enforce = (req.Enforce ?? []).Distinct().Order().ToArray(), unenforce = (req.Unenforce ?? []).Distinct().Order().ToArray() });
    return await WriteOnce(ctx, db, normalised, conn => publisher.PublishAsync(conn, Db.DefaultTenant, project, env, req, ctx.Caller().Name, ct), ct);
});

// The newest signed bundle, in the shape clients verify: bundle (base64), hash, signature.
v1.MapGet("/projects/{project}/environments/{env}/bundle", async (string project, string env, HttpContext ctx, Publisher publisher, CancellationToken ct) =>
    await publisher.LatestAsync(Db.DefaultTenant, project, env, ct) is { } b
        ? Results.Ok(new { tenantId = b.TenantId, environmentId = b.EnvironmentId, version = b.Version, keyId = b.KeyId, hash = b.Hash, signature = b.Signature, bundle = b.Bundle, createdAt = b.CreatedAt })
        : Error(ctx, 404, "NOT_FOUND", $"Nothing has been published to {project}/{env} yet."));

// SDK keys. The secret is in the answer to create and never again. Creating a key is not idempotent on purpose:
// replaying a saved answer would mean keeping the secret in the database. A retry makes a second key; revoke the extra one.
v1.MapPost("/projects/{project}/environments/{env}/keys", async (string project, string env, HttpContext ctx, KeyStore keys, CancellationToken ct) =>
{
    using var reader = new StreamReader(ctx.Request.Body, Encoding.UTF8);
    var raw = await reader.ReadToEndAsync(ct);
    string? name;
    try { name = JsonDocument.Parse(raw).RootElement.TryGetProperty("name", out var n) && n.ValueKind == JsonValueKind.String ? n.GetString() : null; }
    catch (JsonException) { name = null; }
    if (name is null) throw new UserError("INVALID_REQUEST", "Send a JSON body like {\"name\": \"checkout-gateway\"}.");
    var created = await keys.CreateAsync(Db.DefaultTenant, project, env, name, ctx.Caller().Name, ct);
    ctx.Response.Headers.CacheControl = "no-store";
    return Results.Json(created, new JsonSerializerOptions(JsonSerializerDefaults.Web), statusCode: 201);
});

v1.MapGet("/projects/{project}/environments/{env}/keys", async (string project, string env, KeyStore keys, CancellationToken ct) =>
    Results.Ok(new { items = await keys.ListAsync(Db.DefaultTenant, project, env, ct) }));

v1.MapPost("/keys/{id:guid}/revoke", async (Guid id, HttpContext ctx, KeyStore keys, CancellationToken ct) =>
    await keys.RevokeAsync(Db.DefaultTenant, id, ctx.Caller().Name, ct)
        ? Results.NoContent()
        : Error(ctx, 404, "NOT_FOUND", "There is no such key."));

// The decision log. Newest first. With after_id it returns newer rows, oldest first, so a tail can keep asking.
v1.MapGet("/decisions", async (HttpContext ctx, DecisionStore store, CancellationToken ct) =>
{
    var q = ctx.Request.Query;
    string Need(string k) => q[k].ToString() is { Length: > 0 } v ? v : throw new UserError("INVALID_REQUEST", $"The {k} query parameter is required.");
    string? Opt(string k) => q[k].ToString() is { Length: > 0 } v ? v : null;
    long? Num(string k) => Opt(k) is { } v ? (long.TryParse(v, out var n) && n >= 0 ? n : throw new UserError("INVALID_REQUEST", $"{k} must be a whole number.")) : null;
    var limit = Num("limit") is { } l ? (int)Math.Min(l, int.MaxValue) : 100;
    var rows = await store.QueryAsync(Db.DefaultTenant,
        new DecisionQuery(Need("project"), Need("env"), Opt("agent"), Opt("tool"), Opt("outcome"), Opt("mode"), Num("after_id"), Num("before_id"), limit), ct);
    return Results.Ok(new { items = rows });
});

// Runs a write once. With an Idempotency-Key, a retry gets the first answer back and the work is not repeated.
// The hash covers method, path and body, so one key cannot be reused for a different request.
static async Task<IResult> WriteOnce(HttpContext ctx, Db db, string rawBody, Func<NpgsqlConnection, Task<(int, string)>> write, CancellationToken ct)
{
    var idem = ctx.Request.Headers["Idempotency-Key"].ToString();
    (int Status, string Body) result;
    if (idem.Length == 0)
        result = await db.InTenantAsync(Db.DefaultTenant, write, ct);
    else
    {
        var requestHash = Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes($"{ctx.Request.Method}\n{ctx.Request.Path}\n{rawBody}")));
        result = await Idempotency.RunAsync(db, Db.DefaultTenant, idem, requestHash, write, ct);
    }
    return Results.Text(result.Body, "application/json", statusCode: result.Status);
}

app.Run();
return 0;

public partial class Program;
