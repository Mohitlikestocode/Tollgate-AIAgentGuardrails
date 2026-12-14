using System.Text.Json;
using System.Text.Json.Nodes;
using System.Text.RegularExpressions;
using Npgsql;
using NpgsqlTypes;

namespace Tollgate.PolicyApi;

public sealed record GateSpec(string Metric, double? Max, double? Min);

public sealed record Rollout(
    Guid Id, Guid EnvironmentId, Guid GuardrailId, string Key, string Project, string Environment,
    int? FromVersion, int ToVersion, IReadOnlyList<string> Steps, int StepIndex, string Status, int Generation,
    int MinSamples, int MinDurationSeconds, IReadOnlyList<GateSpec> Gates, string Author,
    DateTimeOffset StepStartedAt, DateTimeOffset StartedAt, DateTimeOffset UpdatedAt, DateTimeOffset? FinishedAt, string? FinishReason)
{
    public bool IsActive => Status is "shadow" or "canary" or "paused";
    public bool IsRunning => Status is "shadow" or "canary";
    public string CurrentStep => Steps[Math.Clamp(StepIndex, 0, Steps.Count - 1)];
    /// <summary>The share of agents enforcing the new version right now, 0 to 100.</summary>
    public int Percent => Status switch
    {
        "completed" => 100,
        "canary" when int.TryParse(CurrentStep, out var p) => p,
        _ => 0,
    };
}

public sealed record RolloutEventRow(long Id, DateTimeOffset Time, string Kind, string Actor, string Message);

public sealed record GateResultRow(string Metric, string Status, double? Value, double Limit, string Direction, int CanarySamples, int BaselineSamples, DateTimeOffset EvaluatedAt);

public sealed record AgentStats(int Samples, int Blocked);

public sealed record GroupStats(int Samples, int Blocked, IReadOnlyList<double> LatenciesUs, IReadOnlyList<AgentStats>? Agents = null);

public sealed record DisagreementRow(long Id, DateTimeOffset Time, string Agent, string Tool, string Phase, string OldOutcome, string NewOutcome);

/// <summary>One kind of change: this agent and tool got OldOutcome from the old version and NewOutcome from the new one, Calls times.</summary>
public sealed record ImpactGroup(string Agent, string Tool, string Phase, string OldOutcome, string NewOutcome, int Calls);

/// <summary>
/// What the new version would change, counted over the calls that both versions checked. NewlyBlocked: was not denied, now
/// denied. NewlyAllowed: was denied, now not. OtherChanges: any other difference, such as allow becoming redact.
/// </summary>
public sealed record ImpactSummary(int Compared, int Changed, int NewlyBlocked, int NewlyAllowed, int OtherChanges, IReadOnlyList<ImpactGroup> Groups);

/// <summary>
/// The rollout state machine (ADR 0014). Every change of state happens in one transaction with a row lock and a check of the
/// generation, adds one event and one audit row, and publishes a new signed bundle. A repeated or stale command changes nothing.
/// </summary>
public sealed class RolloutEngine(Db db, Publisher publisher)
{
    private static readonly Regex StepPattern = new("^[1-9][0-9]{0,2}$", RegexOptions.Compiled);
    private static readonly Regex DurationPart = new(@"(\d+)(ms|s|m|h)", RegexOptions.Compiled);

    /// <summary>Checks a list of steps the way the compiler does: an optional leading shadow, whole percents that only grow, ending at 100.</summary>
    public static IReadOnlyList<string> NormalizeSteps(IEnumerable<string>? steps)
    {
        var list = (steps ?? []).Select(s => s.Trim()).ToList();
        if (list.Count is 0 or > 12)
            throw new UserError("INVALID_REQUEST", "A rollout needs 1 to 12 steps, such as shadow, 1, 5, 25, 100.");
        var prev = 0;
        for (var i = 0; i < list.Count; i++)
        {
            if (list[i] == "shadow")
            {
                if (i != 0) throw new UserError("INVALID_REQUEST", "shadow can only be the first step.");
                continue;
            }
            if (!StepPattern.IsMatch(list[i]) || int.Parse(list[i]) > 100)
                throw new UserError("INVALID_REQUEST", $"Step '{list[i]}' must be shadow or a whole percent from 1 to 100.");
            var n = int.Parse(list[i]);
            if (n <= prev) throw new UserError("INVALID_REQUEST", "Steps must grow: " + n + " comes after " + prev + ".");
            prev = n;
        }
        if (prev != 100) throw new UserError("INVALID_REQUEST", "The last step must be 100.");
        return list;
    }

    /// <summary>Reads a duration such as 30m, 2h, 90s or 1h30m. Returns seconds.</summary>
    public static int ParseDurationSeconds(string? text)
    {
        if (string.IsNullOrWhiteSpace(text)) return 0;
        var matches = DurationPart.Matches(text.Trim());
        if (matches.Count == 0 || string.Concat(matches.Select(m => m.Value)) != text.Trim())
            throw new UserError("INVALID_POLICY", $"'{text}' is not a duration like 30m or 2h.");
        double seconds = 0;
        foreach (Match m in matches)
        {
            var n = double.Parse(m.Groups[1].Value);
            seconds += m.Groups[2].Value switch { "ms" => n / 1000, "s" => n, "m" => n * 60, _ => n * 3600 };
        }
        return (int)Math.Min(seconds, int.MaxValue);
    }

    // ---------------------------------------------------------------- start

    public Task<Rollout> StartAsync(Guid tenant, string key, int version, IReadOnlyList<string>? steps, string environment, string author, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, conn => StartAsync(conn, tenant, key, version, steps, environment, author, ct), ct);

    /// <summary>Starts a rollout inside the caller's transaction, so a start and its idempotency record commit together.</summary>
    public async Task<Rollout> StartAsync(NpgsqlConnection conn, Guid tenant, string key, int version, IReadOnlyList<string>? steps, string environment, string author, CancellationToken ct = default)
    {
            await using var find = new NpgsqlCommand(
                "SELECT g.id, p.name, e.id FROM guardrails g JOIN projects p ON p.id = g.project_id " +
                "JOIN environments e ON e.project_id = p.id AND e.name = @env WHERE g.key = @k", conn);
            find.Parameters.AddWithValue("env", environment);
            find.Parameters.AddWithValue("k", key);
            Guid guardrailId, envId;
            string project;
            await using (var r = await find.ExecuteReaderAsync(ct))
            {
                if (!await r.ReadAsync(ct))
                    throw new UserError("NOT_FOUND", $"There is no rule '{key}' with an environment '{environment}'.", 404);
                guardrailId = r.GetGuid(0);
                project = r.GetString(1);
                envId = r.GetGuid(2);
            }

            string? specJson;
            await using (var v = new NpgsqlCommand("SELECT spec_json::text FROM guardrail_versions WHERE guardrail_id = @g AND version = @v", conn))
            {
                v.Parameters.AddWithValue("g", guardrailId);
                v.Parameters.AddWithValue("v", version);
                specJson = await v.ExecuteScalarAsync(ct) as string;
            }
            if (specJson is null) throw new UserError("NOT_FOUND", $"Rule '{key}' has no version {version}.", 404);

            var cfg = JsonNode.Parse(specJson)?["spec"]?["rollout"];
            var chosen = steps is { Count: > 0 } ? steps : (cfg?["steps"] as JsonArray)?.Select(n => n!.ToString()).ToList();
            var normalized = NormalizeSteps(chosen);
            var minSamples = (int?)AsDouble(cfg?["minSamplesPerStep"]) ?? 0;
            if (minSamples < 1) throw new UserError("INVALID_POLICY", "The rule's rollout needs minSamplesPerStep above 0.");
            var minDuration = ParseDurationSeconds(cfg?["minDurationPerStep"]?.ToString());
            var gates = new JsonArray();
            foreach (var g in (cfg?["gates"] as JsonArray) ?? [])
                gates.Add(g!.DeepClone());

            // Lock the environment first. A manual publish takes the same lock first, so the two cannot wait on each other.
            await using (var lockEnv = new NpgsqlCommand("SELECT 1 FROM environments WHERE id = @e FOR UPDATE", conn))
            {
                lockEnv.Parameters.AddWithValue("e", envId);
                await lockEnv.ExecuteScalarAsync(ct);
            }
            await using (var ensure = new NpgsqlCommand(
                "INSERT INTO environment_guardrails (tenant_id, environment_id, guardrail_id) VALUES (@t, @e, @g) ON CONFLICT DO NOTHING", conn))
            {
                ensure.Parameters.AddWithValue("t", tenant);
                ensure.Parameters.AddWithValue("e", envId);
                ensure.Parameters.AddWithValue("g", guardrailId);
                await ensure.ExecuteNonQueryAsync(ct);
            }
            int? from;
            await using (var fv = new NpgsqlCommand("SELECT enforced_version FROM environment_guardrails WHERE environment_id = @e AND guardrail_id = @g FOR UPDATE", conn))
            {
                fv.Parameters.AddWithValue("e", envId);
                fv.Parameters.AddWithValue("g", guardrailId);
                from = await fv.ExecuteScalarAsync(ct) is int i ? i : null;
            }
            if (from == version)
                throw new UserError("ALREADY_ENFORCED", $"Version {version} of '{key}' is already enforced in {environment}.", 409);

            var id = Guid.NewGuid();
            var status = normalized[0] == "shadow" ? "shadow" : "canary";
            try
            {
                await using var ins = new NpgsqlCommand(
                    "INSERT INTO rollouts (id, tenant_id, environment_id, guardrail_id, from_version, to_version, steps, status, min_samples, min_duration_seconds, gates, author) " +
                    "VALUES (@id, @t, @e, @g, @f, @v, @s, @st, @ms, @md, @gt, @a)", conn);
                ins.Parameters.AddWithValue("id", id);
                ins.Parameters.AddWithValue("t", tenant);
                ins.Parameters.AddWithValue("e", envId);
                ins.Parameters.AddWithValue("g", guardrailId);
                ins.Parameters.Add(new NpgsqlParameter("f", NpgsqlDbType.Integer) { Value = (object?)from ?? DBNull.Value });
                ins.Parameters.AddWithValue("v", version);
                ins.Parameters.Add(new NpgsqlParameter("s", NpgsqlDbType.Array | NpgsqlDbType.Text) { Value = normalized.ToArray() });
                ins.Parameters.AddWithValue("st", status);
                ins.Parameters.AddWithValue("ms", minSamples);
                ins.Parameters.AddWithValue("md", minDuration);
                ins.Parameters.Add(new NpgsqlParameter("gt", NpgsqlDbType.Jsonb) { Value = gates.ToJsonString() });
                ins.Parameters.AddWithValue("a", author);
                await ins.ExecuteNonQueryAsync(ct);
            }
            catch (PostgresException e) when (e.SqlState == PostgresErrorCodes.UniqueViolation)
            {
                throw new UserError("ROLLOUT_ACTIVE", $"'{key}' already has a rollout running in {environment}. Finish or roll it back first.", 409);
            }

            var started = await LoadAsync(conn, id, forUpdate: false, ct) ?? throw new InvalidOperationException("rollout vanished");
            await Record(conn, tenant, started, "started", author,
                $"Started version {version} of {key}: {string.Join(", ", normalized)}.", new { from, to = version, steps = normalized }, ct);
            await Audit(conn, tenant, author, "rollout.start", key, new { rolloutId = id, from, to = version, environment }, ct);
            await Republish(conn, tenant, started, author, ct);
            return started;
    }

    // ---------------------------------------------------------------- human actions

    public Task<Rollout> PauseAsync(Guid tenant, Guid id, string actor, CancellationToken ct = default) =>
        Act(tenant, id, ct, async (conn, r) =>
        {
            if (r.Status == "paused") return r; // already done: a repeat changes nothing
            if (!r.IsRunning) throw Final(r, "pause");
            return await Apply(conn, tenant, r, "paused", r.StepIndex, resetClock: false, finish: false, null,
                [("paused", $"Paused by {actor}. Nothing will advance until it is resumed.")], actor, ct);
        });

    /// <summary>
    /// A step has had no decision for too long (not enough calls to judge). The controller pauses it, so the new version goes
    /// back to watch-only and a person is told in the history instead of the rollout waiting without end.
    /// </summary>
    public Task<Rollout?> AutoPauseAsync(Guid tenant, Guid id, int expectedGeneration, string message, CancellationToken ct = default) =>
        ActIf(tenant, id, expectedGeneration, ct, (conn, r) =>
            Apply(conn, tenant, r, "paused", r.StepIndex, resetClock: false, finish: false, null, [("paused", message)], "controller", ct));

    public Task<Rollout> ResumeAsync(Guid tenant, Guid id, string actor, CancellationToken ct = default) =>
        Act(tenant, id, ct, async (conn, r) =>
        {
            if (r.IsRunning) return r;
            if (r.Status != "paused") throw Final(r, "resume");
            var status = r.CurrentStep == "shadow" ? "shadow" : "canary";
            // The statistics start again from now, because the time spent paused says nothing about the new step.
            return await Apply(conn, tenant, r, status, r.StepIndex, resetClock: true, finish: false, null,
                [("resumed", $"Resumed by {actor} at step {r.CurrentStep}.")], actor, ct);
        });

    public Task<Rollout> RollbackAsync(Guid tenant, Guid id, string actor, CancellationToken ct = default) =>
        Act(tenant, id, ct, async (conn, r) =>
        {
            if (r.Status == "rolled_back") return r;
            if (!r.IsActive) throw Final(r, "roll back");
            return await Apply(conn, tenant, r, "rolled_back", r.StepIndex, resetClock: false, finish: true, $"Rolled back by {actor}.",
                [("rolled_back", $"Rolled back by {actor}. Version {r.FromVersion?.ToString() ?? "none"} is in force again.")], actor, ct);
        });

    /// <summary>A person moves the rollout to the next step without waiting for the checks. It is recorded as their decision.</summary>
    public Task<Rollout> PromoteAsync(Guid tenant, Guid id, string actor, CancellationToken ct = default) =>
        Act(tenant, id, ct, async (conn, r) =>
        {
            if (!r.IsActive) throw Final(r, "move on");
            if (r.Status == "paused") throw new UserError("ROLLOUT_PAUSED", "This rollout is paused. Resume it first, then move it on.", 409);
            await Audit(conn, tenant, actor, "rollout.promote", r.Key, new { rolloutId = r.Id, step = r.CurrentStep }, ct);
            return await Advance(conn, tenant, r, actor, "promoted", $"{actor} moved it on without waiting for the checks.", ct);
        });

    // ---------------------------------------------------------------- controller actions

    /// <summary>All gates passed. Moves to the next step, or completes. Does nothing if the rollout changed since it was judged.</summary>
    public Task<Rollout?> AutoAdvanceAsync(Guid tenant, Guid id, int expectedGeneration, string detail, CancellationToken ct = default) =>
        ActIf(tenant, id, expectedGeneration, ct, (conn, r) =>
            Advance(conn, tenant, r, "controller", "step_advanced", $"All checks passed. {detail}", ct));

    /// <summary>A gate failed. Rolls back by itself and records which gate and with what numbers.</summary>
    public Task<Rollout?> AutoFailAsync(Guid tenant, Guid id, int expectedGeneration, string gateMessage, object detail, CancellationToken ct = default) =>
        ActIf(tenant, id, expectedGeneration, ct, (conn, r) =>
            Apply(conn, tenant, r, "rolled_back", r.StepIndex, resetClock: false, finish: true, $"A check failed: {gateMessage}",
                [("gate_failed", $"At step {r.CurrentStep}: {gateMessage}"),
                 ("rolled_back", $"Rolled back automatically. Version {r.FromVersion?.ToString() ?? "none"} is in force again.")],
                "controller", ct, detail));

    private async Task<Rollout> Advance(NpgsqlConnection conn, Guid tenant, Rollout r, string actor, string kind, string message, CancellationToken ct)
    {
        if (r.StepIndex >= r.Steps.Count - 1)
        {
            return await Apply(conn, tenant, r, "completed", r.StepIndex, resetClock: false, finish: true, "Reached 100 percent.",
                [(kind, message), ("completed", $"Version {r.ToVersion} is now enforced for everyone.")], actor, ct);
        }
        var next = r.StepIndex + 1;
        var status = r.Steps[next] == "shadow" ? "shadow" : "canary";
        return await Apply(conn, tenant, r, status, next, resetClock: true, finish: false, null,
            [(kind, $"{message} Now at {(r.Steps[next] == "shadow" ? "shadow" : r.Steps[next] + " percent")}.")], actor, ct);
    }

    // ---------------------------------------------------------------- the shared transition

    private async Task<Rollout> Apply(NpgsqlConnection conn, Guid tenant, Rollout r, string status, int stepIndex, bool resetClock, bool finish,
        string? finishReason, (string Kind, string Message)[] events, string actor, CancellationToken ct, object? detail = null)
    {
        await using (var upd = new NpgsqlCommand(
            "UPDATE rollouts SET status = @s, step_index = @i, generation = generation + 1, updated_at = now(), " +
            "step_started_at = CASE WHEN @reset THEN now() ELSE step_started_at END, " +
            "finished_at = CASE WHEN @fin THEN now() ELSE finished_at END, finish_reason = CASE WHEN @fin THEN @fr ELSE finish_reason END " +
            "WHERE id = @id AND generation = @g", conn))
        {
            upd.Parameters.AddWithValue("s", status);
            upd.Parameters.AddWithValue("i", stepIndex);
            upd.Parameters.AddWithValue("reset", resetClock);
            upd.Parameters.AddWithValue("fin", finish);
            upd.Parameters.Add(new NpgsqlParameter("fr", NpgsqlDbType.Text) { Value = (object?)finishReason ?? DBNull.Value });
            upd.Parameters.AddWithValue("id", r.Id);
            upd.Parameters.AddWithValue("g", r.Generation);
            if (await upd.ExecuteNonQueryAsync(ct) != 1)
                throw new UserError("CONFLICT", "This rollout changed while you were looking at it. Reload and try again.", 409);
        }
        if (status == "completed")
        {
            await using var enforce = new NpgsqlCommand(
                "UPDATE environment_guardrails SET enforced_version = @v, updated_at = now() WHERE environment_id = @e AND guardrail_id = @g", conn);
            enforce.Parameters.AddWithValue("v", r.ToVersion);
            enforce.Parameters.AddWithValue("e", r.EnvironmentId);
            enforce.Parameters.AddWithValue("g", r.GuardrailId);
            await enforce.ExecuteNonQueryAsync(ct);
        }
        var after = await LoadAsync(conn, r.Id, forUpdate: false, ct) ?? throw new InvalidOperationException("rollout vanished");
        foreach (var (kind, message) in events)
            await Record(conn, tenant, after, kind, actor, message, detail ?? new { }, ct);
        await Audit(conn, tenant, actor, "rollout." + events[^1].Kind, r.Key, new { rolloutId = r.Id, status, step = after.CurrentStep, generation = after.Generation }, ct);
        await Republish(conn, tenant, after, actor, ct);
        return after;
    }

    private async Task Republish(NpgsqlConnection conn, Guid tenant, Rollout r, string actor, CancellationToken ct)
    {
        // Every change of state is a new signed bundle, written in the same transaction.
        await publisher.PublishAsync(conn, tenant, r.Project, r.Environment, new PublishRequest(null, null), actor, ct);
    }

    private static UserError Final(Rollout r, string verb) =>
        new("ROLLOUT_FINISHED", $"This rollout is {r.Status.Replace('_', ' ')}, so it cannot {verb}.", 409);

    private Task<Rollout> Act(Guid tenant, Guid id, CancellationToken ct, Func<NpgsqlConnection, Rollout, Task<Rollout>> work) =>
        db.InTenantAsync(tenant, async conn =>
        {
            var r = await LoadAsync(conn, id, forUpdate: true, ct) ?? throw new UserError("NOT_FOUND", "There is no such rollout.", 404);
            return await work(conn, r);
        }, ct);

    private Task<Rollout?> ActIf(Guid tenant, Guid id, int generation, CancellationToken ct, Func<NpgsqlConnection, Rollout, Task<Rollout>> work) =>
        db.InTenantAsync<Rollout?>(tenant, async conn =>
        {
            var r = await LoadAsync(conn, id, forUpdate: true, ct);
            // Judged against an older state, or already finished: leave it alone.
            if (r is null || !r.IsRunning || r.Generation != generation) return null;
            return await work(conn, r);
        }, ct);

    // ---------------------------------------------------------------- reads

    private const string Select =
        "SELECT ro.id, ro.environment_id, ro.guardrail_id, g.key, p.name, e.name, ro.from_version, ro.to_version, ro.steps, ro.step_index, ro.status, ro.generation, " +
        "ro.min_samples, ro.min_duration_seconds, ro.gates::text, ro.author, ro.step_started_at, ro.started_at, ro.updated_at, ro.finished_at, ro.finish_reason " +
        "FROM rollouts ro JOIN guardrails g ON g.id = ro.guardrail_id JOIN environments e ON e.id = ro.environment_id JOIN projects p ON p.id = e.project_id ";

    private static Rollout Read(NpgsqlDataReader r) => new(
        r.GetGuid(0), r.GetGuid(1), r.GetGuid(2), r.GetString(3), r.GetString(4), r.GetString(5),
        r.IsDBNull(6) ? null : r.GetInt32(6), r.GetInt32(7), r.GetFieldValue<string[]>(8), r.GetInt32(9), r.GetString(10), r.GetInt32(11),
        r.GetInt32(12), r.GetInt32(13), ParseGates(r.GetString(14)), r.GetString(15),
        r.GetFieldValue<DateTimeOffset>(16), r.GetFieldValue<DateTimeOffset>(17), r.GetFieldValue<DateTimeOffset>(18),
        r.IsDBNull(19) ? null : r.GetFieldValue<DateTimeOffset>(19), r.IsDBNull(20) ? null : r.GetString(20));

    private static IReadOnlyList<GateSpec> ParseGates(string json) =>
        (JsonNode.Parse(json) as JsonArray ?? []).Select(n => new GateSpec(
            n!["metric"]!.ToString(), AsDouble(n["max"]), AsDouble(n["min"]))).ToList();

    /// <summary>Reads a number that may have been written as a number or as text.</summary>
    internal static double? AsDouble(JsonNode? n)
    {
        if (n is null) return null;
        if (n is JsonValue v && v.TryGetValue<double>(out var d)) return d;
        return double.TryParse(n.ToString(), System.Globalization.NumberStyles.Float, System.Globalization.CultureInfo.InvariantCulture, out var x) ? x : null;
    }

    private static async Task<Rollout?> LoadAsync(NpgsqlConnection conn, Guid id, bool forUpdate, CancellationToken ct)
    {
        await using var cmd = new NpgsqlCommand(Select + "WHERE ro.id = @id" + (forUpdate ? " FOR UPDATE OF ro" : ""), conn);
        cmd.Parameters.AddWithValue("id", id);
        await using var r = await cmd.ExecuteReaderAsync(ct);
        return await r.ReadAsync(ct) ? Read(r) : null;
    }

    public Task<Rollout?> GetAsync(Guid tenant, Guid id, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, conn => LoadAsync(conn, id, forUpdate: false, ct), ct);

    /// <summary>Newest first. environment filters by name (dev, staging, prod) across projects.</summary>
    public Task<IReadOnlyList<Rollout>> ListAsync(Guid tenant, string? environment, bool activeOnly = false, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<Rollout>>(tenant, async conn =>
        {
            var sql = Select + "WHERE (@env::text IS NULL OR e.name = @env)" + (activeOnly ? " AND ro.status IN ('shadow', 'canary')" : "") + " ORDER BY ro.started_at DESC LIMIT 200";
            await using var cmd = new NpgsqlCommand(sql, conn);
            cmd.Parameters.Add(new NpgsqlParameter("env", NpgsqlDbType.Text) { Value = (object?)environment ?? DBNull.Value });
            var rows = new List<Rollout>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct)) rows.Add(Read(r));
            return rows;
        }, ct);

    public Task<IReadOnlyList<RolloutEventRow>> EventsAsync(Guid tenant, Guid id, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<RolloutEventRow>>(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand("SELECT id, time, kind, actor, message FROM rollout_events WHERE rollout_id = @id ORDER BY id DESC LIMIT 200", conn);
            cmd.Parameters.AddWithValue("id", id);
            var rows = new List<RolloutEventRow>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct)) rows.Add(new RolloutEventRow(r.GetInt64(0), r.GetFieldValue<DateTimeOffset>(1), r.GetString(2), r.GetString(3), r.GetString(4)));
            return rows;
        }, ct);

    /// <summary>The newest answer for each gate of the rollout's current step.</summary>
    public Task<IReadOnlyList<GateResultRow>> GateResultsAsync(Guid tenant, Guid id, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<GateResultRow>>(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand(
                "SELECT DISTINCT ON (g.metric) g.metric, g.status, g.value, g.\"limit\", g.direction, g.canary_samples, g.baseline_samples, g.evaluated_at " +
                "FROM gate_results g JOIN rollouts ro ON ro.id = g.rollout_id WHERE g.rollout_id = @id AND g.step_index = ro.step_index " +
                "ORDER BY g.metric, g.id DESC", conn);
            cmd.Parameters.AddWithValue("id", id);
            var rows = new List<GateResultRow>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct))
                rows.Add(new GateResultRow(r.GetString(0), r.GetString(1), r.IsDBNull(2) ? null : r.GetDouble(2), r.GetDouble(3), r.GetString(4), r.GetInt32(5), r.GetInt32(6), r.GetFieldValue<DateTimeOffset>(7)));
            return rows;
        }, ct);

    /// <summary>How many times this step has been judged. The judge spends less of its error allowance on each look.</summary>
    public Task<int> LooksAsync(Guid tenant, Rollout r, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand("SELECT count(DISTINCT evaluated_at) FROM gate_results WHERE rollout_id = @id AND step_index = @i", conn);
            cmd.Parameters.AddWithValue("id", r.Id);
            cmd.Parameters.AddWithValue("i", r.StepIndex);
            return (int)(long)(await cmd.ExecuteScalarAsync(ct))!;
        }, ct);

    public Task RecordGateResultsAsync(Guid tenant, Rollout r, IEnumerable<GateResultRow> results, string detailJson, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            foreach (var g in results)
            {
                await using var cmd = new NpgsqlCommand(
                    "INSERT INTO gate_results (tenant_id, rollout_id, step_index, evaluated_at, metric, status, value, \"limit\", direction, canary_samples, baseline_samples, detail) " +
                    "VALUES (@t, @r, @i, @at, @m, @s, @v, @l, @d, @cs, @bs, @dt)", conn);
                cmd.Parameters.AddWithValue("t", tenant);
                cmd.Parameters.AddWithValue("r", r.Id);
                cmd.Parameters.AddWithValue("i", r.StepIndex);
                cmd.Parameters.AddWithValue("at", g.EvaluatedAt);
                cmd.Parameters.AddWithValue("m", g.Metric);
                cmd.Parameters.AddWithValue("s", g.Status);
                cmd.Parameters.Add(new NpgsqlParameter("v", NpgsqlDbType.Double) { Value = (object?)g.Value ?? DBNull.Value });
                cmd.Parameters.AddWithValue("l", g.Limit);
                cmd.Parameters.AddWithValue("d", g.Direction);
                cmd.Parameters.AddWithValue("cs", g.CanarySamples);
                cmd.Parameters.AddWithValue("bs", g.BaselineSamples);
                cmd.Parameters.Add(new NpgsqlParameter("dt", NpgsqlDbType.Jsonb) { Value = detailJson });
                await cmd.ExecuteNonQueryAsync(ct);
            }
            return 0;
        }, ct);

    // ---------------------------------------------------------------- statistics for the judge

    /// <summary>
    /// Counts and a sample of latencies for the candidate and for the baseline, from the decisions since the step began.
    /// In the shadow step the candidate runs on every call next to the baseline. In a percent step the candidate decides for
    /// its cohort and the baseline for everyone else. Decisions are matched by the rule key, so a permission rule that was
    /// merged with others in one decision is not counted (a known limit).
    /// </summary>
    public Task<(GroupStats Candidate, GroupStats Baseline)> StatsAsync(Guid tenant, Rollout r, int latencySample = 2000, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            var candidateMode = r.Status == "shadow" ? "shadow" : "enforce";
            var candidate = await Group(conn, r, r.ToVersion, candidateMode, latencySample, ct, r.StepStartedAt);
            // At 100 percent nobody is left on the old version, so its calls from this step are none. Its calls from the
            // earlier steps of this rollout are the baseline then. Comparing with nothing would read as "blocks nothing".
            var baselineSince = r.CurrentStep == "100" ? r.StartedAt : r.StepStartedAt;
            var baseline = r.FromVersion is { } fv ? await Group(conn, r, fv, "enforce", latencySample, ct, baselineSince) : new GroupStats(0, 0, []);
            return (candidate, baseline);
        }, ct);

    private static async Task<GroupStats> Group(NpgsqlConnection conn, Rollout r, int version, string mode, int sample, CancellationToken ct, DateTimeOffset sinceTime)
    {
        const string where = "WHERE environment_id = @e AND rule = @rule AND version = @v AND mode = @m AND time >= @since";
        void Bind(NpgsqlCommand c)
        {
            c.Parameters.AddWithValue("e", r.EnvironmentId);
            c.Parameters.AddWithValue("rule", r.Key);
            c.Parameters.AddWithValue("v", version);
            c.Parameters.AddWithValue("m", mode);
            c.Parameters.AddWithValue("since", sinceTime);
        }
        int n, blocked;
        await using (var counts = new NpgsqlCommand($"SELECT count(*), count(*) FILTER (WHERE outcome = 'deny') FROM decisions {where}", conn))
        {
            Bind(counts);
            await using var rd = await counts.ExecuteReaderAsync(ct);
            await rd.ReadAsync(ct);
            n = (int)rd.GetInt64(0);
            blocked = (int)rd.GetInt64(1);
        }
        // The same counts split by agent, so the judge can allow for calls from one agent being alike.
        var agents = new List<AgentStats>();
        await using (var perAgent = new NpgsqlCommand($"SELECT count(*), count(*) FILTER (WHERE outcome = 'deny') FROM decisions {where} GROUP BY agent_id", conn))
        {
            Bind(perAgent);
            await using var rd = await perAgent.ExecuteReaderAsync(ct);
            while (await rd.ReadAsync(ct)) agents.Add(new AgentStats((int)rd.GetInt64(0), (int)rd.GetInt64(1)));
        }
        var latencies = new List<double>();
        if (n > 0)
        {
            await using var lat = new NpgsqlCommand($"SELECT latency_us FROM decisions {where} ORDER BY random() LIMIT @lim", conn);
            Bind(lat);
            lat.Parameters.AddWithValue("lim", sample);
            await using var rd = await lat.ExecuteReaderAsync(ct);
            while (await rd.ReadAsync(ct)) latencies.Add(rd.GetInt64(0));
        }
        return new GroupStats(n, blocked, latencies, agents);
    }

    /// <summary>
    /// Calls where the new version decided differently from the old one: same trace, same tool, same phase. If there was
    /// no old version, any call the new version did not allow counts.
    /// </summary>
    public Task<IReadOnlyList<DisagreementRow>> DisagreementsAsync(Guid tenant, Rollout r, int limit = 100, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<DisagreementRow>>(tenant, async conn =>
        {
            var sql = r.FromVersion is null
                ? "SELECT n.id, n.time, n.agent_id, n.tool, n.phase, 'allow', n.outcome FROM decisions n " +
                  "WHERE n.environment_id = @e AND n.rule = @rule AND n.version = @to AND n.time >= @since AND n.time <= COALESCE(@until, 'infinity'::timestamptz) AND n.outcome <> 'allow' ORDER BY n.id DESC LIMIT @lim"
                : "SELECT n.id, n.time, n.agent_id, n.tool, n.phase, o.outcome, n.outcome FROM decisions n " +
                  "JOIN decisions o ON o.environment_id = n.environment_id AND o.trace_id = n.trace_id AND o.tool = n.tool AND o.phase = n.phase " +
                  "AND o.rule = n.rule AND o.version = @from AND o.mode = 'enforce' " +
                  "WHERE n.environment_id = @e AND n.rule = @rule AND n.version = @to AND n.time >= @since AND n.time <= COALESCE(@until, 'infinity'::timestamptz) AND n.outcome <> o.outcome AND n.trace_id <> '' " +
                  "ORDER BY n.id DESC LIMIT @lim";
            await using var cmd = new NpgsqlCommand(sql, conn);
            cmd.Parameters.AddWithValue("e", r.EnvironmentId);
            cmd.Parameters.AddWithValue("rule", r.Key);
            cmd.Parameters.AddWithValue("to", r.ToVersion);
            cmd.Parameters.Add(new NpgsqlParameter("from", NpgsqlDbType.Integer) { Value = (object?)r.FromVersion ?? DBNull.Value });
            cmd.Parameters.AddWithValue("since", r.StartedAt);
            cmd.Parameters.Add(Until(r));
            cmd.Parameters.AddWithValue("lim", limit);
            var rows = new List<DisagreementRow>();
            await using var rd = await cmd.ExecuteReaderAsync(ct);
            while (await rd.ReadAsync(ct))
                rows.Add(new DisagreementRow(rd.GetInt64(0), rd.GetFieldValue<DateTimeOffset>(1), rd.GetString(2), rd.GetString(3), rd.GetString(4), rd.GetString(5), rd.GetString(6)));
            return rows;
        }, ct);

    /// <summary>
    /// Totals behind DisagreementsAsync, which only lists the latest rows. Both versions check the same call only while the
    /// new one is watched: the shadow step, or while the rollout is paused. The counts are for this rule alone: another
    /// rule may already block a call that this one newly denies. Permission rules that share a tool are enforced together
    /// and logged under a joined name, so they are not paired (ADR 0019).
    /// </summary>
    public Task<ImpactSummary> ImpactAsync(Guid tenant, Rollout r, int groupLimit = 20, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            // One row per candidate check. The gateway gives each call its own trace id; the LATERAL still keeps it to one row
            // if some other reporter reuses one.
            var pairs = r.FromVersion is null
                ? "SELECT n.agent_id, n.tool, n.phase, 'allow' AS old, n.outcome AS new FROM decisions n " +
                  "WHERE n.environment_id = @e AND n.rule = @rule AND n.version = @to AND n.mode = 'shadow' AND n.time >= @since AND n.time <= COALESCE(@until, 'infinity'::timestamptz)"
                : "SELECT n.agent_id, n.tool, n.phase, o.outcome AS old, n.outcome AS new FROM decisions n " +
                  "CROSS JOIN LATERAL (SELECT outcome FROM decisions o WHERE o.environment_id = n.environment_id AND o.trace_id = n.trace_id " +
                  "AND o.agent_id = n.agent_id AND o.tool = n.tool AND o.phase = n.phase AND o.rule = n.rule AND o.version = @from " +
                  "AND o.mode = 'enforce' ORDER BY o.id DESC LIMIT 1) o " +
                  "WHERE n.environment_id = @e AND n.rule = @rule AND n.version = @to AND n.mode = 'shadow' AND n.time >= @since AND n.time <= COALESCE(@until, 'infinity'::timestamptz) AND n.trace_id <> ''";
            void Bind(NpgsqlCommand c)
            {
                c.Parameters.AddWithValue("e", r.EnvironmentId);
                c.Parameters.AddWithValue("rule", r.Key);
                c.Parameters.AddWithValue("to", r.ToVersion);
                c.Parameters.Add(new NpgsqlParameter("from", NpgsqlDbType.Integer) { Value = (object?)r.FromVersion ?? DBNull.Value });
                c.Parameters.AddWithValue("since", r.StartedAt);
                c.Parameters.Add(Until(r));
            }

            int compared, changed, blocked, allowed;
            await using (var totals = new NpgsqlCommand(
                "SELECT count(*), count(*) FILTER (WHERE new <> old), count(*) FILTER (WHERE new = 'deny' AND old <> 'deny'), " +
                $"count(*) FILTER (WHERE old = 'deny' AND new <> 'deny') FROM ({pairs}) p", conn))
            {
                Bind(totals);
                await using var rd = await totals.ExecuteReaderAsync(ct);
                await rd.ReadAsync(ct);
                (compared, changed, blocked, allowed) = ((int)rd.GetInt64(0), (int)rd.GetInt64(1), (int)rd.GetInt64(2), (int)rd.GetInt64(3));
            }

            var groups = new List<ImpactGroup>();
            await using (var by = new NpgsqlCommand(
                $"SELECT agent_id, tool, phase, old, new, count(*) FROM ({pairs}) p WHERE new <> old " +
                "GROUP BY agent_id, tool, phase, old, new ORDER BY count(*) DESC, agent_id, tool, phase, old, new LIMIT @lim", conn))
            {
                Bind(by);
                by.Parameters.AddWithValue("lim", groupLimit);
                await using var rd = await by.ExecuteReaderAsync(ct);
                while (await rd.ReadAsync(ct))
                    groups.Add(new ImpactGroup(rd.GetString(0), rd.GetString(1), rd.GetString(2), rd.GetString(3), rd.GetString(4), (int)rd.GetInt64(5)));
            }
            return new ImpactSummary(compared, changed, blocked, allowed, changed - blocked - allowed, groups);
        }, ct);

    // A finished rollout's comparison stops when it finished. After a rollback the refused version is still watched, and
    // its later calls are not part of this rollout.
    private static NpgsqlParameter Until(Rollout r) => new("until", NpgsqlDbType.TimestampTz) { Value = (object?)r.FinishedAt ?? DBNull.Value };

    // ---------------------------------------------------------------- records

    private static async Task Record(NpgsqlConnection conn, Guid tenant, Rollout r, string kind, string actor, string message, object detail, CancellationToken ct)
    {
        await using var cmd = new NpgsqlCommand("INSERT INTO rollout_events (tenant_id, rollout_id, kind, actor, message, detail) VALUES (@t, @r, @k, @a, @m, @d)", conn);
        cmd.Parameters.AddWithValue("t", tenant);
        cmd.Parameters.AddWithValue("r", r.Id);
        cmd.Parameters.AddWithValue("k", kind);
        cmd.Parameters.AddWithValue("a", actor);
        cmd.Parameters.AddWithValue("m", message);
        cmd.Parameters.Add(new NpgsqlParameter("d", NpgsqlDbType.Jsonb) { Value = JsonSerializer.Serialize(detail) });
        await cmd.ExecuteNonQueryAsync(ct);
    }

    private static async Task Audit(NpgsqlConnection conn, Guid tenant, string actor, string action, string target, object detail, CancellationToken ct)
    {
        await using var au = new NpgsqlCommand("INSERT INTO audit_log (tenant_id, actor, action, target, detail) VALUES (@t, @a, @x, @k, @d)", conn);
        au.Parameters.AddWithValue("t", tenant);
        au.Parameters.AddWithValue("a", actor);
        au.Parameters.AddWithValue("x", action);
        au.Parameters.AddWithValue("k", target);
        au.Parameters.Add(new NpgsqlParameter("d", NpgsqlDbType.Jsonb) { Value = JsonSerializer.Serialize(detail) });
        await au.ExecuteNonQueryAsync(ct);
    }
}
