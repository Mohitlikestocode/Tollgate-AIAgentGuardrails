using System.Net.Http.Json;
using System.Text.Json;
using System.Text.Json.Serialization;
using Npgsql;

namespace Tollgate.PolicyApi;

// ---- the judge's wire format. It matches the JSON of services/canary-judge. ----

public sealed record JudgeGate(string Metric, double? Max, double? Min);

public sealed record JudgeAgent(int Samples, int Blocked);

public sealed record JudgeGroup(int Samples, int Blocked, [property: JsonPropertyName("latenciesUs")] IReadOnlyList<double> LatenciesUs,
    [property: JsonPropertyName("agents"), JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)] IReadOnlyList<JudgeAgent>? Agents = null);

public sealed record JudgeRequest(IReadOnlyList<JudgeGate> Gates, int MinSamples, JudgeGroup Canary, JudgeGroup Baseline, int Look);

public sealed record JudgeResult(string Metric, string Status, double? Value, double Limit, string Direction, int CanarySamples, int BaselineSamples, double? Low, double? High, string? Note);

public sealed record JudgeResponse(IReadOnlyList<JudgeResult> Results, string Verdict);

public interface IJudge
{
    Task<JudgeResponse> JudgeAsync(JudgeRequest request, CancellationToken ct = default);
}

public sealed class HttpJudge(HttpClient http) : IJudge
{
    public async Task<JudgeResponse> JudgeAsync(JudgeRequest request, CancellationToken ct = default)
    {
        var web = new JsonSerializerOptions(JsonSerializerDefaults.Web) { DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull };
        using var res = await http.PostAsJsonAsync("/v1/judge", request, web, ct);
        if (!res.IsSuccessStatusCode)
            throw new InvalidOperationException($"the judge answered {(int)res.StatusCode}: {await res.Content.ReadAsStringAsync(ct)}");
        return await res.Content.ReadFromJsonAsync<JudgeResponse>(web, ct) ?? throw new InvalidOperationException("the judge sent an empty answer");
    }
}

/// <summary>StallAfter is how long a step may wait for enough calls before it is paused. It is a chosen limit, not a measured one.</summary>
public sealed record ControllerOptions(TimeSpan Tick, TimeSpan EvaluateEvery, TimeSpan? StallAfter = null)
{
    public TimeSpan Stall => StallAfter ?? TimeSpan.FromHours(24);
}

/// <summary>Used when no judge is set up. It never says pass, so only rules with no checks move by themselves.</summary>
public sealed class NoJudge : IJudge
{
    public Task<JudgeResponse> JudgeAsync(JudgeRequest request, CancellationToken ct = default) =>
        Task.FromResult(new JudgeResponse(request.Gates.Select(g =>
            new JudgeResult(g.Metric, "waiting", null, g.Max ?? g.Min ?? 0, g.Max is null ? "min" : "max", 0, 0, null, null, "no judge is set up (TG_JUDGE_URL)")).ToList(), "waiting"));
}

/// <summary>
/// Judges every running rollout and moves it on, or rolls it back, by itself (ADR 0014). It holds a Postgres advisory lock
/// for as long as it runs, so with several policy-api processes only one controller works at a time.
/// A failure to reach the judge or the database never advances anything: the rollout simply waits for the next try.
/// </summary>
public sealed class RolloutController(NpgsqlDataSource source, RolloutEngine engine, IJudge judge, ControllerOptions options, ILogger<RolloutController> log) : BackgroundService
{
    private const long LockId = 7_246_002;
    private readonly Dictionary<Guid, DateTimeOffset> _lastJudged = [];
    private HashSet<Guid> _seen = [];
    private NpgsqlConnection? _lock;

    /// <summary>True once this process holds the leader lock.</summary>
    public bool IsLeader => _lock is not null;

    protected override async Task ExecuteAsync(CancellationToken stop)
    {
        log.LogInformation("Rollout controller started. It judges every {Tick} ms and each rollout at most every {Every} ms.", (int)options.Tick.TotalMilliseconds, (int)options.EvaluateEvery.TotalMilliseconds);
        while (!stop.IsCancellationRequested)
        {
            try
            {
                if (await EnsureLeaderAsync(stop)) await TickAsync(Db.DefaultTenant, stop);
            }
            catch (OperationCanceledException) when (stop.IsCancellationRequested) { break; }
            catch (Exception e)
            {
                log.LogError(e, "Controller tick failed. Nothing was advanced. Trying again.");
                await DropLockAsync();
            }
            try { await Task.Delay(options.Tick, stop); } catch (OperationCanceledException) { break; }
        }
        await DropLockAsync();
    }

    private async Task<bool> EnsureLeaderAsync(CancellationToken ct)
    {
        if (_lock is not null)
        {
            await using var ping = new NpgsqlCommand("SELECT 1", _lock); // fails if the connection, and so the lock, is gone
            await ping.ExecuteScalarAsync(ct);
            return true;
        }
        var conn = await source.OpenConnectionAsync(ct);
        await using var cmd = new NpgsqlCommand("SELECT pg_try_advisory_lock(@k)", conn);
        cmd.Parameters.AddWithValue("k", LockId);
        if (await cmd.ExecuteScalarAsync(ct) is true)
        {
            _lock = conn;
            log.LogInformation("This process is now the rollout controller.");
            return true;
        }
        await conn.DisposeAsync(); // someone else is the controller
        return false;
    }

    private async Task DropLockAsync()
    {
        if (_lock is null) return;
try
        {
            // Release the lock by name first. A pooled connection would otherwise keep it until the pool resets it.
            await using var unlock = new NpgsqlCommand("SELECT pg_advisory_unlock_all()", _lock);
            await unlock.ExecuteNonQueryAsync();
        }
        catch { /* the connection is already gone, and the lock went with it */ }
        try { await _lock.DisposeAsync(); } catch { /* nothing more to do */ }
        _lock = null;
    }

    /// <summary>One pass over every running rollout. Public so tests can drive it without waiting.</summary>
    public async Task TickAsync(Guid tenant, CancellationToken ct)
    {
        var running = await engine.ListAsync(tenant, null, activeOnly: true, ct);
        _seen = running.Select(x => x.Id).ToHashSet();
        foreach (var r in running)
        {
            try { await EvaluateAsync(tenant, r, ct); }
            catch (Exception e) when (e is not OperationCanceledException)
            {
                log.LogError(e, "Could not judge rollout {Id} of {Key}. It stays where it is.", r.Id, r.Key);
            }
        }
    }

    private async Task EvaluateAsync(Guid tenant, Rollout r, CancellationToken ct)
    {
        var now = DateTimeOffset.UtcNow;
        foreach (var gone in _lastJudged.Keys.Where(k => !_seen.Contains(k)).ToList()) _lastJudged.Remove(gone); // finished rollouts
        if ((now - r.StepStartedAt).TotalSeconds < r.MinDurationSeconds) return;
        if (_lastJudged.TryGetValue(r.Id, out var last) && now - last < options.EvaluateEvery) return;
        _lastJudged[r.Id] = now;

        var (candidate, baseline) = await engine.StatsAsync(tenant, r, ct: ct);
        var look = await engine.LooksAsync(tenant, r, ct) + 1;

        if (r.Gates.Count == 0)
        {
            // No gates: nothing can fail, so the step ends once enough calls have been seen.
            if (candidate.Samples >= r.MinSamples)
                await engine.AutoAdvanceAsync(tenant, r.Id, r.Generation, $"There are no checks on this rule. {candidate.Samples} calls were seen.", ct);
            else await PauseIfStalledAsync(tenant, r, now, ct);
            return;
        }

        var response = await judge.JudgeAsync(new JudgeRequest(
            r.Gates.Select(g => new JudgeGate(g.Metric, g.Max, g.Min)).ToList(), r.MinSamples,
            new JudgeGroup(candidate.Samples, candidate.Blocked, candidate.LatenciesUs, Agents(candidate)),
            new JudgeGroup(baseline.Samples, baseline.Blocked, baseline.LatenciesUs, Agents(baseline)), look), ct);

        var rows = response.Results.Select(x => new GateResultRow(x.Metric, x.Status, x.Value, x.Limit, x.Direction, x.CanarySamples, x.BaselineSamples, now)).ToList();
        await engine.RecordGateResultsAsync(tenant, r, rows, JsonSerializer.Serialize(new { look, verdict = response.Verdict, results = response.Results }), ct);

        switch (response.Verdict)
        {
            case "fail":
                var bad = response.Results.First(x => x.Status == "fail");
                var why = Describe(bad, watched: r.CurrentStep == "shadow");
                log.LogWarning("Rollout {Id} of {Key} failed a check at step {Step}: {Message}", r.Id, r.Key, r.CurrentStep, why);
                await engine.AutoFailAsync(tenant, r.Id, r.Generation, why + await WhatItWouldChangeAsync(tenant, r, ct), new { look, result = bad, canary = candidate.Samples, baseline = baseline.Samples }, ct);
                break;
            case "waiting":
                await PauseIfStalledAsync(tenant, r, now, ct);
                break;
            case "pass":
                await engine.AutoAdvanceAsync(tenant, r.Id, r.Generation, $"{candidate.Samples} calls on the new version and {baseline.Samples} on the old one were compared.", ct);
                break;
        }
    }

    /// <summary>
    /// One sentence for the rollback message on which watched calls the new version would have treated differently. It is
    /// extra information: if it cannot be read, the rollback goes ahead without it.
    /// </summary>
    private async Task<string> WhatItWouldChangeAsync(Guid tenant, Rollout r, CancellationToken ct)
    {
        try
        {
            var i = await engine.ImpactAsync(tenant, r, groupLimit: 1, ct);
            return i.Changed == 0 ? "" : $" While it was only watched, it decided {i.Changed} of {i.Compared} calls differently ({i.NewlyBlocked} newly blocked).";
        }
        catch (Exception e) when (e is not OperationCanceledException)
        {
            log.LogWarning(e, "Could not count what rollout {Id} would have changed.", r.Id);
            return "";
        }
    }

    private async Task PauseIfStalledAsync(Guid tenant, Rollout r, DateTimeOffset now, CancellationToken ct)
    {
        if (now - r.StepStartedAt < options.Stall) return;
        var hours = (int)Math.Round((now - r.StepStartedAt).TotalHours);
        log.LogWarning("Rollout {Id} of {Key} could not be judged for {Hours} h at step {Step}. Pausing it.", r.Id, r.Key, hours, r.CurrentStep);
        await engine.AutoPauseAsync(tenant, r.Id, r.Generation,
            $"Paused automatically. After {hours} hours at step {r.CurrentStep} there were still not enough calls to decide. Check that agents use this rule, then resume or roll back.", ct);
    }

    private static IReadOnlyList<JudgeAgent>? Agents(GroupStats g) => g.Agents is { Count: > 0 } a ? a.Select(x => new JudgeAgent(x.Samples, x.Blocked)).ToList() : null;

    /// <summary>A plain-language account of a failed gate, with the numbers. In a watched step nothing was really blocked.</summary>
    public static string Describe(JudgeResult g, bool watched = false)
    {
        var dir = g.Direction == "max" ? "over" : "under";
        return g.Metric switch
        {
            "block_rate_delta" => $"{Points(g.Value)} more calls {(watched ? "would have been" : "were")} blocked than before, {dir} the limit of {Points(g.Limit)} ({g.CanarySamples} calls on the new version, {g.BaselineSamples} on the old).",
            "p99_latency_ms_delta" => $"The slowest 1 percent of checks became {g.Value:0.##} ms slower, {dir} the limit of {g.Limit:0.##} ms ({g.CanarySamples} checks on the new version).",
            _ => $"{g.Metric} is {g.Value:0.####}, {dir} the limit of {g.Limit:0.####}.",
        };
    }

    private static string Points(double? fraction) => fraction is { } f ? $"{f * 100:0.#} percentage points" : "an unknown amount";
}
