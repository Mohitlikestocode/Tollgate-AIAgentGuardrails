using System.Text.Json;
using System.Text.Json.Nodes;
using Npgsql;
using NpgsqlTypes;

namespace Tollgate.PolicyApi;

/// <summary>
/// Enforce: promote the latest version of these rules so they are enforced from now on.
/// Unenforce: stop enforcing these rules. They go back to being watched only.
/// Everything else keeps what it had. A new version of an enforced rule is only watched
/// (in shadow) next to the enforced one until someone promotes it.
/// </summary>
public sealed record PublishRequest(IReadOnlyList<string>? Enforce, IReadOnlyList<string>? Unenforce);

public sealed record Published(string Project, string Environment, long Version, string Hash, int Rules, int Enforced, int Shadow, bool Unchanged);

public sealed record LatestBundle(Guid TenantId, Guid EnvironmentId, long Version, string Hash, string Signature, string KeyId, byte[] Bundle, DateTimeOffset CreatedAt);

/// <summary>
/// Turns the rules of a project into one signed bundle for one environment.
/// TODO(phase-2): gradual rollout (a candidate at a percent) comes from the rollout controller.
/// Known limit: the environment row stays locked while the signer answers, so publishes to one
/// environment take turns. A lock timeout and a short signer timeout keep a slow signer from piling up requests.
/// </summary>
public sealed class Publisher(Db db, ICompiler compiler)
{
    /// <summary>An active rollout of a rule in this environment (ADR 0014).</summary>
    private sealed record RolloutInfo(string Status, int StepIndex, string[] Steps, int? FromVersion, string? FromSpecJson, int ToVersion, string ToSpecJson);

    private sealed record Rule(Guid Id, string Key, int Latest, string LatestSpecJson, int? Enforced, string? EnforcedSpecJson, RolloutInfo? Rollout);

    /// <summary>Runs inside a transaction the caller opened for this tenant. Returns the HTTP status and body.</summary>
    public async Task<(int Status, string Body)> PublishAsync(NpgsqlConnection conn, Guid tenant, string project, string environment, PublishRequest req, string author, CancellationToken ct)
    {
        var enforce = (req.Enforce ?? []).Distinct().ToList();
        var unenforce = (req.Unenforce ?? []).Distinct().ToList();
        if (enforce.Any(string.IsNullOrWhiteSpace) || unenforce.Any(string.IsNullOrWhiteSpace))
            throw new UserError("INVALID_REQUEST", "Rule keys cannot be empty.");
        if (enforce.Intersect(unenforce).FirstOrDefault() is { } both)
            throw new UserError("INVALID_REQUEST", $"'{both}' is in both enforce and unenforce.");

        // Publishes to one environment take turns. Waiting more than a few seconds is a conflict, not a hang.
        await Exec(conn, "SET LOCAL lock_timeout = '3s'", ct);
        Guid envId;
        try
        {
            envId = await QueryGuid(conn,
                "SELECT e.id FROM environments e JOIN projects p ON p.id = e.project_id WHERE p.name = @p AND e.name = @e FOR UPDATE OF e",
                ct, ("p", project), ("e", environment))
                ?? throw new UserError("NOT_FOUND", $"There is no environment '{environment}' in project '{project}'. Create a rule in that project first.", 404);
        }
        catch (PostgresException e) when (e.SqlState == PostgresErrorCodes.LockNotAvailable)
        {
            throw new UserError("PUBLISH_IN_PROGRESS", "Another publish to this environment is still running. Try again in a few seconds.", 409);
        }

        // Make sure every rule in the project has a row here. New rules start watched only.
        await Exec(conn,
            "INSERT INTO environment_guardrails (tenant_id, environment_id, guardrail_id) " +
            "SELECT @t, @e, g.id FROM guardrails g JOIN projects p ON p.id = g.project_id WHERE p.name = @p ON CONFLICT DO NOTHING",
            ct, ("t", tenant), ("e", envId), ("p", project));

        var rules = await LoadRules(conn, envId, project, ct);
        if (rules.Count == 0)
            throw new UserError("NOTHING_TO_PUBLISH", $"Project '{project}' has no rules yet.", 409);

        // A rule in a rollout changes only through the rollout. Promoting or stopping it by hand would fight the controller.
        if (enforce.Concat(unenforce).FirstOrDefault(k => rules.Any(r => r.Key == k && r.Rollout is not null)) is { } busy)
            throw new UserError("ROLLOUT_ACTIVE", $"'{busy}' is in a rollout. Pause or roll the rollout back instead of enforcing it by hand.", 409);

        var known = rules.Select(r => r.Key).ToHashSet();
        if (enforce.Concat(unenforce).FirstOrDefault(k => !known.Contains(k)) is { } unknown)
            throw new UserError("INVALID_REQUEST", $"There is no rule called '{unknown}' in project '{project}'.");

        foreach (var r in rules)
        {
            if (!enforce.Contains(r.Key) && !unenforce.Contains(r.Key)) continue;
            await Exec(conn,
                "UPDATE environment_guardrails SET enforced_version = @v::int, updated_at = now() WHERE environment_id = @e AND guardrail_id = @g",
                ct, ("e", envId), ("g", r.Id), ("v", enforce.Contains(r.Key) ? (object)r.Latest : DBNull.Value));
        }
        rules = await LoadRules(conn, envId, project, ct); // read back what is now true

        var items = BuildItems(rules);
        var enforced = rules.Count(r => r.Enforced is not null);
        var watching = rules.Count(r => r.Enforced is null || r.Enforced < r.Latest || r.Rollout is not null);

        // Nothing changed since the last bundle: do not mint a new version or send another event.
        var previous = await PreviousBundle(conn, envId, ct);
        if (previous is { } p && Canon(JsonNode.Parse(p.Body)!["items"]) == Canon(items))
            return (200, Json(new Published(project, environment, p.Version, p.Hash, rules.Count, enforced, watching, Unchanged: true)));

        var version = await Scalar<long>(conn, "UPDATE environments SET bundle_seq = bundle_seq + 1 WHERE id = @e RETURNING bundle_seq", ct, ("e", envId));
        var bundle = new JsonObject
        {
            ["tenant"] = tenant.ToString(),
            ["environment"] = envId.ToString(),
            ["version"] = version,
            ["items"] = items,
        };

        var signed = await compiler.BuildAsync(bundle.ToJsonString(), ct);
        var keyId = JsonNode.Parse(signed.Bundle)?["keyId"]?.GetValue<string>() ?? "";
        var now = DateTimeOffset.UtcNow;

        await using (var ins = new NpgsqlCommand(
            "INSERT INTO bundles (id, tenant_id, environment_id, version, hash, signature, key_id, body, created_at) VALUES (@id, @t, @e, @v, @h, @s, @k, @b, @c)", conn))
        {
            ins.Parameters.AddWithValue("id", Guid.NewGuid());
            ins.Parameters.AddWithValue("t", tenant);
            ins.Parameters.AddWithValue("e", envId);
            ins.Parameters.AddWithValue("v", version);
            ins.Parameters.AddWithValue("h", signed.Hash);
            ins.Parameters.AddWithValue("s", signed.Signature);
            ins.Parameters.AddWithValue("k", keyId);
            ins.Parameters.AddWithValue("b", signed.Bundle);
            ins.Parameters.AddWithValue("c", now);
            await ins.ExecuteNonQueryAsync(ct);
        }

        // The tenant is the outbox row's own tenant_id column. The relay reads that, and the bundle by (environmentId, version).
        var payload = JsonSerializer.Serialize(new { environmentId = envId, project, environment, version, hash = signed.Hash, keyId, createdAt = now });
        await using (var ob = new NpgsqlCommand("INSERT INTO outbox (tenant_id, topic, payload) VALUES (@t, 'bundle.published', @p)", conn))
        {
            ob.Parameters.AddWithValue("t", tenant);
            ob.Parameters.Add(new NpgsqlParameter("p", NpgsqlDbType.Jsonb) { Value = payload });
            await ob.ExecuteNonQueryAsync(ct);
        }
        await using (var au = new NpgsqlCommand("INSERT INTO audit_log (tenant_id, actor, action, target, detail) VALUES (@t, @a, 'bundle.publish', @k, @d)", conn))
        {
            au.Parameters.AddWithValue("t", tenant);
            au.Parameters.AddWithValue("a", author);
            au.Parameters.AddWithValue("k", $"{project}/{environment}");
            au.Parameters.Add(new NpgsqlParameter("d", NpgsqlDbType.Jsonb) { Value = JsonSerializer.Serialize(new { version, hash = signed.Hash, keyId, rules = rules.Count, enforced, enforce, unenforce }) });
            await au.ExecuteNonQueryAsync(ct);
        }

        return (201, Json(new Published(project, environment, version, signed.Hash, rules.Count, enforced, watching, Unchanged: false)));
    }

    /// <summary>
    /// Never enforced: the latest version is watched only. Enforced at the latest: enforce it.
    /// Enforced at an older version: keep enforcing that one and watch the latest next to it.
    /// </summary>
    private static JsonArray BuildItems(IEnumerable<Rule> rules)
    {
        var items = new JsonArray();
        foreach (var r in rules)
        {
            JsonObject Ref(int version, string specJson) =>
                // spec_json is the whole policy document. A bundle carries only its spec part.
                new() { ["version"] = version, ["spec"] = JsonNode.Parse(specJson)!["spec"]!.DeepClone() };

            var item = new JsonObject { ["key"] = r.Key };
            if (r.Rollout is { } ro)
            {
                // The old enforced version is the baseline. The version being rolled out is the candidate. It is enforced
                // for the first N percent of cohort buckets only while the rollout is in a percent step. In the shadow step,
                // and while paused, it only runs for logging.
                if (ro.FromVersion is { } fv) item["baseline"] = Ref(fv, ro.FromSpecJson!);
                item["candidate"] = Ref(ro.ToVersion, ro.ToSpecJson);
                var step = ro.Steps[Math.Clamp(ro.StepIndex, 0, ro.Steps.Length - 1)];
                var percent = ro.Status == "canary" && int.TryParse(step, out var pct) ? pct : 0;
                item["mode"] = percent > 0 ? "enforce" : "shadow";
                item["percent"] = percent;
                items.Add(item);
                continue;
            }
            if (r.Enforced is { } ev)
            {
                item["baseline"] = ev == r.Latest ? Ref(r.Latest, r.LatestSpecJson) : Ref(ev, r.EnforcedSpecJson!);
                if (ev < r.Latest) item["candidate"] = Ref(r.Latest, r.LatestSpecJson);
                item["mode"] = ev < r.Latest ? "shadow" : "enforce";
            }
            else
            {
                item["candidate"] = Ref(r.Latest, r.LatestSpecJson);
                item["mode"] = "shadow";
            }
            item["percent"] = 0;
            items.Add(item);
        }
        return items;
    }

    private static async Task<List<Rule>> LoadRules(NpgsqlConnection conn, Guid envId, string project, CancellationToken ct)
    {
        var rules = new List<Rule>();
        await using var cmd = new NpgsqlCommand(
            "SELECT g.id, g.key, v.version, v.spec_json::text, eg.enforced_version, ev.spec_json::text, " +
            "       ro.status, ro.step_index, ro.steps, ro.from_version, fv.spec_json::text, ro.to_version, tv.spec_json::text " +
            "FROM guardrails g JOIN projects p ON p.id = g.project_id " +
            "JOIN environment_guardrails eg ON eg.guardrail_id = g.id AND eg.environment_id = @e " +
            "JOIN LATERAL (SELECT version, spec_json FROM guardrail_versions WHERE guardrail_id = g.id ORDER BY version DESC LIMIT 1) v ON true " +
            "LEFT JOIN guardrail_versions ev ON ev.guardrail_id = g.id AND ev.version = eg.enforced_version " +
            "LEFT JOIN rollouts ro ON ro.guardrail_id = g.id AND ro.environment_id = @e AND ro.status IN ('shadow', 'canary', 'paused') " +
            "LEFT JOIN guardrail_versions fv ON fv.guardrail_id = g.id AND fv.version = ro.from_version " +
            "LEFT JOIN guardrail_versions tv ON tv.guardrail_id = g.id AND tv.version = ro.to_version " +
            "WHERE p.name = @p ORDER BY g.key", conn);
        cmd.Parameters.AddWithValue("e", envId);
        cmd.Parameters.AddWithValue("p", project);
        await using var r = await cmd.ExecuteReaderAsync(ct);
        while (await r.ReadAsync(ct))
        {
            RolloutInfo? rollout = r.IsDBNull(6) ? null : new RolloutInfo(r.GetString(6), r.GetInt32(7), r.GetFieldValue<string[]>(8),
                r.IsDBNull(9) ? null : r.GetInt32(9), r.IsDBNull(10) ? null : r.GetString(10), r.GetInt32(11), r.GetString(12));
            rules.Add(new Rule(r.GetGuid(0), r.GetString(1), r.GetInt32(2), r.GetString(3),
                r.IsDBNull(4) ? null : r.GetInt32(4), r.IsDBNull(5) ? null : r.GetString(5), rollout));
        }
        return rules;
    }

    private static async Task<(long Version, string Hash, byte[] Body)?> PreviousBundle(NpgsqlConnection conn, Guid envId, CancellationToken ct)
    {
        await using var cmd = new NpgsqlCommand("SELECT version, hash, body FROM bundles WHERE environment_id = @e ORDER BY version DESC LIMIT 1", conn);
        cmd.Parameters.AddWithValue("e", envId);
        await using var r = await cmd.ExecuteReaderAsync(ct);
        return await r.ReadAsync(ct) ? (r.GetInt64(0), r.GetString(1), (byte[])r[2]) : null;
    }

    /// <summary>The newest signed bundle for an environment, or null if nothing was published yet.</summary>
    public Task<LatestBundle?> LatestAsync(Guid tenant, string project, string environment, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand(
                "SELECT b.tenant_id, b.environment_id, b.version, b.hash, b.signature, b.key_id, b.body, b.created_at FROM bundles b " +
                "JOIN environments e ON e.id = b.environment_id JOIN projects p ON p.id = e.project_id " +
                "WHERE p.name = @p AND e.name = @e ORDER BY b.version DESC LIMIT 1", conn);
            cmd.Parameters.AddWithValue("p", project);
            cmd.Parameters.AddWithValue("e", environment);
            await using var r = await cmd.ExecuteReaderAsync(ct);
            return await r.ReadAsync(ct)
                ? new LatestBundle(r.GetGuid(0), r.GetGuid(1), r.GetInt64(2), r.GetString(3), r.GetString(4), r.GetString(5), (byte[])r[6], r.GetFieldValue<DateTimeOffset>(7))
                : null;
        }, ct);

    /// <summary>Compares two JSON values by meaning: object property order does not matter.</summary>
    internal static string Canon(JsonNode? n) => n switch
    {
        JsonObject o => "{" + string.Join(",", o.OrderBy(p => p.Key, StringComparer.Ordinal).Select(p => JsonSerializer.Serialize(p.Key) + ":" + Canon(p.Value))) + "}",
        JsonArray a => "[" + string.Join(",", a.Select(Canon)) + "]",
        null => "null",
        _ => n.ToJsonString(),
    };

    private static string Json(Published p) => JsonSerializer.Serialize(p, new JsonSerializerOptions(JsonSerializerDefaults.Web));

    private static async Task Exec(NpgsqlConnection c, string sql, CancellationToken ct, params (string, object)[] args)
    {
        await using var cmd = new NpgsqlCommand(sql, c);
        foreach (var (n, v) in args) cmd.Parameters.AddWithValue(n, v);
        await cmd.ExecuteNonQueryAsync(ct);
    }

    private static async Task<Guid?> QueryGuid(NpgsqlConnection c, string sql, CancellationToken ct, params (string, object)[] args)
    {
        await using var cmd = new NpgsqlCommand(sql, c);
        foreach (var (n, v) in args) cmd.Parameters.AddWithValue(n, v);
        return await cmd.ExecuteScalarAsync(ct) is Guid g ? g : null;
    }

    private static async Task<T> Scalar<T>(NpgsqlConnection c, string sql, CancellationToken ct, params (string, object)[] args)
    {
        await using var cmd = new NpgsqlCommand(sql, c);
        foreach (var (n, v) in args) cmd.Parameters.AddWithValue(n, v);
        return (T)(await cmd.ExecuteScalarAsync(ct))!;
    }
}
