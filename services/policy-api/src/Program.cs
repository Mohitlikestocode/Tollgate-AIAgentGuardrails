using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Npgsql;
using Tollgate.PolicyApi;

var builder = WebApplication.CreateBuilder(args);

var connString = builder.Configuration["TG_DATABASE_URL"]
    ?? throw new InvalidOperationException("Set TG_DATABASE_URL to a Postgres connection string.");
var adminToken = builder.Configuration["TG_ADMIN_TOKEN"];
// An empty token would let every request in, because a missing header also hashes to "".
if (string.IsNullOrWhiteSpace(adminToken) || adminToken.Length < 32)
    throw new InvalidOperationException("Set TG_ADMIN_TOKEN to a secret of at least 32 characters. Lite mode uses one admin token until login arrives in Phase 2.");
var compilerUrl = builder.Configuration["TG_COMPILER_URL"]
    ?? throw new InvalidOperationException("Set TG_COMPILER_URL, for example http://127.0.0.1:8081.");

const int MaxRequestBytes = 256 * 1024;

var dataSource = NpgsqlDataSource.Create(connString);
builder.Services.AddSingleton(dataSource);
builder.Services.AddSingleton<Db>();
builder.Services.AddHttpClient<ICompiler, HttpCompiler>(c =>
{
    c.BaseAddress = new Uri(compilerUrl);
    c.Timeout = TimeSpan.FromSeconds(10);
});
builder.Services.AddSingleton<PolicyStore>();
builder.WebHost.ConfigureKestrel(k => k.Limits.MaxRequestBodySize = MaxRequestBytes);

var app = builder.Build();

await Migrator.RunAsync(dataSource);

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

// Lite mode auth: one bearer token. TODO(phase-2): OIDC and roles behind IAuthorizer (ADR 0008).
v1.AddEndpointFilter(async (inv, next) =>
{
    var header = inv.HttpContext.Request.Headers.Authorization.ToString();
    const string prefix = "Bearer ";
    var given = header.StartsWith(prefix, StringComparison.Ordinal) ? header[prefix.Length..] : "";
    var ok = CryptographicOperations.FixedTimeEquals(
        SHA256.HashData(Encoding.UTF8.GetBytes(given)), SHA256.HashData(Encoding.UTF8.GetBytes(adminToken)));
    return ok ? await next(inv) : Error(inv.HttpContext, 401, "UNAUTHENTICATED", "Send your admin token as 'Authorization: Bearer <token>'.");
});

v1.MapGet("/policies", async (PolicyStore store, CancellationToken ct) =>
    Results.Ok(new { items = await store.ListAsync(Db.DefaultTenant, ct) }));

v1.MapGet("/policies/{key}", async (string key, HttpContext ctx, PolicyStore store, CancellationToken ct) =>
    await store.GetAsync(Db.DefaultTenant, key, ct) is { } p
        ? Results.Ok(p)
        : Error(ctx, 404, "NOT_FOUND", $"There is no rule called '{key}'."));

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
    async Task<(int, string)> Write(NpgsqlConnection conn)
    {
        // TODO(phase-2): the author is the signed-in user once login exists.
        var version = await PolicyStore.CreateVersionAsync(conn, Db.DefaultTenant, spec, check, "admin", ct);
        return (version.Created ? 201 : 200, JsonSerializer.Serialize(version, web));
    }

    var idem = ctx.Request.Headers["Idempotency-Key"].ToString();
    (int Status, string Body) result;
    if (idem.Length == 0)
        result = await db.InTenantAsync(Db.DefaultTenant, Write, ct);
    else
    {
        // The hash covers method, path and body, so a key cannot be reused for a different request.
        var requestHash = Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes($"{ctx.Request.Method}\n{ctx.Request.Path}\n{raw}")));
        result = await Idempotency.RunAsync(db, Db.DefaultTenant, idem, requestHash, Write, ct);
    }
    return Results.Text(result.Body, "application/json", statusCode: result.Status);
});

app.Run();

public partial class Program;
