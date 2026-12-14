using System.Text.Json;
using Microsoft.Extensions.Logging.Abstractions;
using Npgsql;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

public class DetectorTests
{
    private static readonly DateTimeOffset T0 = new(2026, 12, 2, 6, 0, 0, TimeSpan.Zero);

    private static List<Bucket> Series(params (int n, double rate, long total)[] parts)
    {
        var list = new List<Bucket>();
        foreach (var (n, rate, total) in parts)
            for (var i = 0; i < n; i++) list.Add(new Bucket(T0.AddMinutes(5 * list.Count), total, (long)Math.Round(total * rate)));
        return list;
    }

    [Fact]
    public void AFlatSeriesRaisesNothing() => Assert.Null(Detector.Find(Series((36, 0.04, 200))));

    [Fact]
    public void ALastingJumpIsFoundAndStartsAtTheFirstBadBucket()
    {
        var a = Detector.Find(Series((28, 0.04, 200), (8, 0.20, 200)));
        Assert.NotNull(a);
        Assert.Equal(T0.AddMinutes(5 * 28), a!.Start);
        Assert.Equal(8, a.Buckets);
        Assert.InRange(a.Baseline, 0.035, 0.045);
        Assert.InRange(a.Current, 0.19, 0.21);
    }

    [Fact]
    public void ABlipOfTwoBucketsIsIgnored() => Assert.Null(Detector.Find(Series((33, 0.04, 200), (1, 0.30, 200), (2, 0.04, 200))));

    [Fact]
    public void AJumpOfLessThanThreePointsIsIgnored() => Assert.Null(Detector.Find(Series((28, 0.040, 5000), (8, 0.060, 5000))));

    [Fact]
    public void BucketsWithTooFewCallsSaySNothing()
    {
        // The jump is real but each bucket holds 10 calls, so nothing can be said.
        Assert.Null(Detector.Find(Series((28, 0.04, 10), (8, 0.50, 10))));
    }

    [Fact]
    public void ANoisyBaselineNeedsABiggerJump()
    {
        var noisy = new List<Bucket>();
        var rates = new[] { 0.02, 0.10, 0.03, 0.12, 0.04, 0.09, 0.02, 0.11, 0.05, 0.08, 0.03, 0.10, 0.04, 0.09, 0.02, 0.12, 0.03, 0.10, 0.05, 0.08, 0.04, 0.11, 0.03, 0.09, 0.02, 0.10, 0.04, 0.12 };
        foreach (var r in rates) noisy.Add(new Bucket(T0.AddMinutes(5 * noisy.Count), 300, (long)(300 * r)));
        for (var i = 0; i < 8; i++) noisy.Add(new Bucket(T0.AddMinutes(5 * noisy.Count), 300, (long)(300 * 0.13)));
        Assert.Null(Detector.Find(noisy)); // 13% is inside what this series does on its own
    }

    [Fact]
    public void AnOldIncidentStillResolvesFromItsStoredLine()
    {
        // Only 8 buckets are left in view and all of them are after the incident began. The stored line is enough.
        var s = Series((8, 0.04, 200));
        Assert.True(Detector.Calm(s, 0.09));
        Assert.False(Detector.Calm(Series((8, 0.20, 200)), 0.09));
        Assert.False(Detector.Calm(Series((8, 0.04, 5)), 0.09)); // too few calls to say
    }

    [Fact]
    public void CalmNeedsTheNewestBucketsBackUnderTheLine()
    {
        var s = Series((28, 0.04, 200), (4, 0.20, 200), (4, 0.04, 200));
        Assert.True(Detector.Calm(s, T0.AddMinutes(5 * 28)));
        Assert.False(Detector.Calm(Series((28, 0.04, 200), (8, 0.20, 200)), T0.AddMinutes(5 * 28)));
    }
}

public class InsightsTests(DbFixture fx) : IClassFixture<DbFixture>
{
    private static string Rule(string key, string note = "") =>
        $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: {key}, project: ins }}\n" +
        "spec:\n  type: content_rule\n  action: redact\n  failureMode: closed\n  rollout:\n    steps: [1, 5, 100]\n    minSamplesPerStep: 5\n    minDurationPerStep: 0s\n" +
        $"    gates:\n      - {{ metric: block_rate_delta, max: 0.02 }}\n{(note == "" ? "" : "# " + note + "\n")}";

    private InsightsStore Store(IRanker? ranker = null) => new(fx.Db!, fx.Engine!, ranker ?? new RuleRanker(), NullLogger<InsightsStore>.Instance);

    /// <summary>A rule that is live at 1 percent, with its rollout shown as started the given number of minutes ago.</summary>
    private async Task<(string Key, Guid Env)> RolloutAsync(Guid t, DateTimeOffset now, int minutesAgo)
    {
        var key = "r-" + Guid.NewGuid().ToString("N")[..8];
        await fx.Store!.CreateVersionAsync(t, Rule(key), "alice");
        await fx.Db!.InTenantAsync(t, conn => fx.Publisher!.PublishAsync(conn, t, "ins", "prod", new PublishRequest([key], null), "alice", default));
        await fx.Store.CreateVersionAsync(t, Rule(key, "v2"), "alice");
        var r = await fx.Engine!.StartAsync(t, key, 2, ["100"], "prod", "alice"); // live for everyone, so a big shift in its calls is what a real one looks like
        await fx.Db.InTenantAsync(t, async conn =>
        {
            await using var cmd = new NpgsqlCommand("UPDATE rollouts SET started_at = @a, step_started_at = @a WHERE id = @id", conn);
            cmd.Parameters.AddWithValue("a", now.AddMinutes(-minutesAgo));
            cmd.Parameters.AddWithValue("id", r.Id);
            return await cmd.ExecuteNonQueryAsync();
        });
        return (key, r.EnvironmentId);
    }

    /// <summary>One decision row for each of 'count' calls, spread over one 5 minute bucket that starts at 'from'.</summary>
    private Task Seed(Guid t, Guid env, string rule, string agent, DateTimeOffset from, int count, int denied) =>
        fx.Db!.InTenantAsync(t, async conn =>
        {
            await using var cmd = new NpgsqlCommand(
                "INSERT INTO decisions (time, tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, latency_us, trace_id) " +
                "SELECT @from + (g * interval '1 second'), @t, @e, @a, 'x', 'request', @r, 2, 'enforce', CASE WHEN g < @d THEN 'deny' ELSE 'allow' END, 10, @r || g FROM generate_series(0, @n - 1) g", conn);
            cmd.Parameters.AddWithValue("from", from);
            cmd.Parameters.AddWithValue("t", t);
            cmd.Parameters.AddWithValue("e", env);
            cmd.Parameters.AddWithValue("a", agent);
            cmd.Parameters.AddWithValue("r", rule);
            cmd.Parameters.AddWithValue("n", count);
            cmd.Parameters.AddWithValue("d", denied);
            return await cmd.ExecuteNonQueryAsync();
        });

    [NeedsDbFact]
    public async Task ACallCheckedByTwoRulesIsOneCall()
    {
        var t = await fx.NewTenantAsync();
        var (_, env) = await RolloutAsync(t, DateTimeOffset.UtcNow, 10);
        var now = DateTimeOffset.UtcNow;
        var from = InsightsStore.Floor(now).AddMinutes(-5);
        // Two rules check the same ten calls: same trace, agent, tool and time.
        foreach (var rule in new[] { "one", "two" })
            await fx.Db!.InTenantAsync(t, async conn =>
            {
                await using var cmd = new NpgsqlCommand(
                    "INSERT INTO decisions (time, tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, latency_us, trace_id) " +
                    "SELECT @from + (g * interval '1 second'), @t, @e, 'a', 'x', 'request', @r, 1, 'enforce', CASE WHEN g < 4 THEN 'deny' ELSE 'allow' END, 10, 'call-' || g FROM generate_series(0, 9) g", conn);
                cmd.Parameters.AddWithValue("from", from);
                cmd.Parameters.AddWithValue("t", t);
                cmd.Parameters.AddWithValue("e", env);
                cmd.Parameters.AddWithValue("r", rule);
                return await cmd.ExecuteNonQueryAsync();
            });
        var bucket = Assert.Single(await Store().BucketsAsync(t, "prod", now), b => b.Total > 0);
        Assert.Equal((10L, 4L), ((long)bucket.Total, (long)bucket.Bad));
    }

    /// <summary>Three hours of traffic: 36 buckets of 100 calls on each rule. The 'bad' rule starts blocking 40% at bucket 'badFrom'.</summary>
    private async Task History(Guid t, Guid env, DateTimeOffset now, string good1, string good2, string bad, int badFrom)
    {
        var start = InsightsStore.Floor(now).AddMinutes(-5 * 36);
        for (var i = 0; i < 36; i++)
        {
            var at = start.AddMinutes(5 * i);
            await Seed(t, env, good1, "support-1", at, 100, 4);
            await Seed(t, env, good2, "billing-1", at, 100, 4);
            await Seed(t, env, bad, "support-2", at, 100, i >= badFrom ? 40 : 4);
        }
    }

    [NeedsDbFact]
    public async Task ARuleThatStartedBlockingIsRankedAboveALaterHarmlessChange()
    {
        var t = await fx.NewTenantAsync();
        var now = DateTimeOffset.UtcNow;
        var floor = InsightsStore.Floor(now);
        var (culprit, env) = await RolloutAsync(t, now, minutesAgo: 60);
        var (decoy, _) = await RolloutAsync(t, now, minutesAgo: 50); // newer than the culprit, does nothing
        var (other, _) = await RolloutAsync(t, now, minutesAgo: 90);
        await History(t, env, now, decoy, other, culprit, badFrom: 36 - 8); // blocking jumps 40 minutes before the newest full bucket
        var insights = Store();

        var id = await insights.RunAsync(t, "prod", now);
        Assert.NotNull(id);
        var inc = JsonSerializer.SerializeToElement(await insights.GetAsync(t, id!.Value));
        Assert.Equal("open", inc.GetProperty("status").GetString());
        Assert.Equal("rule", inc.GetProperty("rankedBy").GetString());
        var suspects = inc.GetProperty("suspects").EnumerateArray().ToList();
        Assert.Equal(culprit, suspects[0].GetProperty("policyKey").GetString()); // the most recent change would have blamed the decoy
        Assert.True(suspects[0].GetProperty("score").GetDouble() > suspects[1].GetProperty("score").GetDouble());
        Assert.Contains("Elsewhere it did not move", suspects[0].GetProperty("reason").GetString());
        Assert.InRange(inc.GetProperty("series").GetArrayLength(), 30, 36);
        Assert.Contains("most likely cause", inc.GetProperty("summary").GetString());

        // A second pass finds the open incident and does not open another.
        Assert.Null(await insights.RunAsync(t, "prod", now));
        Assert.Single(await insights.ListAsync(t, "prod"));
        Assert.Empty(await insights.ListAsync(t, "dev"));
    }

    [NeedsDbFact]
    public async Task AReportedDeployIsASuspectAndAnIncidentResolvesWhenBlockingCalmsDown()
    {
        var t = await fx.NewTenantAsync();
        var now = DateTimeOffset.UtcNow;
        var (rule, env) = await RolloutAsync(t, now, minutesAgo: 240); // too old to be a candidate
        var start = InsightsStore.Floor(now).AddMinutes(-5 * 36);
        // Agents "support-" start being blocked a lot, under a rule that has not changed.
        for (var i = 0; i < 36; i++)
        {
            var at = start.AddMinutes(5 * i);
            await Seed(t, env, rule, "support-1", at, 100, i >= 28 ? 45 : 4);
            await Seed(t, env, rule, "billing-1", at, 100, 4);
        }
        var insights = Store();
        await insights.AddChangeAsync(t, "prod", "deploy", "support-agent image 2.4", now.AddMinutes(-70), JsonSerializer.SerializeToElement(new { agents = new[] { "support-" } }), "ci");
        await insights.AddChangeAsync(t, "prod", "config", "billing timeouts", now.AddMinutes(-65), JsonSerializer.SerializeToElement(new { agents = new[] { "billing-" } }), "ci");

        var id = await insights.RunAsync(t, "prod", now);
        Assert.NotNull(id);
        var inc = JsonSerializer.SerializeToElement(await insights.GetAsync(t, id!.Value));
        var top = inc.GetProperty("suspects")[0];
        Assert.Equal("support-agent image 2.4", top.GetProperty("label").GetString());
        Assert.Equal(2, inc.GetProperty("suspects").GetArrayLength()); // the old rollout was not a candidate

        // Later, the traffic is normal again. The next pass resolves the incident.
        var later = now.AddMinutes(40);
        var from = InsightsStore.Floor(later).AddMinutes(-5 * 8);
        for (var i = 0; i < 8; i++)
        {
            await Seed(t, env, rule, "support-1", from.AddMinutes(5 * i), 100, 4);
            await Seed(t, env, rule, "billing-1", from.AddMinutes(5 * i), 100, 4);
        }
        Assert.Null(await insights.RunAsync(t, "prod", later));
        var after = JsonSerializer.SerializeToElement(await insights.GetAsync(t, id.Value));
        Assert.Equal("resolved", after.GetProperty("status").GetString());
    }

    [NeedsDbFact]
    public async Task APlainDayRaisesNothingAndTheRankerFallsBackWhenItIsDown()
    {
        var t = await fx.NewTenantAsync();
        var now = DateTimeOffset.UtcNow;
        var (a, env) = await RolloutAsync(t, now, minutesAgo: 30);
        var (b, _) = await RolloutAsync(t, now, minutesAgo: 100);
        await History(t, env, now, a, b, a + "-x", badFrom: 99); // never blocks more
        Assert.Null(await Store().RunAsync(t, "prod", now));

        var t2 = await fx.NewTenantAsync();
        var (culprit, env2) = await RolloutAsync(t2, now, minutesAgo: 60);
        await History(t2, env2, now, culprit + "-g1", culprit + "-g2", culprit, badFrom: 28);
        var id = await Store(new DownRanker()).RunAsync(t2, "prod", now);
        Assert.NotNull(id);
        var inc = JsonSerializer.SerializeToElement(await Store().GetAsync(t2, id!.Value));
        Assert.Equal("rule", inc.GetProperty("rankedBy").GetString()); // said honestly
        Assert.Contains("simple rule", inc.GetProperty("summary").GetString());
    }

    /// <summary>
    /// Against the real trained ranker. Start it with `python -m tollgate_ranker.serve --listen 127.0.0.1:18095` in services/insights-ranker
    /// and set TG_TEST_RANKER=http://127.0.0.1:18095. Without that variable this test returns at once.
    /// </summary>
    [NeedsDbFact]
    public async Task TheTrainedRankerOrdersTheSuspectsOverHttp()
    {
        if (Environment.GetEnvironmentVariable("TG_TEST_RANKER") is not { Length: > 0 } url) return;
        var t = await fx.NewTenantAsync();
        var now = DateTimeOffset.UtcNow;
        var (culprit, env) = await RolloutAsync(t, now, minutesAgo: 60);
        var (decoy, _) = await RolloutAsync(t, now, minutesAgo: 50);
        var (other, _) = await RolloutAsync(t, now, minutesAgo: 90);
        await History(t, env, now, decoy, other, culprit, badFrom: 28);
        using var http = new HttpClient { BaseAddress = new Uri(url) };
        var insights = Store(new HttpRanker(http));
        var id = await insights.RunAsync(t, "prod", now);
        var inc = JsonSerializer.SerializeToElement(await insights.GetAsync(t, id!.Value));
        Assert.Equal("model", inc.GetProperty("rankedBy").GetString());
        Assert.Equal(culprit, inc.GetProperty("suspects")[0].GetProperty("policyKey").GetString());
    }

    [NeedsDbFact]
    public async Task ReportedChangesAreChecked()
    {
        var t = await fx.NewTenantAsync();
        var s = Store();
        var e = JsonSerializer.SerializeToElement(new { });
        await Assert.ThrowsAsync<UserError>(() => s.AddChangeAsync(t, "prod", "policy_version", "x", DateTimeOffset.UtcNow, e, ""));
        await Assert.ThrowsAsync<UserError>(() => s.AddChangeAsync(t, "moon", "deploy", "x", DateTimeOffset.UtcNow, e, ""));
        await Assert.ThrowsAsync<UserError>(() => s.AddChangeAsync(t, "prod", "deploy", " ", DateTimeOffset.UtcNow, e, ""));
        await Assert.ThrowsAsync<UserError>(() => s.AddChangeAsync(t, "prod", "deploy", "x", DateTimeOffset.UtcNow.AddHours(2), e, ""));
        await s.AddChangeAsync(t, "prod", "deploy", "ok", DateTimeOffset.UtcNow.AddMinutes(-5), e, "ci");
        Assert.Single(await s.ChangesAsync(t, "prod", DateTimeOffset.UtcNow.AddHours(-1)));
        // Another tenant sees none of it.
        var other = await fx.NewTenantAsync();
        Assert.Empty(await s.ChangesAsync(other, "prod", DateTimeOffset.UtcNow.AddHours(-1)));
    }

    [NeedsDbFact]
    public async Task AnUnknownIdFromTheRankerCannotBreakTheIncident()
    {
        var t = await fx.NewTenantAsync();
        var now = DateTimeOffset.UtcNow;
        var (culprit, env) = await RolloutAsync(t, now, minutesAgo: 60);
        await History(t, env, now, culprit + "-g1", culprit + "-g2", culprit, badFrom: 28);
        var id = await Store(new GhostRanker()).RunAsync(t, "prod", now);
        Assert.NotNull(id);
        var inc = JsonSerializer.SerializeToElement(await Store().GetAsync(t, id!.Value));
        Assert.Equal(culprit, inc.GetProperty("suspects")[0].GetProperty("policyKey").GetString()); // the missing candidate was put back
    }

    private sealed class GhostRanker : IRanker
    {
        public string Name => "model";
        public Task<IReadOnlyList<RankedSuspect>> RankAsync(IReadOnlyList<RankCandidate> candidates, CancellationToken ct = default) =>
            Task.FromResult<IReadOnlyList<RankedSuspect>>([new RankedSuspect("ghost", 1, "made up")]);
    }

    private sealed class DownRanker : IRanker
    {
        public string Name => "model";
        public Task<IReadOnlyList<RankedSuspect>> RankAsync(IReadOnlyList<RankCandidate> candidates, CancellationToken ct = default) => throw new HttpRequestException("ranker is down");
    }
}
