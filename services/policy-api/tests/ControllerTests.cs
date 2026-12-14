using Microsoft.Extensions.Logging.Abstractions;
using Npgsql;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

/// <summary>A judge whose answer the test chooses, so the controller's reactions can be checked on their own.</summary>
public sealed class ScriptedJudge : IJudge
{
    public Func<JudgeRequest, JudgeResponse> Answer = r => new JudgeResponse(r.Gates.Select(g => Result(g, "waiting")).ToList(), "waiting");
    public List<JudgeRequest> Seen { get; } = [];
    public bool Fail;

    public Task<JudgeResponse> JudgeAsync(JudgeRequest request, CancellationToken ct = default)
    {
        Seen.Add(request);
        if (Fail) throw new InvalidOperationException("the judge is down");
        return Task.FromResult(Answer(request));
    }

    public static JudgeResult Result(JudgeGate g, string status, double? value = null) =>
        new(g.Metric, status, value, g.Max ?? g.Min ?? 0, g.Max is null ? "min" : "max", 30, 40, null, null, null);

    public static JudgeResponse All(JudgeRequest r, string status, double? value = null) =>
        new(r.Gates.Select(g => Result(g, status, value)).ToList(), status);
}

public class ControllerTests(DbFixture fx) : IClassFixture<DbFixture>
{
    private static string Rule(string key, string note = "", string gates = "      - { metric: block_rate_delta, max: 0.02 }\n", string minDuration = "0s") =>
        $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: {key}, project: ctl }}\n" +
        $"spec:\n  type: content_rule\n  action: redact\n  failureMode: closed\n  rollout:\n    steps: [1, 5, 100]\n    minSamplesPerStep: 5\n    minDurationPerStep: {minDuration}\n" +
        $"    gates:\n{gates}{(note == "" ? "" : "# " + note + "\n")}";

    private RolloutController Controller(IJudge judge, TimeSpan? every = null, TimeSpan? stall = null) =>
        new(fx.Source!, fx.Engine!, judge, new ControllerOptions(TimeSpan.FromMilliseconds(50), every ?? TimeSpan.Zero, stall), NullLogger<RolloutController>.Instance);

    private async Task<(Guid Tenant, string Key, Rollout Rollout)> Started(string gates = "      - { metric: block_rate_delta, max: 0.02 }\n", string minDuration = "0s")
    {
        var t = await fx.NewTenantAsync();
        var key = "rule-" + Guid.NewGuid().ToString("N")[..10];
        await fx.Store!.CreateVersionAsync(t, Rule(key, gates: gates, minDuration: minDuration), "alice");
        await fx.Db!.InTenantAsync(t, conn => fx.Publisher!.PublishAsync(conn, t, "ctl", "prod", new PublishRequest([key], null), "alice", default));
        await fx.Store.CreateVersionAsync(t, Rule(key, "v2", gates, minDuration), "alice");
        return (t, key, await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice"));
    }

    [NeedsDbFact]
    public async Task APassMovesTheRolloutOnAndAFailRollsItBack()
    {
        var (t, _, r) = await Started();
        var judge = new ScriptedJudge { Answer = req => ScriptedJudge.All(req, "pass", 0.001) };
        var c = Controller(judge);

        await c.TickAsync(t, default);
        var moved = (await fx.Engine!.GetAsync(t, r.Id))!;
        Assert.Equal(1, moved.StepIndex);
        Assert.Equal("canary", moved.Status);
        Assert.Equal("controller", (await fx.Engine.EventsAsync(t, r.Id)).First().Actor);
        Assert.Equal(1, judge.Seen.Single().Look); // the first look at the first step

        judge.Answer = req => new JudgeResponse([ScriptedJudge.Result(req.Gates[0], "fail", 0.4)], "fail");
        await c.TickAsync(t, default);
        var failed = (await fx.Engine.GetAsync(t, r.Id))!;
        Assert.Equal("rolled_back", failed.Status);
        Assert.Equal(1, failed.StepIndex); // it stays at the step where it failed
        var events = await fx.Engine.EventsAsync(t, r.Id);
        Assert.Contains(events, e => e.Kind == "gate_failed" && e.Message.Contains("40 percentage points"));
    }

    [NeedsDbFact]
    public async Task TheRollbackSaysWhichWatchedCallsWouldHaveChanged()
    {
        var t = await fx.NewTenantAsync();
        var key = "rule-" + Guid.NewGuid().ToString("N")[..10];
        var rule = Rule(key).Replace("steps: [1, 5, 100]", "steps: [shadow, 100]");
        await fx.Store!.CreateVersionAsync(t, rule, "alice");
        await fx.Db!.InTenantAsync(t, conn => fx.Publisher!.PublishAsync(conn, t, "ctl", "prod", new PublishRequest([key], null), "alice", default));
        await fx.Store.CreateVersionAsync(t, rule + "# v2\n", "alice");
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        foreach (var (version, mode, outcome) in new[] { (1, "enforce", "allow"), (2, "shadow", "deny") })
            await fx.Db!.InTenantAsync(t, async c =>
            {
                await using var cmd = new NpgsqlCommand(
                    "INSERT INTO decisions (tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, latency_us, trace_id) VALUES (@t, @e, 'a', 'x', 'request', @r, @v, @m, @o, 1, 'tr')", c);
                cmd.Parameters.AddWithValue("t", t);
                cmd.Parameters.AddWithValue("e", r.EnvironmentId);
                cmd.Parameters.AddWithValue("r", key);
                cmd.Parameters.AddWithValue("v", version);
                cmd.Parameters.AddWithValue("m", mode);
                cmd.Parameters.AddWithValue("o", outcome);
                return await cmd.ExecuteNonQueryAsync();
            });

        var judge = new ScriptedJudge { Answer = req => new JudgeResponse([ScriptedJudge.Result(req.Gates[0], "fail", 1)], "fail") };
        await Controller(judge).TickAsync(t, default);

        var events = await fx.Engine.EventsAsync(t, r.Id);
        var failed = Assert.Single(events, e => e.Kind == "gate_failed");
        Assert.Contains("would have been blocked", failed.Message);
        Assert.Contains("decided 1 of 1 calls differently (1 newly blocked)", failed.Message);
    }

    [NeedsDbFact]
    public async Task WaitingChangesNothingButIsRecordedAndCountsAsALook()
    {
        var (t, _, r) = await Started();
        var judge = new ScriptedJudge(); // waiting by default
        var c = Controller(judge);
        await c.TickAsync(t, default);
        await Task.Delay(5);
        await c.TickAsync(t, default);

        var after = (await fx.Engine!.GetAsync(t, r.Id))!;
        Assert.Equal(r.Generation, after.Generation);
        Assert.Equal(r.StepIndex, after.StepIndex);
        Assert.Equal([1, 2], judge.Seen.Select(s => s.Look)); // each pass is one more look at the same step
        Assert.Equal("waiting", Assert.Single(await fx.Engine.GateResultsAsync(t, r.Id)).Status);
    }

    [NeedsDbFact]
    public async Task ItNeverAdvancesWhenTheJudgeIsDown()
    {
        var (t, _, r) = await Started();
        var judge = new ScriptedJudge { Fail = true };
        await Controller(judge).TickAsync(t, default);
        var after = (await fx.Engine!.GetAsync(t, r.Id))!;
        Assert.Equal((r.Status, r.StepIndex, r.Generation), (after.Status, after.StepIndex, after.Generation));
        Assert.Empty(await fx.Engine.GateResultsAsync(t, r.Id));
    }

    [NeedsDbFact]
    public async Task StepsWaitForTheirMinimumDuration()
    {
        var (t, _, r) = await Started(minDuration: "1h");
        var judge = new ScriptedJudge { Answer = req => ScriptedJudge.All(req, "pass", 0) };
        await Controller(judge).TickAsync(t, default);
        Assert.Empty(judge.Seen); // too early to judge at all
        Assert.Equal(r.Generation, (await fx.Engine!.GetAsync(t, r.Id))!.Generation);
    }

    [NeedsDbFact]
    public async Task EachRolloutIsJudgedNoMoreOftenThanTheInterval()
    {
        var (t, _, _) = await Started();
        var judge = new ScriptedJudge();
        var c = Controller(judge, every: TimeSpan.FromHours(1));
        await c.TickAsync(t, default);
        await c.TickAsync(t, default);
        await c.TickAsync(t, default);
        Assert.Single(judge.Seen);
    }

    [NeedsDbFact]
    public async Task ItSendsTheJudgeTheCountsFromTheDecisionLogAndTheRulesOwnGates()
    {
        var (t, key, r) = await Started("      - { metric: block_rate_delta, max: 0.02 }\n      - { metric: p99_latency_ms_delta, max: 2 }\n");
        async Task Decide(int version, string mode, string outcome, long latency)
        {
            await fx.Db!.InTenantAsync(t, async c =>
            {
                await using var cmd = new NpgsqlCommand(
                    "INSERT INTO decisions (tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, latency_us, trace_id) VALUES (@t, @e, 'a', 'x', 'request', @r, @v, @m, @o, @l, 'tr')", c);
                cmd.Parameters.AddWithValue("t", t);
                cmd.Parameters.AddWithValue("e", r.EnvironmentId);
                cmd.Parameters.AddWithValue("r", key);
                cmd.Parameters.AddWithValue("v", version);
                cmd.Parameters.AddWithValue("m", mode);
                cmd.Parameters.AddWithValue("o", outcome);
                cmd.Parameters.AddWithValue("l", latency);
                return await cmd.ExecuteNonQueryAsync();
            });
        }
        for (var i = 0; i < 6; i++) await Decide(2, "enforce", i < 2 ? "deny" : "allow", 100 + i); // the first step is a percent step, so the new version enforces for its cohort
        for (var i = 0; i < 4; i++) await Decide(1, "enforce", "allow", 50);

        var judge = new ScriptedJudge();
        await Controller(judge).TickAsync(t, default);
        var sent = Assert.Single(judge.Seen);
        Assert.Equal((6, 2), (sent.Canary.Samples, sent.Canary.Blocked));
        Assert.Equal((4, 0), (sent.Baseline.Samples, sent.Baseline.Blocked));
        Assert.Equal(6, sent.Canary.LatenciesUs.Count);
        Assert.Equal(5, sent.MinSamples);
        Assert.Equal(["block_rate_delta", "p99_latency_ms_delta"], sent.Gates.Select(g => g.Metric));
        Assert.Equal([0.02, 2], sent.Gates.Select(g => g.Max!.Value));
    }

    [NeedsDbFact]
    public async Task ARuleWithNoGatesAdvancesOnceEnoughCallsWereSeen()
    {
        var (t, key, r) = await Started(gates: "");
        var judge = new ScriptedJudge();
        var c = Controller(judge);
        await c.TickAsync(t, default);
        Assert.Equal(r.Generation, (await fx.Engine!.GetAsync(t, r.Id))!.Generation); // nothing seen yet
        for (var i = 0; i < 5; i++)
            await fx.Db!.InTenantAsync(t, async conn =>
            {
                await using var cmd = new NpgsqlCommand(
                    "INSERT INTO decisions (tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, latency_us, trace_id) VALUES (@t, @e, 'a', 'x', 'request', @r, 2, 'enforce', 'allow', 10, 'tr')", conn);
                cmd.Parameters.AddWithValue("t", t);
                cmd.Parameters.AddWithValue("e", r.EnvironmentId);
                cmd.Parameters.AddWithValue("r", key);
                return await cmd.ExecuteNonQueryAsync();
            });
        await c.TickAsync(t, default);
        Assert.Equal(1, (await fx.Engine.GetAsync(t, r.Id))!.StepIndex);
        Assert.Empty(judge.Seen); // there was nothing to judge
    }

    [NeedsDbFact]
    public async Task AStepThatCannotBeJudgedForTooLongIsPaused()
    {
        var (t, _, r) = await Started();
        var c = Controller(new ScriptedJudge(), stall: TimeSpan.FromMilliseconds(1)); // waiting is the default answer
        await Task.Delay(20);
        await c.TickAsync(t, default);
        var after = (await fx.Engine!.GetAsync(t, r.Id))!;
        Assert.Equal("paused", after.Status);
        var e = (await fx.Engine.EventsAsync(t, r.Id)).First();
        Assert.Equal(("paused", "controller"), (e.Kind, e.Actor));
        Assert.Contains("not enough calls", e.Message);
        // A paused rollout is not judged again, and a person can resume it.
        await c.TickAsync(t, default);
        Assert.Equal("paused", (await fx.Engine.GetAsync(t, r.Id))!.Status);
        Assert.Equal("canary", (await fx.Engine.ResumeAsync(t, r.Id, "alice")).Status);
    }

    [NeedsDbFact]
    public async Task WithNoJudgeARuleWithChecksOnlyWaitsAndIsStillPausedWhenStalled()
    {
        var (t, _, r) = await Started();
        await Controller(new NoJudge()).TickAsync(t, default);
        Assert.Equal(r.Generation, (await fx.Engine!.GetAsync(t, r.Id))!.Generation); // never a pass
        await Task.Delay(20);
        await Controller(new NoJudge(), stall: TimeSpan.FromMilliseconds(1)).TickAsync(t, default);
        Assert.Equal("paused", (await fx.Engine.GetAsync(t, r.Id))!.Status);
    }

    [NeedsDbFact]
    public async Task ItSendsCountsByAgent()
    {
        var (t, key, r) = await Started();
        foreach (var (agent, n) in new[] { ("a1", 3), ("a2", 2) })
            for (var i = 0; i < n; i++)
                await fx.Db!.InTenantAsync(t, async conn =>
                {
                    await using var cmd = new NpgsqlCommand(
                        "INSERT INTO decisions (tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, latency_us, trace_id) VALUES (@t, @e, @a, 'x', 'request', @r, 2, 'enforce', @o, 10, 'tr')", conn);
                    cmd.Parameters.AddWithValue("t", t);
                    cmd.Parameters.AddWithValue("e", r.EnvironmentId);
                    cmd.Parameters.AddWithValue("a", agent);
                    cmd.Parameters.AddWithValue("r", key);
                    cmd.Parameters.AddWithValue("o", agent == "a2" && i == 0 ? "deny" : "allow");
                    return await cmd.ExecuteNonQueryAsync();
                });
        var judge = new ScriptedJudge();
        await Controller(judge).TickAsync(t, default);
        var agents = judge.Seen.Single().Canary.Agents!;
        Assert.Equal([(2, 1), (3, 0)], agents.Select(a => (a.Samples, a.Blocked)).OrderBy(a => a.Item1));
    }

    [NeedsDbFact]
    public async Task OnlyOneControllerHoldsTheLeaderLock()
    {
        var a = Controller(new ScriptedJudge());
        var b = Controller(new ScriptedJudge());
        using var cts = new CancellationTokenSource();
        await a.StartAsync(cts.Token);
        await Task.Delay(300);
        await b.StartAsync(cts.Token);
        await Task.Delay(300);
        Assert.True(a.IsLeader);
        Assert.False(b.IsLeader);
        await a.StopAsync(default); // the leader goes away: the other takes over
        var deadline = DateTime.UtcNow.AddSeconds(5);
        while (!b.IsLeader && DateTime.UtcNow < deadline) await Task.Delay(50);
        Assert.True(b.IsLeader);
        await b.StopAsync(default);
    }

    [Fact]
    public void FailedGatesAreDescribedInPlainWords()
    {
        var rate = RolloutController.Describe(new JudgeResult("block_rate_delta", "fail", 0.043, 0.02, "max", 120, 900, null, null, null));
        Assert.Contains("4.3 percentage points", rate);
        Assert.Contains("limit of 2 percentage points", rate);
        Assert.Contains("120 calls", rate);
        var latency = RolloutController.Describe(new JudgeResult("p99_latency_ms_delta", "fail", 3.456, 2, "max", 300, 300, null, null, null));
        Assert.Contains("3.46 ms slower", latency);
        Assert.Contains("block_rate_delta is", RolloutController.Describe(new JudgeResult("other", "fail", 1, 2, "max", 1, 1, null, null, null)).Replace("other", "block_rate_delta"));
    }
}
