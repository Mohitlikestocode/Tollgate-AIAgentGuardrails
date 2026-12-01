using System.Text.Json;
using Npgsql;
using NpgsqlTypes;

namespace Tollgate.PolicyApi;

public sealed record PolicyVersion(string Key, string Project, string Type, int Version, string ContentHash, string Author, DateTimeOffset CreatedAt, bool Created);

public sealed record PolicySummary(string Key, string Project, string Type, int LatestVersion, DateTimeOffset UpdatedAt);

public sealed record PolicyDetail(string Key, string Project, string Type, IReadOnlyList<PolicyVersionRow> Versions);

public sealed record PolicyVersionRow(int Version, string ContentHash, string Author, DateTimeOffset CreatedAt, string SpecYaml);

/// <summary>A problem the caller can fix. Mapped to a 4xx response with a plain message.</summary>
public sealed class UserError(string code, string message, int status = 400, object? details = null) : Exception(message)
{
    public string Code { get; } = code;
    public int Status { get; } = status;
    public object? Details { get; } = details;
}

public sealed class PolicyStore(Db db, ICompiler compiler)
{
    /// <summary>The largest policy text we accept. The compiler enforces the same limit.</summary>
    public const int MaxSpecBytes = 64 * 1024;

    private static readonly string[] Environments = ["dev", "staging", "prod"];

    /// <summary>Checks the policy with the compiler, then stores it. Use this when there is no Idempotency-Key.</summary>
    public async Task<PolicyVersion> CreateVersionAsync(Guid tenant, string yaml, string author, CancellationToken ct = default)
    {
        var check = await CheckAsync(yaml, ct);
        return await db.InTenantAsync(tenant, conn => CreateVersionAsync(conn, tenant, yaml, check, author, ct), ct);
    }

    /// <summary>Asks the compiler. An invalid policy becomes a 422 with the list of issues, and nothing is stored.</summary>
    public async Task<CheckResult> CheckAsync(string yaml, CancellationToken ct = default)
    {
        if (System.Text.Encoding.UTF8.GetByteCount(yaml) > MaxSpecBytes)
            throw new UserError("INVALID_POLICY", $"The policy is larger than {MaxSpecBytes / 1024} KB.", 413);
        var check = await compiler.CheckAsync(yaml, ct);
        if (!check.Valid)
            throw new UserError("INVALID_POLICY", "The policy has problems. Fix them and try again.", 422, new { issues = check.Issues });
        return check;
    }

    /// <summary>
    /// Stores a new immutable version inside a transaction the caller already opened for this tenant.
    /// Sending the same text again returns the latest version unchanged. The outbox row and the audit
    /// row are written in the same transaction.
    /// </summary>
    public static async Task<PolicyVersion> CreateVersionAsync(NpgsqlConnection conn, Guid tenant, string yaml, CheckResult check, string author, CancellationToken ct)
    {
        var projectId = await Scalar<Guid>(conn,
            "INSERT INTO projects (id, tenant_id, name) VALUES (@id, @t, @n) ON CONFLICT (tenant_id, name) DO UPDATE SET name = EXCLUDED.name RETURNING id",
            ct, ("id", Guid.NewGuid()), ("t", tenant), ("n", check.Project));

        foreach (var env in Environments)
            await Run(conn, "INSERT INTO environments (id, tenant_id, project_id, name) VALUES (@id, @t, @p, @n) ON CONFLICT DO NOTHING",
                ct, ("id", Guid.NewGuid()), ("t", tenant), ("p", projectId), ("n", env));

        // The upsert locks the guardrail row until commit, so two writers cannot pick the same version number.
        var (guardrailId, existingType, existingProject) = await QueryOne(conn,
            "WITH up AS (INSERT INTO guardrails (id, tenant_id, project_id, key, type) VALUES (@id, @t, @p, @k, @ty) " +
            "ON CONFLICT (tenant_id, key) DO UPDATE SET key = EXCLUDED.key RETURNING id, type, project_id) " +
            "SELECT up.id, up.type, pr.name FROM up JOIN projects pr ON pr.id = up.project_id",
            r => (r.GetGuid(0), r.GetString(1), r.GetString(2)), ct,
            ("id", Guid.NewGuid()), ("t", tenant), ("p", projectId), ("k", check.Key), ("ty", check.Type));

        if (existingProject != check.Project)
            throw new UserError("KEY_IN_USE", $"The key '{check.Key}' already belongs to project '{existingProject}'. Keys are unique across your workspace.", 409);
        if (existingType != check.Type)
            throw new UserError("TYPE_CHANGE", $"'{check.Key}' is a {existingType} rule. A rule cannot change type. Create a new key instead.", 409);

        var latest = await QueryOptional(conn,
            "SELECT version, content_hash, author, created_at FROM guardrail_versions WHERE guardrail_id = @g ORDER BY version DESC LIMIT 1",
            r => (Version: r.GetInt32(0), Hash: r.GetString(1), Author: r.GetString(2), At: r.GetFieldValue<DateTimeOffset>(3)), ct,
            ("g", guardrailId));

        if (latest is { } l && l.Hash == check.ContentHash)
            return new PolicyVersion(check.Key, check.Project, check.Type, l.Version, l.Hash, l.Author, l.At, Created: false);

        var next = (latest?.Version ?? 0) + 1;
        var now = DateTimeOffset.UtcNow;

        await using (var ins = new NpgsqlCommand(
            "INSERT INTO guardrail_versions (id, tenant_id, guardrail_id, version, spec_yaml, spec_json, content_hash, author, created_at) " +
            "VALUES (@id, @t, @g, @v, @y, @j, @h, @a, @c)", conn))
        {
            ins.Parameters.AddWithValue("id", Guid.NewGuid());
            ins.Parameters.AddWithValue("t", tenant);
            ins.Parameters.AddWithValue("g", guardrailId);
            ins.Parameters.AddWithValue("v", next);
            ins.Parameters.AddWithValue("y", yaml);
            ins.Parameters.Add(new NpgsqlParameter("j", NpgsqlDbType.Jsonb) { Value = check.SpecJson });
            ins.Parameters.AddWithValue("h", check.ContentHash);
            ins.Parameters.AddWithValue("a", author);
            ins.Parameters.AddWithValue("c", now);
            await ins.ExecuteNonQueryAsync(ct);
        }

        var payload = JsonSerializer.Serialize(new { key = check.Key, project = check.Project, version = next, contentHash = check.ContentHash });
        await using (var ob = new NpgsqlCommand("INSERT INTO outbox (tenant_id, topic, payload) VALUES (@t, 'policy.version.created', @p)", conn))
        {
            ob.Parameters.AddWithValue("t", tenant);
            ob.Parameters.Add(new NpgsqlParameter("p", NpgsqlDbType.Jsonb) { Value = payload });
            await ob.ExecuteNonQueryAsync(ct);
        }

        await using (var au = new NpgsqlCommand("INSERT INTO audit_log (tenant_id, actor, action, target, detail) VALUES (@t, @a, 'policy.version.create', @k, @d)", conn))
        {
            au.Parameters.AddWithValue("t", tenant);
            au.Parameters.AddWithValue("a", author);
            au.Parameters.AddWithValue("k", check.Key);
            au.Parameters.Add(new NpgsqlParameter("d", NpgsqlDbType.Jsonb) { Value = JsonSerializer.Serialize(new { version = next, contentHash = check.ContentHash }) });
            await au.ExecuteNonQueryAsync(ct);
        }

        return new PolicyVersion(check.Key, check.Project, check.Type, next, check.ContentHash, author, now, Created: true);
    }

    public Task<IReadOnlyList<PolicySummary>> ListAsync(Guid tenant, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<PolicySummary>>(tenant, async conn =>
        {
            var rows = new List<PolicySummary>();
            await using var cmd = new NpgsqlCommand(
                "SELECT g.key, p.name, g.type, v.version, v.created_at FROM guardrails g " +
                "JOIN projects p ON p.id = g.project_id " +
                "JOIN LATERAL (SELECT version, created_at FROM guardrail_versions WHERE guardrail_id = g.id ORDER BY version DESC LIMIT 1) v ON true " +
                "ORDER BY g.key", conn);
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct))
                rows.Add(new PolicySummary(r.GetString(0), r.GetString(1), r.GetString(2), r.GetInt32(3), r.GetFieldValue<DateTimeOffset>(4)));
            return rows;
        }, ct);

    public Task<PolicyDetail?> GetAsync(Guid tenant, string key, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            string? project = null, type = null;
            var versions = new List<PolicyVersionRow>();
            await using var cmd = new NpgsqlCommand(
                "SELECT p.name, g.type, v.version, v.content_hash, v.author, v.created_at, v.spec_yaml FROM guardrails g " +
                "JOIN projects p ON p.id = g.project_id JOIN guardrail_versions v ON v.guardrail_id = g.id " +
                "WHERE g.key = @k ORDER BY v.version DESC", conn);
            cmd.Parameters.AddWithValue("k", key);
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct))
            {
                project = r.GetString(0);
                type = r.GetString(1);
                versions.Add(new PolicyVersionRow(r.GetInt32(2), r.GetString(3), r.GetString(4), r.GetFieldValue<DateTimeOffset>(5), r.GetString(6)));
            }
            return project is null ? null : new PolicyDetail(key, project, type!, versions);
        }, ct);

    // Small helpers so the queries above stay readable.

    private static async Task Run(NpgsqlConnection c, string sql, CancellationToken ct, params (string, object)[] args)
    {
        await using var cmd = Make(c, sql, args);
        await cmd.ExecuteNonQueryAsync(ct);
    }

    private static async Task<T> Scalar<T>(NpgsqlConnection c, string sql, CancellationToken ct, params (string, object)[] args)
    {
        await using var cmd = Make(c, sql, args);
        return (T)(await cmd.ExecuteScalarAsync(ct))!;
    }

    private static async Task<T> QueryOne<T>(NpgsqlConnection c, string sql, Func<NpgsqlDataReader, T> map, CancellationToken ct, params (string, object)[] args) where T : struct =>
        await QueryOptional(c, sql, map, ct, args) ?? throw new InvalidOperationException("Expected one row.");

    private static async Task<T?> QueryOptional<T>(NpgsqlConnection c, string sql, Func<NpgsqlDataReader, T> map, CancellationToken ct, params (string, object)[] args) where T : struct
    {
        await using var cmd = Make(c, sql, args);
        await using var r = await cmd.ExecuteReaderAsync(ct);
        return await r.ReadAsync(ct) ? map(r) : null;
    }

    private static NpgsqlCommand Make(NpgsqlConnection c, string sql, (string, object)[] args)
    {
        var cmd = new NpgsqlCommand(sql, c);
        foreach (var (n, v) in args) cmd.Parameters.AddWithValue(n, v);
        return cmd;
    }
}
