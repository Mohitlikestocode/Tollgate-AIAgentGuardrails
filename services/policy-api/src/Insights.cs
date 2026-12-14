using System.Net.Http.Json;
using System.Text.Json;
using System.Text.Json.Serialization;
using Npgsql;
using NpgsqlTypes;

namespace Tollgate.PolicyApi;

// Change Insights (ADR 0017): notice that blocking jumped, list the changes that could be the cause, and rank them.
// Only blocked-call incidents are found live. Slow-call incidents exist in the lab (services/insights-ranker) only.

/// <summary>Calls seen in one 5 minute bucket. Bad means blocked.</summary>
public sealed record Bucket(DateTimeOffset Start, long Total, long Bad)
{
    public double Rate => Total == 0 ? 0 : (double)Bad / Total;
}

public sealed record Anomaly(DateTimeOffset Start, double Baseline, double Current, double Threshold, int Buckets);

/// <summary>Finds a lasting jump in the blocked share. Pure, so it is easy to test.</summary>
public static class Detector
{
    public const int BucketMinutes = 5;
    public const int MinRun = 3;           // 15 minutes above the line before anything is raised
    public const int MinBaseline = 6;      // buckets with enough calls to know what normal is
    public const long MinPerBucket = 30;   // a bucket with fewer calls says nothing
    public const double MinJump = 0.03;    // never raise for less than 3 points, whatever the noise is
    public const double Sigmas = 4;

    private static (double P, double Line) Line(IEnumerable<Bucket> baseline)
    {
        var b = baseline.Where(x => x.Total >= MinPerBucket).ToList();
        var p = (double)b.Sum(x => x.Bad) / b.Sum(x => x.Total);
        var mean = b.Average(x => x.Rate);
        var sd = Math.Sqrt(b.Average(x => Math.Pow(x.Rate - mean, 2)));
        var binom = Math.Sqrt(p * (1 - p) / b.Average(x => x.Total));
        return (p, p + Math.Max(MinJump, Sigmas * Math.Max(sd, binom)));
    }

    private static bool Above(Bucket x, double line) => x.Total >= MinPerBucket && x.Rate > line;

    /// <summary>The anomaly that runs up to the newest bucket, or null. Buckets are oldest first and complete.</summary>
    public static Anomaly? Find(IReadOnlyList<Bucket> buckets)
    {
        var n = buckets.Count;
        if (n < MinBaseline + MinRun) return null;
        // The older half of the window sets the first line, so a long running problem does not make itself look normal.
        var first = buckets.Take(n / 2).Where(x => x.Total >= MinPerBucket).ToList();
        if (first.Count < MinBaseline) return null;
        var (_, line0) = Line(first);
        var i = n - 1;
        while (i >= 0 && Above(buckets[i], line0)) i--;
        var start = i + 1;
        if (n - start < MinRun) return null;
        var baseline = buckets.Take(start).Where(x => x.Total >= MinPerBucket).ToList();
        if (baseline.Count < MinBaseline) return null;
        var (p, line) = Line(baseline);
        var run = buckets.Skip(start).ToList();
        if (run.Count < MinRun || run.TakeLast(MinRun).Any(x => !Above(x, line))) return null;
        return new Anomaly(buckets[start].Start, p, (double)run.Sum(x => x.Bad) / Math.Max(1, run.Sum(x => x.Total)), line, run.Count);
    }

    /// <summary>True when the newest buckets are back under the line stored when the incident opened.</summary>
    public static bool Calm(IReadOnlyList<Bucket> buckets, double line)
    {
        var recent = buckets.TakeLast(MinRun).ToList();
        return recent.Count >= MinRun && recent.All(x => x.Total >= MinPerBucket && x.Rate <= line);
    }

    /// <summary>For an incident opened before the line was stored: derive it from the buckets before the start, if any remain.</summary>
    public static bool Calm(IReadOnlyList<Bucket> buckets, DateTimeOffset incidentStart)
    {
        var before = buckets.Where(x => x.Start < incidentStart && x.Total >= MinPerBucket).ToList();
        var recent = buckets.TakeLast(MinRun).ToList();
        if (before.Count < MinBaseline || recent.Count < MinRun || recent.Any(x => x.Total < MinPerBucket)) return false;
        var (_, line) = Line(before);
        return recent.All(x => x.Rate <= line);
    }
}

// ---- what the ranker is sent (snake_case, as services/insights-ranker expects) ----

public sealed record RankCounts(double PreTotal, double PreBad, double PostTotal, double PostBad);

public sealed record RankCandidate(string Id, string Kind, string Label, double ChangedMinutesBefore, double RolloutPct, RankCounts Slice, RankCounts Rest, int Overlap);

public sealed record RankedSuspect(string Id, double Score, string Reason);

public interface IRanker
{
    string Name { get; }
    Task<IReadOnlyList<RankedSuspect>> RankAsync(IReadOnlyList<RankCandidate> candidates, CancellationToken ct = default);
}

/// <summary>Calls the trained ranker (python -m tollgate_ranker.serve).</summary>
public sealed class HttpRanker(HttpClient http) : IRanker
{
    private static readonly JsonSerializerOptions Snake = new() { PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower, DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull };
    public string Name => "model";

    public async Task<IReadOnlyList<RankedSuspect>> RankAsync(IReadOnlyList<RankCandidate> candidates, CancellationToken ct = default)
    {
        // A string body carries its length. The ranker is a plain Python server and does not read chunked bodies.
        using var body = new StringContent(JsonSerializer.Serialize(new { metric = "block_rate", candidates }, Snake), System.Text.Encoding.UTF8, "application/json");
        using var res = await http.PostAsync("/v1/rank", body, ct);
        if (!res.IsSuccessStatusCode) throw new InvalidOperationException($"the ranker answered {(int)res.StatusCode}: {await res.Content.ReadAsStringAsync(ct)}");
        var answer = await res.Content.ReadFromJsonAsync<RankResponse>(Snake, ct) ?? throw new InvalidOperationException("the ranker sent an empty answer");
        return answer.Suspects;
    }

    private sealed record RankResponse(List<RankedSuspect> Suspects);
}

/// <summary>
/// Used when no ranker is set up or it cannot be reached. It orders by how much more the change's own calls moved than
/// all other calls did. It is a plain rule, not the trained model, and the incident says so.
/// </summary>
public sealed class RuleRanker : IRanker
{
    public string Name => "rule";

    public Task<IReadOnlyList<RankedSuspect>> RankAsync(IReadOnlyList<RankCandidate> candidates, CancellationToken ct = default)
    {
        static double Rate(double bad, double total) => total <= 0 ? 0 : bad / total;
        var scored = candidates.Select(c =>
        {
            var (a0, a1) = (Rate(c.Slice.PreBad, c.Slice.PreTotal), Rate(c.Slice.PostBad, c.Slice.PostTotal));
            var (r0, r1) = (Rate(c.Rest.PreBad, c.Rest.PreTotal), Rate(c.Rest.PostBad, c.Rest.PostTotal));
            return (c, a0, a1, dd: (a1 - a0) - (r1 - r0), restMoved: r1 - r0);
        }).OrderByDescending(x => x.dd).ToList();
        var top = Math.Max(scored.Count == 0 ? 0 : scored[0].dd, 1e-9);
        IReadOnlyList<RankedSuspect> result = scored.Select(x => new RankedSuspect(x.c.Id, Math.Round(Math.Clamp(x.dd / top, 0, 1), 4), Reason(x.c, x.a0, x.a1, x.dd, x.restMoved))).ToList();
        return Task.FromResult(result);
    }

    public static string Reason(RankCandidate c, double before, double after, double dd, double restMoved)
    {
        var when = $"Changed {c.ChangedMinutesBefore:0} minutes before the problem.";
        if (dd > 0.01)
        {
            var elsewhere = Math.Abs(restMoved) >= 0.005 ? $" Elsewhere it moved {restMoved * 100:+0.0;-0.0} points." : " Elsewhere it did not move.";
            var live = c.RolloutPct < 100 ? $" It was live for {c.RolloutPct:0}% of traffic." : "";
            return $"{when} Calls it can affect went from {before * 100:0.0}% blocked to {after * 100:0.0}%.{elsewhere}{live}";
        }
        return $"{when} Calls it can affect did not change much ({before * 100:0.0}% to {after * 100:0.0}% blocked).";
    }
}

// ---- what is stored and shown ----

public sealed record ChangeEventView(Guid Id, string Environment, string Kind, string Label, DateTimeOffset ChangedAt, JsonElement Scope, string Source);

public sealed record Scope(string[]? Rules, string[]? Agents)
{
    public static readonly Scope All = new(null, null);

    public static Scope From(JsonElement e)
    {
        string[]? Get(string name) => e.ValueKind == JsonValueKind.Object && e.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.Array
            ? v.EnumerateArray().Select(x => x.GetString() ?? "").Where(s => s.Length > 0).ToArray() : null;
        var (r, a) = (Get("rules"), Get("agents"));
        if ((r?.Length ?? 0) > 50 || (a?.Length ?? 0) > 50 || (r ?? []).Concat(a ?? []).Any(x => x.Length > 200))
            throw new UserError("INVALID_REQUEST", "scope may list at most 50 rules and 50 agent prefixes, each at most 200 characters.");
        return new Scope(r is { Length: > 0 } ? r : null, a is { Length: > 0 } ? a : null);
    }

    /// <summary>Whether two changes can touch some of the same calls. When it is not known the answer is yes.</summary>
    public bool Overlaps(Scope o)
    {
        if (Rules is not null && o.Rules is not null && !Rules.Intersect(o.Rules).Any() && Agents is null && o.Agents is null) return false;
        if (Agents is not null && o.Agents is not null && Rules is null && o.Rules is null)
            return Agents.Any(a => o.Agents.Any(b => a.StartsWith(b, StringComparison.Ordinal) || b.StartsWith(a, StringComparison.Ordinal)));
        return true;
    }
}

/// <summary>One thing that changed, with how to measure its effect.</summary>
public sealed record ChangeCandidate(string Id, string Kind, string Label, string PolicyKey, DateTimeOffset ChangedAt, double RolloutPct, Scope Scope);

public sealed class InsightsStore(Db db, RolloutEngine rollouts, IRanker ranker, ILogger<InsightsStore> log)
{
    public static readonly string[] Environments = ["dev", "staging", "prod"];
    private const int SeriesBuckets = 36;           // three hours
    private static readonly TimeSpan Before = TimeSpan.FromMinutes(60), Lookback = TimeSpan.FromHours(2);
    private const int MaxSuspects = 5;

    private static readonly JsonSerializerOptions Web = new(JsonSerializerDefaults.Web);

    // ---------------------------------------------------------------- reported changes

    public Task<Guid> AddChangeAsync(Guid tenant, string env, string kind, string label, DateTimeOffset changedAt, JsonElement scope, string source, CancellationToken ct = default)
    {
        if (!Environments.Contains(env)) throw new UserError("INVALID_REQUEST", "env must be dev, staging or prod.");
        if (kind is not ("model_version" or "deploy" or "config" or "terraform"))
            throw new UserError("INVALID_REQUEST", "kind must be model_version, deploy, config or terraform. Rule changes are read from rollouts.");
        if (string.IsNullOrWhiteSpace(label) || label.Length > 200) throw new UserError("INVALID_REQUEST", "label is required and at most 200 characters.");
        if (changedAt > DateTimeOffset.UtcNow.AddMinutes(5)) throw new UserError("INVALID_REQUEST", "changedAt is in the future.");
        var s = Scope.From(scope);
        var clean = JsonSerializer.Serialize(new { rules = s.Rules ?? [], agents = s.Agents ?? [] });
        return db.InTenantAsync(tenant, async conn =>
        {
            var id = Guid.NewGuid();
            await using var cmd = new NpgsqlCommand("INSERT INTO change_events (id, tenant_id, environment, kind, label, changed_at, scope, source) VALUES (@id, @t, @e, @k, @l, @at, @s::jsonb, @src)", conn);
            cmd.Parameters.AddWithValue("id", id);
            cmd.Parameters.AddWithValue("t", tenant);
            cmd.Parameters.AddWithValue("e", env);
            cmd.Parameters.AddWithValue("k", kind);
            cmd.Parameters.AddWithValue("l", label.Trim());
            cmd.Parameters.AddWithValue("at", changedAt.ToUniversalTime());
            cmd.Parameters.AddWithValue("s", clean);
            cmd.Parameters.AddWithValue("src", (source ?? "").Length > 100 ? source![..100] : source ?? "");
            await cmd.ExecuteNonQueryAsync(ct);
            return id;
        }, ct);
    }

    public Task<IReadOnlyList<ChangeEventView>> ChangesAsync(Guid tenant, string env, DateTimeOffset since, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<ChangeEventView>>(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand("SELECT id, environment, kind, label, changed_at, scope, source FROM change_events WHERE environment = @e AND changed_at >= @s ORDER BY changed_at DESC LIMIT 200", conn);
            cmd.Parameters.AddWithValue("e", env);
            cmd.Parameters.AddWithValue("s", since);
            var rows = new List<ChangeEventView>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct))
                rows.Add(new ChangeEventView(r.GetGuid(0), r.GetString(1), r.GetString(2), r.GetString(3), r.GetFieldValue<DateTimeOffset>(4), JsonDocument.Parse(r.GetString(5)).RootElement.Clone(), r.GetString(6)));
            return rows;
        }, ct);

    // ---------------------------------------------------------------- reading calls

    /// <summary>Complete 5 minute buckets of enforced calls, oldest first, with empty buckets filled in.</summary>
    public Task<IReadOnlyList<Bucket>> BucketsAsync(Guid tenant, string env, DateTimeOffset now, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<Bucket>>(tenant, async conn =>
        {
            var until = Floor(now);
            var since = until - TimeSpan.FromMinutes(Detector.BucketMinutes * SeriesBuckets);
            await using var cmd = new NpgsqlCommand(
                "SELECT date_bin('5 minutes', d.time, TIMESTAMPTZ '2000-01-01 00:00:00+00'), " + DecisionStore.Calls + ", " + DecisionStore.Calls + " FILTER (WHERE d.outcome = 'deny') " +
                "FROM decisions d JOIN environments e ON e.id = d.environment_id WHERE e.name = @env AND d.mode = 'enforce' AND d.time >= @since AND d.time < @until GROUP BY 1", conn);
            cmd.Parameters.AddWithValue("env", env);
            cmd.Parameters.AddWithValue("since", since);
            cmd.Parameters.AddWithValue("until", until);
            var found = new Dictionary<DateTimeOffset, (long, long)>();
            await using (var r = await cmd.ExecuteReaderAsync(ct))
                while (await r.ReadAsync(ct)) found[r.GetFieldValue<DateTimeOffset>(0).ToUniversalTime()] = (r.GetInt64(1), r.GetInt64(2));
            var list = new List<Bucket>();
            for (var t = since; t < until; t += TimeSpan.FromMinutes(Detector.BucketMinutes))
            {
                var (total, bad) = found.TryGetValue(t, out var v) ? v : (0, 0);
                list.Add(new Bucket(t, total, bad));
            }
            return list;
        }, ct);

    public static DateTimeOffset Floor(DateTimeOffset t)
    {
        var ticks = TimeSpan.FromMinutes(Detector.BucketMinutes).Ticks;
        return new DateTimeOffset(t.UtcTicks - t.UtcTicks % ticks, TimeSpan.Zero);
    }

    private static async Task<(long Total, long Bad)> CountAsync(NpgsqlConnection conn, string env, DateTimeOffset from, DateTimeOffset to, Scope scope, CancellationToken ct)
    {
        await using var cmd = new NpgsqlCommand(
            "SELECT " + DecisionStore.Calls + ", " + DecisionStore.Calls + " FILTER (WHERE d.outcome = 'deny') FROM decisions d JOIN environments e ON e.id = d.environment_id " +
            "WHERE e.name = @env AND d.mode = 'enforce' AND d.time >= @from AND d.time < @to " +
            "AND (@rules::text[] IS NULL OR d.rule = ANY(@rules)) " +
            "AND (@agents::text[] IS NULL OR EXISTS (SELECT 1 FROM unnest(@agents::text[]) p WHERE starts_with(d.agent_id, p)))", conn);
        cmd.Parameters.AddWithValue("env", env);
        cmd.Parameters.AddWithValue("from", from);
        cmd.Parameters.AddWithValue("to", to);
        cmd.Parameters.Add(new NpgsqlParameter("rules", NpgsqlDbType.Array | NpgsqlDbType.Text) { Value = (object?)scope.Rules ?? DBNull.Value });
        cmd.Parameters.Add(new NpgsqlParameter("agents", NpgsqlDbType.Array | NpgsqlDbType.Text) { Value = (object?)scope.Agents ?? DBNull.Value });
        await using var r = await cmd.ExecuteReaderAsync(ct);
        await r.ReadAsync(ct);
        return (r.GetInt64(0), r.GetInt64(1));
    }

    // ---------------------------------------------------------------- candidates and evidence

    /// <summary>Every change in the two hours before the anomaly: rule rollouts that enforce, and reported changes.</summary>
    public async Task<IReadOnlyList<ChangeCandidate>> CandidatesAsync(Guid tenant, string env, DateTimeOffset anomalyStart, CancellationToken ct)
    {
        var list = new List<ChangeCandidate>();
        foreach (var r in await rollouts.ListAsync(tenant, env, activeOnly: false, ct))
        {
            if (r.Status == "shadow") continue; // a shadow rollout blocks nothing
            if (r.Status == "rolled_back" && r.FinishedAt is { } done && done <= anomalyStart) continue;
            var at = r.StepStartedAt < anomalyStart ? r.StepStartedAt : r.StartedAt;
            if (at >= anomalyStart || at < anomalyStart - Lookback) continue;
            list.Add(new ChangeCandidate(r.Id.ToString(), "policy_version", $"{ConsoleApi.Humanize(r.Key)} v{r.ToVersion}", r.Key, at, Math.Clamp(r.Percent, 1, 100), new Scope([r.Key], null)));
        }
        foreach (var c in await ChangesAsync(tenant, env, anomalyStart - Lookback, ct))
            if (c.ChangedAt < anomalyStart)
                list.Add(new ChangeCandidate(c.Id.ToString(), c.Kind, c.Label, "", c.ChangedAt, 100, Scope.From(c.Scope)));
        return list;
    }

    public Task<IReadOnlyList<RankCandidate>> EvidenceAsync(Guid tenant, string env, DateTimeOffset start, DateTimeOffset now, IReadOnlyList<ChangeCandidate> cands, CancellationToken ct) =>
        db.InTenantAsync<IReadOnlyList<RankCandidate>>(tenant, async conn =>
        {
            var preFrom = start - Before;
            var all = (Pre: await CountAsync(conn, env, preFrom, start, Scope.All, ct), Post: await CountAsync(conn, env, start, now, Scope.All, ct));
            var rows = new List<RankCandidate>();
            foreach (var c in cands)
            {
                var pre = await CountAsync(conn, env, preFrom, start, c.Scope, ct);
                var post = await CountAsync(conn, env, start, now, c.Scope, ct);
                var overlap = cands.Count(o => o.Id != c.Id && c.Scope.Overlaps(o.Scope));
                rows.Add(new RankCandidate(c.Id, c.Kind, c.Label, (start - c.ChangedAt).TotalMinutes, c.RolloutPct,
                    new RankCounts(pre.Total, pre.Bad, post.Total, post.Bad),
                    new RankCounts(Math.Max(0, all.Pre.Total - pre.Total), Math.Max(0, all.Pre.Bad - pre.Bad), Math.Max(0, all.Post.Total - post.Total), Math.Max(0, all.Post.Bad - post.Bad)),
                    overlap));
            }
            return rows;
        }, ct);

    // ---------------------------------------------------------------- the incident

    /// <summary>
    /// Looks at one environment. Opens an incident when blocking has jumped and stayed up, and resolves an open one when it
    /// has calmed. Returns the id of an incident it opened, if any. Public so tests can pass the time themselves.
    /// </summary>
    public async Task<Guid?> RunAsync(Guid tenant, string env, DateTimeOffset now, CancellationToken ct = default)
    {
        var buckets = await BucketsAsync(tenant, env, now, ct);
        var open = await OpenIncidentAsync(tenant, env, ct);
        if (open is { } o)
        {
            var calm = o.Line is { } line ? Detector.Calm(buckets, line) : Detector.Calm(buckets, o.Started);
            if (calm) await ResolveAsync(tenant, o.Id, now, ct);
            return null;
        }
        if (Detector.Find(buckets) is not { } a) return null;

        var cands = await CandidatesAsync(tenant, env, a.Start, ct);
        var evidence = cands.Count == 0 ? [] : await EvidenceAsync(tenant, env, a.Start, Floor(now), cands, ct);
        IReadOnlyList<RankedSuspect> ranked = [];
        var by = ranker.Name;
        if (evidence.Count > 0)
        {
            try { ranked = await ranker.RankAsync(evidence, ct); }
            catch (Exception e) when (e is not OperationCanceledException)
            {
                log.LogWarning(e, "The ranker could not be reached. Falling back to the simple rule.");
                ranked = await new RuleRanker().RankAsync(evidence, ct);
                by = "rule";
            }
        }
        var byId = cands.ToDictionary(c => c.Id);
        // Trust the ranker for order only. Drop ids it made up or repeated, and put back any it left out at the end.
        var seen = new HashSet<string>();
        ranked = ranked.Where(s => byId.ContainsKey(s.Id) && seen.Add(s.Id)).ToList();
        if (ranked.Count < evidence.Count)
            ranked = ranked.Concat((await new RuleRanker().RankAsync(evidence, ct)).Where(s => seen.Add(s.Id))).ToList();
        var suspects = ranked.Take(MaxSuspects).Select(s => new
        {
            changeId = s.Id, policyKey = byId[s.Id].PolicyKey, label = byId[s.Id].Label, score = s.Score, reason = s.Reason, changedAt = byId[s.Id].ChangedAt,
        }).ToList();

        var series = buckets.Select(b => Math.Round(b.Rate * 100, 2)).ToList();
        var marker = suspects.Count > 0 ? Math.Clamp(buckets.ToList().FindLastIndex(b => b.Start <= suspects[0].changedAt), 0, buckets.Count - 1) : buckets.ToList().FindIndex(b => b.Start >= a.Start);
        var jump = (a.Current - a.Baseline) * 100;
        var severity = jump >= 15 ? "high" : jump >= 7 ? "medium" : "low";
        var summary = $"The share of blocked decisions rose from {a.Baseline * 100:0.0}% to {a.Current * 100:0.0}% starting around {a.Start:HH:mm} UTC. " +
            (suspects.Count > 0
                ? $"{cands.Count} changes in the two hours before were checked. The most likely cause is {suspects[0].label}." + (by == "rule" ? " The trained ranker was not used, so this order comes from a simple rule." : "")
                : "No changes were found in the two hours before, so there is no suspect.");
        var id = Guid.NewGuid();
        try
        {
            await db.InTenantAsync(tenant, async conn =>
            {
                await using var cmd = new NpgsqlCommand(
                    "INSERT INTO incidents (id, tenant_id, environment, metric, title, summary, severity, started_at, series, change_marker_index, suspects, ranked_by, evidence, threshold, baseline) " +
                    "VALUES (@id, @t, @e, 'block_rate', @title, @sum, @sev, @start, @series::jsonb, @mark, @sus::jsonb, @by, @ev::jsonb, @thr, @base)", conn);
                cmd.Parameters.AddWithValue("id", id);
                cmd.Parameters.AddWithValue("t", tenant);
                cmd.Parameters.AddWithValue("e", env);
                cmd.Parameters.AddWithValue("title", $"More calls blocked than usual in {env}");
                cmd.Parameters.AddWithValue("sum", summary);
                cmd.Parameters.AddWithValue("sev", severity);
                cmd.Parameters.AddWithValue("start", a.Start);
                cmd.Parameters.AddWithValue("series", JsonSerializer.Serialize(series));
                cmd.Parameters.AddWithValue("mark", marker);
                cmd.Parameters.AddWithValue("sus", JsonSerializer.Serialize(suspects, Web));
                cmd.Parameters.AddWithValue("by", by);
                cmd.Parameters.AddWithValue("thr", a.Threshold);
                cmd.Parameters.AddWithValue("base", a.Baseline);
                cmd.Parameters.AddWithValue("ev", JsonSerializer.Serialize(evidence, new JsonSerializerOptions { PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower }));
                await cmd.ExecuteNonQueryAsync(ct);
                return 0;
            }, ct);
        }
        catch (PostgresException e) when (e.SqlState == PostgresErrorCodes.UniqueViolation)
        {
            return null; // another process opened it first
        }
        log.LogWarning("Incident opened in {Env}: blocking rose from {From:P1} to {To:P1}. Top suspect: {Top}.", env, a.Baseline, a.Current, suspects.FirstOrDefault()?.label ?? "none");
        return id;
    }

    private Task<(Guid Id, DateTimeOffset Started, double? Line)?> OpenIncidentAsync(Guid tenant, string env, CancellationToken ct) =>
        db.InTenantAsync<(Guid, DateTimeOffset, double?)?>(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand("SELECT id, started_at, threshold FROM incidents WHERE environment = @e AND status = 'open'", conn);
            cmd.Parameters.AddWithValue("e", env);
            await using var r = await cmd.ExecuteReaderAsync(ct);
            return await r.ReadAsync(ct) ? (r.GetGuid(0), r.GetFieldValue<DateTimeOffset>(1), r.IsDBNull(2) ? null : r.GetDouble(2)) : null;
        }, ct);

    private Task ResolveAsync(Guid tenant, Guid id, DateTimeOffset now, CancellationToken ct) =>
        db.InTenantAsync(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand("UPDATE incidents SET status = 'resolved', resolved_at = @n WHERE id = @id AND status = 'open'", conn);
            cmd.Parameters.AddWithValue("id", id);
            cmd.Parameters.AddWithValue("n", now);
            return await cmd.ExecuteNonQueryAsync(ct);
        }, ct);

    // ---------------------------------------------------------------- reading incidents (the shape web/src/lib/types.ts expects)

    private const string IncidentSelect = "SELECT id, title, summary, severity, started_at, series, change_marker_index, suspects, status, ranked_by FROM incidents ";

    private static object Read(NpgsqlDataReader r) => new
    {
        id = r.GetGuid(0).ToString(), title = r.GetString(1), summary = r.GetString(2), severity = r.GetString(3),
        startedAt = r.GetFieldValue<DateTimeOffset>(4), metricLabel = "Blocked calls (share)",
        series = JsonSerializer.Deserialize<double[]>(r.GetString(5)), changeMarkerIndex = r.GetInt32(6),
        suspects = JsonSerializer.Deserialize<JsonElement>(r.GetString(7)), status = r.GetString(8), rankedBy = r.GetString(9),
    };

    public Task<IReadOnlyList<object>> ListAsync(Guid tenant, string env, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<object>>(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand(IncidentSelect + "WHERE environment = @e ORDER BY started_at DESC LIMIT 100", conn);
            cmd.Parameters.AddWithValue("e", env);
            var rows = new List<object>();
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct)) rows.Add(Read(r));
            return rows;
        }, ct);

    public Task<object?> GetAsync(Guid tenant, Guid id, CancellationToken ct = default) =>
        db.InTenantAsync<object?>(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand(IncidentSelect + "WHERE id = @id", conn);
            cmd.Parameters.AddWithValue("id", id);
            await using var r = await cmd.ExecuteReaderAsync(ct);
            return await r.ReadAsync(ct) ? Read(r) : null;
        }, ct);
}

/// <summary>Runs the detector for every environment once a minute. One process at a time, by advisory lock, like the rollout controller.</summary>
public sealed class IncidentWorker(NpgsqlDataSource source, InsightsStore store, TimeSpan tick, ILogger<IncidentWorker> log) : BackgroundService
{
    private const long LockId = 7_246_003;
    private NpgsqlConnection? _lock;

    protected override async Task ExecuteAsync(CancellationToken stop)
    {
        log.LogInformation("Change Insights started. It looks for incidents every {Seconds} s.", (int)tick.TotalSeconds);
        while (!stop.IsCancellationRequested)
        {
            try
            {
                if (await EnsureLeaderAsync(stop))
                    foreach (var env in InsightsStore.Environments) await store.RunAsync(Db.DefaultTenant, env, DateTimeOffset.UtcNow, stop);
            }
            catch (OperationCanceledException) when (stop.IsCancellationRequested) { break; }
            catch (Exception e)
            {
                log.LogError(e, "Change Insights could not finish a pass. Trying again.");
                await DropLockAsync();
            }
            try { await Task.Delay(tick, stop); } catch (OperationCanceledException) { break; }
        }
        await DropLockAsync();
    }

    private async Task<bool> EnsureLeaderAsync(CancellationToken ct)
    {
        if (_lock is not null)
        {
            await using var ping = new NpgsqlCommand("SELECT 1", _lock);
            await ping.ExecuteScalarAsync(ct);
            return true;
        }
        var conn = await source.OpenConnectionAsync(ct);
        await using var cmd = new NpgsqlCommand("SELECT pg_try_advisory_lock(@k)", conn);
        cmd.Parameters.AddWithValue("k", LockId);
        if (await cmd.ExecuteScalarAsync(ct) is true) { _lock = conn; return true; }
        await conn.DisposeAsync();
        return false;
    }

    private async Task DropLockAsync()
    {
        if (_lock is null) return;
        try
        {
            await using var unlock = new NpgsqlCommand("SELECT pg_advisory_unlock_all()", _lock);
            await unlock.ExecuteNonQueryAsync();
        }
        catch { /* the connection is gone and the lock with it */ }
        try { await _lock.DisposeAsync(); } catch { /* nothing more to do */ }
        _lock = null;
    }
}
