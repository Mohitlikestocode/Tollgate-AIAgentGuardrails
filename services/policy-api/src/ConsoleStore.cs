using Npgsql;

namespace Tollgate.PolicyApi;

public sealed record PolicyVersionView(int Version, string Author, DateTimeOffset CreatedAt, string Hash, string Spec);

public sealed record PolicyView(
    string Key, string Project, string Type, string FailureMode, int LatestVersion, int ActiveVersion, Guid? ActiveRolloutId,
    int FiresLast7d, DateTimeOffset UpdatedAt, IReadOnlyList<PolicyVersionView> Versions);

public sealed record OverviewView(int Decisions24h, int Blocked24h, int HeldForApproval, int AgentsConnected, int AgentsTotal, IReadOnlyList<int> DecisionsSeries, IReadOnlyList<int> BlockedSeries);

public sealed record AgentView(string Id, DateTimeOffset LastSeen, bool Connected);

public sealed record KeyView(Guid Id, string Name, string Prefix, DateTimeOffset CreatedAt, string Environment);

public sealed record AuditView(long Id, DateTimeOffset Time, string Actor, string Action, string Target);

/// <summary>Read models for the console. They only read. Writes go through the stores and the engine.</summary>
public sealed class ConsoleStore(Db db)
{
    /// <summary>
    /// All rules, newest change first. With an environment name, activeVersion, the running rollout and the number of
    /// times the rule fired in the last 7 days are for that environment.
    /// </summary>
    public Task<IReadOnlyList<PolicyView>> PoliciesAsync(Guid tenant, string? environment, string? key = null, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<PolicyView>>(tenant, async conn =>
        {
            var versions = new Dictionary<string, List<PolicyVersionView>>();
            await using (var vc = new NpgsqlCommand(
                "SELECT g.key, v.version, v.author, v.created_at, v.content_hash, v.spec_yaml FROM guardrail_versions v JOIN guardrails g ON g.id = v.guardrail_id " +
                "WHERE (@k::text IS NULL OR g.key = @k) ORDER BY g.key, v.version DESC", conn))
            {
                vc.Parameters.Add(new NpgsqlParameter("k", NpgsqlTypes.NpgsqlDbType.Text) { Value = (object?)key ?? DBNull.Value });
                await using var r = await vc.ExecuteReaderAsync(ct);
                while (await r.ReadAsync(ct))
                {
                    if (!versions.TryGetValue(r.GetString(0), out var list)) versions[r.GetString(0)] = list = [];
                    list.Add(new PolicyVersionView(r.GetInt32(1), r.GetString(2), r.GetFieldValue<DateTimeOffset>(3), r.GetString(4), r.GetString(5)));
                }
            }

            await using var cmd = new NpgsqlCommand(
                "SELECT g.key, p.name, g.type, COALESCE(lv.failure_mode, 'closed'), lv.version, lv.created_at, COALESCE(eg.enforced_version, 0), ro.id, " +
                "       COALESCE((SELECT count(*) FROM decisions d WHERE d.environment_id = e.id AND d.rule = g.key AND d.mode = 'enforce' AND d.outcome <> 'allow' AND d.time > now() - interval '7 days'), 0) " +
                "FROM guardrails g JOIN projects p ON p.id = g.project_id " +
                "JOIN LATERAL (SELECT version, created_at, spec_json->'spec'->>'failureMode' AS failure_mode FROM guardrail_versions WHERE guardrail_id = g.id ORDER BY version DESC LIMIT 1) lv ON true " +
                "LEFT JOIN environments e ON e.project_id = p.id AND e.name = @env " +
                "LEFT JOIN environment_guardrails eg ON eg.guardrail_id = g.id AND eg.environment_id = e.id " +
                "LEFT JOIN rollouts ro ON ro.guardrail_id = g.id AND ro.environment_id = e.id AND ro.status IN ('shadow', 'canary', 'paused') " +
                "WHERE (@k::text IS NULL OR g.key = @k) ORDER BY lv.created_at DESC, g.key", conn);
            cmd.Parameters.Add(new NpgsqlParameter("env", NpgsqlTypes.NpgsqlDbType.Text) { Value = (object?)environment ?? DBNull.Value });
            cmd.Parameters.Add(new NpgsqlParameter("k", NpgsqlTypes.NpgsqlDbType.Text) { Value = (object?)key ?? DBNull.Value });
            var rows = new List<PolicyView>();
            await using var rd = await cmd.ExecuteReaderAsync(ct);
            while (await rd.ReadAsync(ct))
            {
                var k = rd.GetString(0);
                rows.Add(new PolicyView(k, rd.GetString(1), rd.GetString(2), rd.GetString(3), rd.GetInt32(4), rd.GetInt32(6),
                    rd.IsDBNull(7) ? null : rd.GetGuid(7), (int)rd.GetInt64(8), rd.GetFieldValue<DateTimeOffset>(5), versions.GetValueOrDefault(k) ?? []));
            }
            return rows;
        }, ct);

    public Task<OverviewView> OverviewAsync(Guid tenant, string environment, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            int decisions, blocked, held, agents, connected;
            await using (var c = new NpgsqlCommand(
                "SELECT " + DecisionStore.Calls + ", " + DecisionStore.Calls + " FILTER (WHERE d.outcome = 'deny' AND d.mode = 'enforce'), " + DecisionStore.Calls + " FILTER (WHERE d.outcome = 'escalate' AND d.mode = 'enforce'), " +
                "count(DISTINCT d.agent_id), count(DISTINCT d.agent_id) FILTER (WHERE d.time > now() - interval '5 minutes') " +
                "FROM decisions d JOIN environments e ON e.id = d.environment_id WHERE e.name = @env AND d.time > now() - interval '24 hours'", conn))
            {
                c.Parameters.AddWithValue("env", environment);
                await using var r = await c.ExecuteReaderAsync(ct);
                await r.ReadAsync(ct);
                (decisions, blocked, held, agents, connected) = ((int)r.GetInt64(0), (int)r.GetInt64(1), (int)r.GetInt64(2), (int)r.GetInt64(3), (int)r.GetInt64(4));
            }

            var all = new List<int>();
            var bad = new List<int>();
            await using (var s = new NpgsqlCommand(
                "SELECT gs.h, count(DISTINCT x.call), count(DISTINCT x.call) FILTER (WHERE x.outcome = 'deny' AND x.mode = 'enforce') " +
                "FROM generate_series(date_trunc('hour', now()) - interval '23 hours', date_trunc('hour', now()), interval '1 hour') gs(h) " +
                "LEFT JOIN (SELECT (d.trace_id, d.phase, d.agent_id, d.tool, d.time) AS call, d.time, d.outcome, d.mode FROM decisions d JOIN environments e ON e.id = d.environment_id WHERE e.name = @env AND d.time > now() - interval '25 hours') x " +
                "  ON date_trunc('hour', x.time) = gs.h GROUP BY gs.h ORDER BY gs.h", conn))
            {
                s.Parameters.AddWithValue("env", environment);
                await using var r = await s.ExecuteReaderAsync(ct);
                while (await r.ReadAsync(ct))
                {
                    all.Add((int)r.GetInt64(1));
                    bad.Add((int)r.GetInt64(2));
                }
            }
            return new OverviewView(decisions, blocked, held, connected, agents, all, bad);
        }, ct);

    public Task<IReadOnlyList<AgentView>> AgentsAsync(Guid tenant, string environment, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<AgentView>>(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand(
                "SELECT d.agent_id, max(d.time) FROM decisions d JOIN environments e ON e.id = d.environment_id " +
                "WHERE e.name = @env AND d.time > now() - interval '24 hours' GROUP BY d.agent_id ORDER BY max(d.time) DESC LIMIT 200", conn);
            cmd.Parameters.AddWithValue("env", environment);
            var rows = new List<AgentView>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct))
            {
                var seen = r.GetFieldValue<DateTimeOffset>(1);
                rows.Add(new AgentView(r.GetString(0), seen, DateTimeOffset.UtcNow - seen < TimeSpan.FromMinutes(5)));
            }
            return rows;
        }, ct);

    public Task<long> LatestBundleVersionAsync(Guid tenant, string environment, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand("SELECT COALESCE(max(b.version), 0) FROM bundles b JOIN environments e ON e.id = b.environment_id WHERE e.name = @env", conn);
            cmd.Parameters.AddWithValue("env", environment);
            return (long)(await cmd.ExecuteScalarAsync(ct))!;
        }, ct);

    public Task<IReadOnlyList<KeyView>> KeysAsync(Guid tenant, string environment, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<KeyView>>(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand(
                "SELECT k.id, k.name, k.prefix, k.created_at, e.name FROM sdk_keys k JOIN environments e ON e.id = k.environment_id " +
                "WHERE e.name = @env AND k.revoked_at IS NULL ORDER BY k.created_at DESC", conn);
            cmd.Parameters.AddWithValue("env", environment);
            var rows = new List<KeyView>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct)) rows.Add(new KeyView(r.GetGuid(0), r.GetString(1), r.GetString(2), r.GetFieldValue<DateTimeOffset>(3), r.GetString(4)));
            return rows;
        }, ct);

    /// <summary>The project to make a key in when the console does not say. Works only when there is exactly one project.</summary>
    public Task<string?> OnlyProjectAsync(Guid tenant, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand("SELECT name FROM projects ORDER BY name LIMIT 2", conn);
            var names = new List<string>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct)) names.Add(r.GetString(0));
            return names.Count == 1 ? names[0] : null;
        }, ct);

    public Task<IReadOnlyList<AuditView>> AuditAsync(Guid tenant, int limit = 200, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<AuditView>>(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand("SELECT id, created_at, actor, action, target FROM audit_log ORDER BY id DESC LIMIT @lim", conn);
            cmd.Parameters.AddWithValue("lim", limit);
            var rows = new List<AuditView>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct)) rows.Add(new AuditView(r.GetInt64(0), r.GetFieldValue<DateTimeOffset>(1), r.GetString(2), r.GetString(3), r.GetString(4)));
            return rows;
        }, ct);
}
