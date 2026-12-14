using Npgsql;

namespace Tollgate.PolicyApi;

public sealed record DecisionRow(long Id, DateTimeOffset Time, string AgentId, string Tool, string Phase, string Rule, int Version, string Mode, string Outcome, string Reason, long LatencyUs, string TraceId);

public sealed record DecisionQuery(string Project, string Environment, string? Agent = null, string? Tool = null, string? Outcome = null, string? Mode = null, long? AfterId = null, long? BeforeId = null, int Limit = 100);

/// <summary>Reads the decision log. Gateways write it through the relay.</summary>
public sealed class DecisionStore(Db db)
{
    public const int MaxLimit = 500;

    /// <summary>
    /// SQL that counts calls, not rows, over a decisions table named d. Each rule that checks a call writes its own row, so
    /// count(*) would count one call several times. The rows of a call share its trace id, phase, agent, tool and time.
    /// </summary>
    public const string Calls = "count(DISTINCT (d.trace_id, d.phase, d.agent_id, d.tool, d.time))";

    private static readonly HashSet<string> Outcomes = ["allow", "deny", "redact", "escalate"];
    private static readonly HashSet<string> Modes = ["enforce", "shadow"];

    /// <summary>
    /// Newest first. With AfterId it returns rows newer than that id, oldest first, which is what a tail
    /// needs: ask again with the last id you saw. BeforeId pages backwards.
    /// </summary>
    public Task<IReadOnlyList<DecisionRow>> QueryAsync(Guid tenant, DecisionQuery q, CancellationToken ct = default)
    {
        if (q.Limit is < 1 or > MaxLimit)
            throw new UserError("INVALID_REQUEST", $"limit must be 1 to {MaxLimit}.");
        if (q.Outcome is not null && !Outcomes.Contains(q.Outcome))
            throw new UserError("INVALID_REQUEST", "outcome must be allow, deny, redact or escalate.");
        if (q.Mode is not null && !Modes.Contains(q.Mode))
            throw new UserError("INVALID_REQUEST", "mode must be enforce or shadow.");
        if (q.AfterId is not null && q.BeforeId is not null)
            throw new UserError("INVALID_REQUEST", "Use after_id or before_id, not both.");

        return db.InTenantAsync<IReadOnlyList<DecisionRow>>(tenant, async conn =>
        {
            var tail = q.AfterId is not null;
            var sql = new System.Text.StringBuilder(
                "SELECT d.id, d.time, d.agent_id, d.tool, d.phase, d.rule, d.version, d.mode, d.outcome, d.reason, d.latency_us, d.trace_id " +
                "FROM decisions d JOIN environments e ON e.id = d.environment_id JOIN projects p ON p.id = e.project_id " +
                "WHERE p.name = @project AND e.name = @env");
            await using var cmd = new NpgsqlCommand { Connection = conn };
            cmd.Parameters.AddWithValue("project", q.Project);
            cmd.Parameters.AddWithValue("env", q.Environment);
            void Filter(string column, string? value, string name)
            {
                if (value is null) return;
                sql.Append($" AND d.{column} = @{name}");
                cmd.Parameters.AddWithValue(name, value);
            }
            Filter("agent_id", q.Agent, "agent");
            Filter("tool", q.Tool, "tool");
            Filter("outcome", q.Outcome, "outcome");
            Filter("mode", q.Mode, "mode");
            if (q.AfterId is { } a) { sql.Append(" AND d.id > @after"); cmd.Parameters.AddWithValue("after", a); }
            if (q.BeforeId is { } b) { sql.Append(" AND d.id < @before"); cmd.Parameters.AddWithValue("before", b); }
            sql.Append(tail ? " ORDER BY d.id ASC" : " ORDER BY d.id DESC").Append(" LIMIT @limit");
            cmd.Parameters.AddWithValue("limit", q.Limit);
            cmd.CommandText = sql.ToString();

            var rows = new List<DecisionRow>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct))
                rows.Add(new DecisionRow(r.GetInt64(0), r.GetFieldValue<DateTimeOffset>(1), r.GetString(2), r.GetString(3), r.GetString(4), r.GetString(5),
                    r.GetInt32(6), r.GetString(7), r.GetString(8), r.GetString(9), r.GetInt64(10), r.GetString(11)));
            return rows;
        }, ct);
    }
}
