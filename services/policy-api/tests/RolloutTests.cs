using System.Text.Json;
using Npgsql;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

public class RolloutStepTests
{
    [Fact]
    public void GoodStepsAreAccepted()
    {
        Assert.Equal(["shadow", "1", "5", "25", "100"], RolloutEngine.NormalizeSteps(["shadow", "1", "5", "25", "100"]));
        Assert.Equal(["100"], RolloutEngine.NormalizeSteps(["100"]));
        Assert.Equal(["10", "100"], RolloutEngine.NormalizeSteps([" 10 ", "100"]));
    }

    [Theory]
    [InlineData("")]
    [InlineData("shadow")]
    [InlineData("1,5,25")]
    [InlineData("5,1,100")]
    [InlineData("1,1,100")]
    [InlineData("1,shadow,100")]
    [InlineData("0,100")]
    [InlineData("+5,100")]
    [InlineData("05,100")]
    [InlineData("101")]
    [InlineData("a,100")]
    public void BadStepsAreRefused(string steps) =>
        Assert.Throws<UserError>(() => RolloutEngine.NormalizeSteps(steps.Length == 0 ? [] : steps.Split(',')));

    [Fact]
    public void TooManyStepsAreRefused() =>
        Assert.Throws<UserError>(() => RolloutEngine.NormalizeSteps(Enumerable.Range(1, 13).Select(i => i.ToString())));

    [Theory]
    [InlineData("30m", 1800)]
    [InlineData("2h", 7200)]
    [InlineData("90s", 90)]
    [InlineData("1h30m", 5400)]
    [InlineData("0s", 0)]
    [InlineData("1500ms", 1)]
    [InlineData("", 0)]
    [InlineData(null, 0)]
    public void DurationsAreRead(string? text, int seconds) => Assert.Equal(seconds, RolloutEngine.ParseDurationSeconds(text));

    [Theory]
    [InlineData("soon")]
    [InlineData("30")]
    [InlineData("30 minutes")]
    [InlineData("m30")]
    public void BadDurationsAreRefused(string text) => Assert.Throws<UserError>(() => RolloutEngine.ParseDurationSeconds(text));
}

public class RolloutTests(DbFixture fx) : IClassFixture<DbFixture>
{
    private static string Rule(string key, string note = "", string project = "roll", string steps = "[shadow, 1, 5, 100]") =>
        $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: {key}, project: {project} }}\n" +
        $"spec:\n  type: content_rule\n  action: redact\n  failureMode: closed\n  rollout:\n    steps: {steps}\n    minSamplesPerStep: 5\n    minDurationPerStep: 0s\n" +
        $"    gates:\n      - {{ metric: block_rate_delta, max: 0.02 }}\n{(note == "" ? "" : "# " + note + "\n")}";

    private static string Key() => "rule-" + Guid.NewGuid().ToString("N")[..10];

    /// <summary>A tenant with one rule whose version 1 is enforced in prod and whose version 2 exists.</summary>
    private async Task<(Guid Tenant, string Key)> Setup()
    {
        var t = await fx.NewTenantAsync();
        var key = Key();
        await fx.Store!.CreateVersionAsync(t, Rule(key), "alice");
        await fx.Db!.InTenantAsync(t, conn => fx.Publisher!.PublishAsync(conn, t, "roll", "prod", new PublishRequest([key], null), "alice", default));
        await fx.Store.CreateVersionAsync(t, Rule(key, "stricter"), "alice");
        return (t, key);
    }

    private async Task<JsonElement> Item(Guid t, string key)
    {
        var b = (await fx.Publisher!.LatestAsync(t, "roll", "prod"))!;
        return JsonDocument.Parse(b.Bundle).RootElement.GetProperty("items").EnumerateArray().Single(i => i.GetProperty("key").GetString() == key).Clone();
    }

    private static int Version(JsonElement item, string part) => item.GetProperty(part).GetProperty("version").GetInt32();

    [NeedsDbFact]
    public async Task StartingPutsTheNewVersionInShadowNextToTheOldOne()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        Assert.Equal("shadow", r.Status);
        Assert.Equal(1, r.Generation);
        Assert.Equal(1, r.FromVersion);
        Assert.Equal(2, r.ToVersion);
        Assert.Equal(["shadow", "1", "5", "100"], r.Steps);
        Assert.Equal(5, r.MinSamples);
        Assert.Equal("block_rate_delta", Assert.Single(r.Gates).Metric);

        var item = await Item(t, key);
        Assert.Equal("shadow", item.GetProperty("mode").GetString());
        Assert.Equal(0, item.GetProperty("percent").GetInt32());
        Assert.Equal(1, Version(item, "baseline"));
        Assert.Equal(2, Version(item, "candidate"));
        Assert.Equal("started", (await fx.Engine.EventsAsync(t, r.Id)).Single().Kind);
    }

    [NeedsDbFact]
    public async Task EachStepChangesTheBundleAndTheRolloutCompletesIntoTheNewVersion()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        var expectPercent = new[] { 1, 5, 100 };
        foreach (var pct in expectPercent)
        {
            var before = r.Generation;
            r = await fx.Engine.PromoteAsync(t, r.Id, "alice");
            Assert.Equal(before + 1, r.Generation);
            Assert.Equal("canary", r.Status);
            Assert.Equal(pct, r.Percent);
            var item = await Item(t, key);
            Assert.Equal("enforce", item.GetProperty("mode").GetString());
            Assert.Equal(pct, item.GetProperty("percent").GetInt32());
            Assert.Equal(2, Version(item, "candidate"));
            Assert.Equal(1, Version(item, "baseline"));
        }
        r = await fx.Engine.PromoteAsync(t, r.Id, "alice"); // past 100: done
        Assert.Equal("completed", r.Status);
        Assert.NotNull(r.FinishedAt);
        var done = await Item(t, key);
        Assert.Equal("enforce", done.GetProperty("mode").GetString());
        Assert.Equal(2, Version(done, "baseline"));
        Assert.False(done.TryGetProperty("candidate", out _));

        var kinds = (await fx.Engine.EventsAsync(t, r.Id)).Select(e => e.Kind).Reverse().ToList();
        Assert.Equal("started", kinds[0]);
        Assert.Contains("completed", kinds);
        Assert.Equal(1 + 4 + 1, kinds.Count); // started, four promotions, completed
    }

    [NeedsDbFact]
    public async Task PausingStopsTheNewVersionFromBeingEnforcedAndResumingRestoresIt()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, ["5", "100"], "prod", "alice");
        Assert.Equal("canary", r.Status);
        Assert.Equal(5, (await Item(t, key)).GetProperty("percent").GetInt32());

        var paused = await fx.Engine.PauseAsync(t, r.Id, "alice");
        Assert.Equal("paused", paused.Status);
        var item = await Item(t, key);
        Assert.Equal("shadow", item.GetProperty("mode").GetString());
        Assert.Equal(0, item.GetProperty("percent").GetInt32());
        Assert.Equal(2, Version(item, "candidate")); // still watched

        var again = await fx.Engine.PauseAsync(t, r.Id, "alice");
        Assert.Equal(paused.Generation, again.Generation); // a repeat changes nothing

        var resumed = await fx.Engine.ResumeAsync(t, r.Id, "alice");
        Assert.Equal("canary", resumed.Status);
        Assert.Equal(5, (await Item(t, key)).GetProperty("percent").GetInt32());
        Assert.True(resumed.StepStartedAt > r.StepStartedAt, "the statistics start again after a pause");
        Assert.Equal(resumed.Generation, (await fx.Engine.ResumeAsync(t, r.Id, "alice")).Generation);
    }

    [NeedsDbFact]
    public async Task RollingBackRestoresTheOldVersionAndIsFinal()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, ["5", "100"], "prod", "alice");
        var back = await fx.Engine.RollbackAsync(t, r.Id, "bob");
        Assert.Equal("rolled_back", back.Status);
        Assert.Equal(0, back.Percent);
        var item = await Item(t, key);
        // The old version is enforced again. The newer version is only watched, as for any enforced rule with a newer version.
        Assert.Equal(1, Version(item, "baseline"));
        Assert.Equal("shadow", item.GetProperty("mode").GetString());
        Assert.Equal(0, item.GetProperty("percent").GetInt32());
        Assert.Equal(back.Generation, (await fx.Engine.RollbackAsync(t, r.Id, "bob")).Generation); // idempotent

        foreach (var action in new Func<Task>[]
        {
            () => fx.Engine.PromoteAsync(t, r.Id, "bob"), () => fx.Engine.PauseAsync(t, r.Id, "bob"), () => fx.Engine.ResumeAsync(t, r.Id, "bob"),
        })
            Assert.Equal(409, (await Assert.ThrowsAsync<UserError>(action)).Status);

        // The same version can be tried again as a new rollout.
        var second = await fx.Engine.StartAsync(t, key, 2, ["100"], "prod", "alice");
        Assert.NotEqual(r.Id, second.Id);
    }

    [NeedsDbFact]
    public async Task TheControllerCanFailAndAdvanceAndIgnoresStaleJudgements()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");

        // Judged when the rollout was at generation 1, but someone paused it meanwhile: the answer is ignored.
        var paused = await fx.Engine.PauseAsync(t, r.Id, "alice");
        Assert.Null(await fx.Engine.AutoAdvanceAsync(t, r.Id, r.Generation, "numbers"));
        Assert.Null(await fx.Engine.AutoFailAsync(t, r.Id, r.Generation, "stale", new { }));
        Assert.Equal(paused.Generation, (await fx.Engine.GetAsync(t, r.Id))!.Generation);
        var running = await fx.Engine.ResumeAsync(t, r.Id, "alice");

        var next = await fx.Engine.AutoAdvanceAsync(t, r.Id, running.Generation, "all good");
        Assert.Equal("canary", next!.Status);
        Assert.Equal(1, next.Percent);
        Assert.Null(await fx.Engine.AutoAdvanceAsync(t, r.Id, running.Generation, "the same judgement twice")); // cannot skip a step

        var failed = await fx.Engine.AutoFailAsync(t, r.Id, next.Generation, "block rate is 40 points over the limit", new { metric = "block_rate_delta" });
        Assert.Equal("rolled_back", failed!.Status);
        Assert.Equal(1, failed.StepIndex); // it stays at the step where it failed
        var events = (await fx.Engine.EventsAsync(t, r.Id)).Select(e => (e.Kind, e.Actor)).ToList();
        Assert.Contains(("gate_failed", "controller"), events);
        Assert.Contains(("rolled_back", "controller"), events);
        Assert.Equal(1, Version(await Item(t, key), "baseline")); // the old version is back
    }

    [NeedsDbFact]
    public async Task OnlyOneRolloutPerRuleAndNoPointRollingOutWhatIsAlreadyEnforced()
    {
        var (t, key) = await Setup();
        await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        Assert.Equal("ROLLOUT_ACTIVE", (await Assert.ThrowsAsync<UserError>(() => fx.Engine.StartAsync(t, key, 2, null, "prod", "bob"))).Code);

        var other = await Setup();
        Assert.Equal("ALREADY_ENFORCED", (await Assert.ThrowsAsync<UserError>(() => fx.Engine.StartAsync(other.Tenant, other.Key, 1, null, "prod", "bob"))).Code);
        Assert.Equal(404, (await Assert.ThrowsAsync<UserError>(() => fx.Engine.StartAsync(other.Tenant, other.Key, 9, null, "prod", "bob"))).Status);
        Assert.Equal(404, (await Assert.ThrowsAsync<UserError>(() => fx.Engine.StartAsync(other.Tenant, "no-such-rule", 1, null, "prod", "bob"))).Status);
        Assert.Equal(404, (await Assert.ThrowsAsync<UserError>(() => fx.Engine.StartAsync(other.Tenant, other.Key, 2, null, "qa", "bob"))).Status);
        Assert.Equal(400, (await Assert.ThrowsAsync<UserError>(() => fx.Engine.StartAsync(other.Tenant, other.Key, 2, ["5", "50"], "prod", "bob"))).Status);
    }

    [NeedsDbFact]
    public async Task ARuleInARolloutCannotBeEnforcedOrUnenforcedByHand()
    {
        var (t, key) = await Setup();
        await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        foreach (var req in new[] { new PublishRequest([key], null), new PublishRequest(null, [key]) })
        {
            var err = await Assert.ThrowsAsync<UserError>(() => fx.Db!.InTenantAsync(t, conn => fx.Publisher!.PublishAsync(conn, t, "roll", "prod", req, "bob", default)));
            Assert.Equal("ROLLOUT_ACTIVE", err.Code);
        }
    }

    [NeedsDbFact]
    public async Task ParallelPromotionsNeverSkipOrRepeatAStep()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        var outcomes = await Task.WhenAll(Enumerable.Range(0, 10).Select(async _ =>
        {
            try { return (await fx.Engine.PromoteAsync(t, r.Id, "bob")).Generation; }
            catch (UserError e) { return -e.Status; }
        }));
        var final = (await fx.Engine.GetAsync(t, r.Id))!;
        Assert.Equal("completed", final.Status);
        // Shadow, 1, 5 and 100 percent: exactly four promotions can succeed (the last one completes it), whatever the interleaving,
        // and each got its own generation.
        var wins = outcomes.Where(o => o > 0).OrderBy(o => o).ToList();
        Assert.Equal([2, 3, 4, 5], wins);
        Assert.Equal(6, outcomes.Count(o => o == -409));
    }

    [NeedsDbFact]
    public async Task TenantsCannotSeeEachOthersRollouts()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        var other = await fx.NewTenantAsync();
        Assert.Null(await fx.Engine.GetAsync(other, r.Id));
        Assert.Empty(await fx.Engine.ListAsync(other, "prod"));
        Assert.Equal(404, (await Assert.ThrowsAsync<UserError>(() => fx.Engine.PauseAsync(other, r.Id, "mallory"))).Status);
        Assert.Single(await fx.Engine.ListAsync(t, "prod"));
        Assert.Empty(await fx.Engine.ListAsync(t, "dev"));
    }

    private async Task Decide(Guid tenant, Rollout r, int version, string mode, string outcome, long latencyUs, string trace, string tool = "email.send", DateTimeOffset? at = null)
    {
        await fx.Db!.InTenantAsync(tenant, async c =>
        {
            await using var cmd = new NpgsqlCommand(
                "INSERT INTO decisions (time, tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, latency_us, trace_id) " +
                "VALUES (@time, @t, @e, 'a1', @tool, 'request', @rule, @v, @m, @o, @l, @tr)", c);
            cmd.Parameters.AddWithValue("time", at ?? DateTimeOffset.UtcNow);
            cmd.Parameters.AddWithValue("t", tenant);
            cmd.Parameters.AddWithValue("e", r.EnvironmentId);
            cmd.Parameters.AddWithValue("tool", tool);
            cmd.Parameters.AddWithValue("rule", r.Key);
            cmd.Parameters.AddWithValue("v", version);
            cmd.Parameters.AddWithValue("m", mode);
            cmd.Parameters.AddWithValue("o", outcome);
            cmd.Parameters.AddWithValue("l", latencyUs);
            cmd.Parameters.AddWithValue("tr", trace);
            return await cmd.ExecuteNonQueryAsync();
        });
    }

    [NeedsDbFact]
    public async Task StatsCompareTheNewVersionWithTheOldOneInTheRightMode()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice"); // shadow
        for (var i = 0; i < 10; i++) await Decide(t, r, 2, "shadow", i < 4 ? "deny" : "allow", 50 + i, "tr" + i);
        for (var i = 0; i < 10; i++) await Decide(t, r, 1, "enforce", "allow", 40, "tr" + i);
        await Decide(t, r, 2, "enforce", "deny", 10, "elsewhere"); // not the candidate's mode in the shadow step: ignored
        await Decide(t, r, 2, "shadow", "deny", 10, "old", at: r.StepStartedAt.AddHours(-1)); // before the step began: ignored

        var (cand, baseline) = await fx.Engine.StatsAsync(t, r);
        Assert.Equal(10, cand.Samples);
        Assert.Equal(4, cand.Blocked);
        Assert.Equal(10, cand.LatenciesUs.Count);
        Assert.Equal(10, baseline.Samples);
        Assert.Equal(0, baseline.Blocked);

        // In a percent step the candidate is read from its enforced decisions instead.
        var step = await fx.Engine.PromoteAsync(t, r.Id, "alice");
        Assert.Equal(0, (await fx.Engine.StatsAsync(t, step)).Candidate.Samples); // a new step starts with a clean slate
        await Decide(t, step, 2, "enforce", "deny", 10, "x1");
        await Decide(t, step, 2, "enforce", "allow", 10, "x2");
        Assert.Equal((2, 1), ((await fx.Engine.StatsAsync(t, step)).Candidate.Samples, (await fx.Engine.StatsAsync(t, step)).Candidate.Blocked));
    }

    [NeedsDbFact]
    public async Task AtOneHundredPercentTheBaselineIsTheOldVersionsCallsFromEarlierSteps()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, ["5", "100"], "prod", "alice");
        for (var i = 0; i < 10; i++) await Decide(t, r, 1, "enforce", i < 3 ? "deny" : "allow", 40, "b" + i);
        var last = await fx.Engine.PromoteAsync(t, r.Id, "alice"); // now at 100: nobody is left on version 1
        await Decide(t, last, 2, "enforce", "allow", 10, "c1");
        var (cand, baseline) = await fx.Engine.StatsAsync(t, last);
        Assert.Equal(1, cand.Samples);
        Assert.Equal((10, 3), (baseline.Samples, baseline.Blocked)); // not an empty group that reads as "blocks nothing"
    }

    [NeedsDbFact]
    public async Task PromoteRefusesAPausedRollout()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, ["5", "100"], "prod", "alice");
        await fx.Engine.PauseAsync(t, r.Id, "alice");
        var e = await Assert.ThrowsAsync<UserError>(() => fx.Engine.PromoteAsync(t, r.Id, "bob"));
        Assert.Equal("ROLLOUT_PAUSED", e.Code);
        Assert.Equal("paused", (await fx.Engine.GetAsync(t, r.Id))!.Status);
    }

    [NeedsDbFact]
    public async Task DisagreementsAreCallsTheTwoVersionsDecidedDifferently()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        await Decide(t, r, 1, "enforce", "allow", 10, "same");
        await Decide(t, r, 2, "shadow", "allow", 10, "same");
        await Decide(t, r, 1, "enforce", "redact", 10, "differs");
        await Decide(t, r, 2, "shadow", "deny", 10, "differs", tool: "email.send");

        var rows = await fx.Engine.DisagreementsAsync(t, r);
        var d = Assert.Single(rows);
        Assert.Equal(("redact", "deny", "email.send"), (d.OldOutcome, d.NewOutcome, d.Tool));
    }

    [NeedsDbFact]
    public async Task ImpactCountsEveryComparedCallAndGroupsTheChanges()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        async Task Call(string trace, string old, string next, string tool = "email.send")
        {
            await Decide(t, r, 1, "enforce", old, 10, trace, tool: tool);
            await Decide(t, r, 2, "shadow", next, 10, trace, tool: tool);
        }
        await Call("same", "allow", "allow");
        await Call("b1", "allow", "deny");
        await Call("b2", "allow", "deny");
        await Call("freed", "deny", "allow", "chat.reply");
        await Call("hidden", "allow", "redact", "chat.reply");
        await Decide(t, r, 2, "shadow", "deny", 10, "no-partner"); // nothing to compare it with

        var s = await fx.Engine.ImpactAsync(t, r);
        Assert.Equal((5, 4, 2, 1, 1), (s.Compared, s.Changed, s.NewlyBlocked, s.NewlyAllowed, s.OtherChanges));
        Assert.Equal(("email.send", "allow", "deny", 2), (s.Groups[0].Tool, s.Groups[0].OldOutcome, s.Groups[0].NewOutcome, s.Groups[0].Calls));
        Assert.Equal(3, s.Groups.Count);
        Assert.Single((await fx.Engine.ImpactAsync(t, r, groupLimit: 1)).Groups);
    }

    [NeedsDbFact]
    public async Task ImpactStopsCountingWhenTheRolloutIsRolledBack()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        await Decide(t, r, 1, "enforce", "allow", 10, "during");
        await Decide(t, r, 2, "shadow", "deny", 10, "during");
        var done = await fx.Engine.RollbackAsync(t, r.Id, "alice");
        var later = DateTimeOffset.UtcNow.AddMinutes(10); // the refused version is still watched after a rollback
        await Decide(t, done, 1, "enforce", "allow", 10, "after", at: later);
        await Decide(t, done, 2, "shadow", "deny", 10, "after", at: later);

        var s = await fx.Engine.ImpactAsync(t, done);
        Assert.Equal((1, 1), (s.Compared, s.NewlyBlocked));
        Assert.Single(await fx.Engine.DisagreementsAsync(t, done));
    }

    [NeedsDbFact]
    public async Task ImpactDoesNotDoubleCountAReusedTraceId()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        for (var i = 0; i < 2; i++)
        {
            await Decide(t, r, 1, "enforce", "allow", 10, "one-trace");
            await Decide(t, r, 2, "shadow", "deny", 10, "one-trace");
        }
        var s = await fx.Engine.ImpactAsync(t, r);
        Assert.Equal((2, 2), (s.Compared, s.NewlyBlocked));
    }

    [NeedsDbFact]
    public async Task ARuleThatWasNeverEnforcedCountsEveryNonAllowAsADisagreement()
    {
        var t = await fx.NewTenantAsync();
        var key = Key();
        await fx.Store!.CreateVersionAsync(t, Rule(key), "alice");
        var r = await fx.Engine!.StartAsync(t, key, 1, null, "prod", "alice");
        Assert.Null(r.FromVersion);
        await Decide(t, r, 1, "shadow", "deny", 10, "a");
        await Decide(t, r, 1, "shadow", "allow", 10, "b");
        Assert.Equal("deny", Assert.Single(await fx.Engine.DisagreementsAsync(t, r)).NewOutcome);
        Assert.Equal(0, (await fx.Engine.StatsAsync(t, r)).Baseline.Samples);
    }

    [NeedsDbFact]
    public async Task GateResultsAreKeptAndTheLatestPerGateIsShown()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        GateResultRow Row(string status, double? v) => new("block_rate_delta", status, v, 0.02, "max", 30, 40, DateTimeOffset.UtcNow);
        Assert.Equal(0, await fx.Engine.LooksAsync(t, r));
        await fx.Engine.RecordGateResultsAsync(t, r, [Row("waiting", null)], "{}");
        await Task.Delay(5);
        await fx.Engine.RecordGateResultsAsync(t, r, [Row("pass", 0.004)], "{}");
        var shown = Assert.Single(await fx.Engine.GateResultsAsync(t, r.Id));
        Assert.Equal(("pass", 0.004), (shown.Status, shown.Value));
        Assert.Equal(2, await fx.Engine.LooksAsync(t, r));

        // A new step is judged afresh: the old step's results are not shown, and the looks start over.
        var next = await fx.Engine.PromoteAsync(t, r.Id, "alice");
        Assert.Empty(await fx.Engine.GateResultsAsync(t, r.Id));
        Assert.Equal(0, await fx.Engine.LooksAsync(t, next));
    }

    [NeedsDbFact]
    public async Task RolloutRecordsCannotBeChangedAfterTheFact()
    {
        var (t, key) = await Setup();
        var r = await fx.Engine!.StartAsync(t, key, 2, null, "prod", "alice");
        await fx.Engine.RecordGateResultsAsync(t, r, [new("block_rate_delta", "pass", 0, 0.02, "max", 1, 1, DateTimeOffset.UtcNow)], "{}");
        foreach (var sql in new[] { "UPDATE rollout_events SET message = 'x'", "DELETE FROM rollout_events", "TRUNCATE rollout_events", "UPDATE gate_results SET status = 'pass'", "DELETE FROM gate_results" })
        {
            var ex = await Assert.ThrowsAsync<PostgresException>(() => fx.Db!.InTenantAsync(t, async c =>
            {
                await using var cmd = new NpgsqlCommand(sql, c);
                return await cmd.ExecuteNonQueryAsync();
            }));
            Assert.Contains("append only", ex.MessageText);
        }
    }
}
