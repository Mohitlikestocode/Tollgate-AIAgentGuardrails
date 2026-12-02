using System.Net;
using System.Net.Http.Json;
using System.Text;
using System.Text.Json;
using Microsoft.Extensions.DependencyInjection;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

[Collection("process-env")]
public class ConsoleHttpTests : IClassFixture<ApiFactory>
{
    private readonly ApiFactory _f;
    public ConsoleHttpTests(ApiFactory f) => _f = f;

    private static StringContent Json(object o) => new(JsonSerializer.Serialize(o), Encoding.UTF8, "application/json");

    private static string Rule(string key, string project, string note = "") =>
        $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: {key}, project: {project} }}\n" +
        "spec:\n  type: content_rule\n  action: redact\n  failureMode: closed\n  rollout:\n    steps: [shadow, 1, 5, 100]\n    minSamplesPerStep: 5\n    minDurationPerStep: 0s\n" +
        $"    gates:\n      - {{ metric: block_rate_delta, max: 0.02 }}\n      - {{ metric: p99_latency_ms_delta, max: 2 }}\n{(note == "" ? "" : "# " + note + "\n")}";

    /// <summary>A new project with one rule, version 1 enforced in prod and version 2 saved.</summary>
    private async Task<(HttpClient C, string Project, string Key)> Setup()
    {
        var c = _f.Authed();
        var project = "con" + Guid.NewGuid().ToString("N")[..8];
        var key = "r-" + project;
        Assert.Equal(HttpStatusCode.Created, (await c.PostAsync("/v1/policies", Json(new { spec = Rule(key, project) }))).StatusCode);
        Assert.Equal(HttpStatusCode.Created, (await c.PostAsync($"/v1/projects/{project}/environments/prod/publish", Json(new { enforce = new[] { key } }))).StatusCode);
        Assert.Equal(HttpStatusCode.Created, (await c.PostAsync("/v1/policies", Json(new { spec = Rule(key, project, "v2") }))).StatusCode);
        return (c, project, key);
    }

    private static async Task<JsonElement> Body(HttpResponseMessage r) => await r.Content.ReadFromJsonAsync<JsonElement>();

    private static async Task<JsonElement> Start(HttpClient c, string key, object? steps = null)
    {
        var res = await c.PostAsync("/v1/rollouts", Json(new { policyKey = key, version = 2, env = "prod", steps = steps ?? new object[] { "shadow", 1, 5, 100 } }));
        Assert.Equal(HttpStatusCode.Created, res.StatusCode);
        return await Body(res);
    }

    [NeedsDbFact]
    public async Task PolicyListsCarryTheConsoleFieldsAndTheCommandLineFields()
    {
        var (c, project, key) = await Setup();
        var list = await Body(await c.GetAsync("/v1/policies?env=prod"));
        var p = list.GetProperty("items").EnumerateArray().Single(i => i.GetProperty("key").GetString() == key);
        // What the console reads:
        Assert.Equal("content_rule", p.GetProperty("type").GetString());
        Assert.Equal("closed", p.GetProperty("failureMode").GetString());
        Assert.Equal(1, p.GetProperty("activeVersion").GetInt32());
        Assert.Equal(2, p.GetProperty("versions").GetArrayLength());
        var newest = p.GetProperty("versions")[0];
        Assert.Equal(2, newest.GetProperty("version").GetInt32());
        Assert.Contains("# v2", newest.GetProperty("spec").GetString());
        Assert.False(string.IsNullOrEmpty(newest.GetProperty("hash").GetString()));
        Assert.True(p.TryGetProperty("firesLast7d", out _) && p.TryGetProperty("title", out _) && p.TryGetProperty("description", out _));
        // What tg reads:
        Assert.Equal(project, p.GetProperty("project").GetString());
        Assert.Equal(2, p.GetProperty("latestVersion").GetInt32());

        // Without ?env the list still works, as for tg.
        Assert.Contains((await Body(await c.GetAsync("/v1/policies"))).GetProperty("items").EnumerateArray(), i => i.GetProperty("key").GetString() == key);
        var one = await Body(await c.GetAsync($"/v1/policies/{key}"));
        Assert.Equal(key, one.GetProperty("key").GetString());
        Assert.Equal(HttpStatusCode.NotFound, (await c.GetAsync("/v1/policies/no-such-rule")).StatusCode);
    }

    [NeedsDbFact]
    public async Task ValidateAndPreview()
    {
        var c = _f.Authed();
        var ok = await Body(await c.PostAsync("/v1/policies/some-rule:validate", Json(new { spec = Rule("some-rule", "p") })));
        Assert.True(ok.GetProperty("ok").GetBoolean());
        var bad = await Body(await c.PostAsync("/v1/policies/some-rule:validate", Json(new { spec = "INVALID" })));
        Assert.False(bad.GetProperty("ok").GetBoolean());
        Assert.Equal(3, bad.GetProperty("issues")[0].GetProperty("line").GetInt32());
        var preview = await Body(await c.PostAsync("/v1/policies/some-rule:preview", Json(new { spec = Rule("some-rule", "p") })));
        Assert.Equal(0, preview.GetProperty("evaluated").GetInt32()); // honest: nothing to replay yet
        Assert.Equal(HttpStatusCode.NotFound, (await c.PostAsync("/v1/policies/some-rule:frobnicate", Json(new { spec = "x" }))).StatusCode);
        Assert.Equal(HttpStatusCode.NotFound, (await c.PostAsync("/v1/policies/some-rule", Json(new { spec = "x" }))).StatusCode);
    }

    [NeedsDbFact]
    public async Task StartingARolloutReturnsTheShapeTheConsoleReads()
    {
        var (c, _, key) = await Setup();
        var r = await Start(c, key);
        Assert.Equal("shadow", r.GetProperty("status").GetString());
        Assert.Equal("prod", r.GetProperty("env").GetString());
        Assert.Equal(key, r.GetProperty("policyKey").GetString());
        Assert.Equal((1, 2), (r.GetProperty("fromVersion").GetInt32(), r.GetProperty("toVersion").GetInt32()));
        Assert.Equal(0, r.GetProperty("stepIndex").GetInt32());
        Assert.Equal(1, r.GetProperty("generation").GetInt32());
        Assert.Equal("shadow", r.GetProperty("steps")[0].GetString());
        Assert.Equal(1, r.GetProperty("steps")[1].GetInt32()); // numbers stay numbers
        Assert.Equal(10000, r.GetProperty("agentsTotal").GetInt32());
        Assert.Equal(0, r.GetProperty("agentsOnNew").GetInt32());

        var gates = r.GetProperty("gates").EnumerateArray().ToList();
        Assert.Equal(["block_rate_delta", "p99_latency_ms_delta"], gates.Select(g => g.GetProperty("metric").GetString()));
        Assert.All(gates, g =>
        {
            Assert.Equal("waiting", g.GetProperty("status").GetString()); // no data: never a pass
            Assert.Equal(JsonValueKind.Null, g.GetProperty("value").ValueKind);
        });
        Assert.Equal(("pt", 2.0), (gates[0].GetProperty("unit").GetString(), gates[0].GetProperty("limit").GetDouble())); // 0.02 shown as 2 points
        Assert.Equal("ms", gates[1].GetProperty("unit").GetString());

        var list = await Body(await c.GetAsync("/v1/rollouts?env=prod"));
        Assert.Contains(list.GetProperty("items").EnumerateArray(), i => i.GetProperty("id").GetString() == r.GetProperty("id").GetString());
        var one = await Body(await c.GetAsync("/v1/rollouts/" + r.GetProperty("id").GetString()));
        Assert.Equal(r.GetProperty("id").GetString(), one.GetProperty("id").GetString());
        var events = await Body(await c.GetAsync($"/v1/rollouts/{r.GetProperty("id").GetString()}/events"));
        Assert.Equal("started", events.GetProperty("items")[0].GetProperty("kind").GetString());
        var dis = await Body(await c.GetAsync($"/v1/rollouts/{r.GetProperty("id").GetString()}/disagreements"));
        Assert.Equal(0, dis.GetProperty("items").GetArrayLength());
    }

    [NeedsDbFact]
    public async Task GatesShowRealNumbersInTheConsolesUnits()
    {
        var (c, _, key) = await Setup();
        var r = await Start(c, key);
        var id = Guid.Parse(r.GetProperty("id").GetString()!);
        var engine = _f.Services.GetRequiredService<RolloutEngine>();
        var rollout = (await engine.GetAsync(Db.DefaultTenant, id))!;
        await engine.RecordGateResultsAsync(Db.DefaultTenant, rollout, [
            new("block_rate_delta", "fail", 0.043, 0.02, "max", 120, 900, DateTimeOffset.UtcNow),
            new("p99_latency_ms_delta", "pass", 0.7, 2, "max", 300, 300, DateTimeOffset.UtcNow),
        ], "{}");
        var gates = (await Body(await c.GetAsync("/v1/rollouts/" + id))).GetProperty("gates").EnumerateArray().ToList();
        Assert.Equal(("fail", 4.3), (gates[0].GetProperty("status").GetString(), gates[0].GetProperty("value").GetDouble()));
        Assert.Equal(("pass", 0.7), (gates[1].GetProperty("status").GetString(), gates[1].GetProperty("value").GetDouble()));
    }

    [NeedsDbFact]
    public async Task ActionsUseTheColonRoutesAndMoveTheRollout()
    {
        var (c, _, key) = await Setup();
        var id = (await Start(c, key)).GetProperty("id").GetString();

        var next = await Body(await c.PostAsync($"/v1/rollouts/{id}:promote", null));
        Assert.Equal(("canary", 1, 1), (next.GetProperty("status").GetString(), next.GetProperty("stepIndex").GetInt32(), next.GetProperty("steps")[1].GetInt32()));
        Assert.Equal(100, next.GetProperty("agentsOnNew").GetInt32()); // 1 percent of 10,000 buckets

        var paused = await Body(await c.PostAsync($"/v1/rollouts/{id}:pause", null));
        Assert.Equal("paused", paused.GetProperty("status").GetString());
        Assert.Equal(0, paused.GetProperty("agentsOnNew").GetInt32());
        Assert.Equal("canary", (await Body(await c.PostAsync($"/v1/rollouts/{id}:resume", null))).GetProperty("status").GetString());

        var back = await Body(await c.PostAsync($"/v1/rollouts/{id}:rollback", null));
        Assert.Equal("rolled_back", back.GetProperty("status").GetString());
        Assert.Equal(HttpStatusCode.Conflict, (await c.PostAsync($"/v1/rollouts/{id}:promote", null)).StatusCode);

        var kinds = (await Body(await c.GetAsync($"/v1/rollouts/{id}/events"))).GetProperty("items").EnumerateArray().Select(e => e.GetProperty("kind").GetString()).ToList();
        Assert.Contains("step_advanced", kinds); // a promotion appears as the console's "moved on"
        Assert.DoesNotContain("promoted", kinds);

        Assert.Equal(HttpStatusCode.NotFound, (await c.PostAsync($"/v1/rollouts/{id}:explode", null)).StatusCode);
        Assert.Equal(HttpStatusCode.NotFound, (await c.PostAsync($"/v1/rollouts/{Guid.NewGuid()}:pause", null)).StatusCode);
        Assert.Equal(HttpStatusCode.NotFound, (await c.PostAsync("/v1/rollouts/not-a-guid:pause", null)).StatusCode);
        Assert.Equal(HttpStatusCode.NotFound, (await c.PostAsync($"/v1/rollouts/{id}", null)).StatusCode);
        Assert.Equal(HttpStatusCode.NotFound, (await c.GetAsync("/v1/rollouts/not-a-guid")).StatusCode);
    }

    [NeedsDbFact]
    public async Task StartingIsIdempotentAndRefusesBadInput()
    {
        var (c, _, key) = await Setup();
        var req = new HttpRequestMessage(HttpMethod.Post, "/v1/rollouts") { Content = Json(new { policyKey = key, version = 2, env = "prod", steps = new object[] { 5, 100 } }) };
        req.Headers.Add("Idempotency-Key", "start-" + key);
        var first = await c.SendAsync(req);
        var req2 = new HttpRequestMessage(HttpMethod.Post, "/v1/rollouts") { Content = Json(new { policyKey = key, version = 2, env = "prod", steps = new object[] { 5, 100 } }) };
        req2.Headers.Add("Idempotency-Key", "start-" + key);
        var second = await c.SendAsync(req2);
        Assert.Equal(HttpStatusCode.Created, first.StatusCode);
        Assert.Equal(await first.Content.ReadAsStringAsync(), await second.Content.ReadAsStringAsync());

        // A second rollout for the same rule, without a key, is refused.
        Assert.Equal(HttpStatusCode.Conflict, (await c.PostAsync("/v1/rollouts", Json(new { policyKey = key, version = 2, env = "prod", steps = new object[] { 100 } }))).StatusCode);
        foreach (var body in new object[]
        {
            new { version = 2, env = "prod" }, new { policyKey = key, env = "prod" }, new { policyKey = key, version = 2 },
            new { policyKey = "no-such", version = 1, env = "prod" }, new { policyKey = key, version = 9, env = "prod" },
        })
            Assert.True((int)(await c.PostAsync("/v1/rollouts", Json(body))).StatusCode is 400 or 404 or 409);
        Assert.Equal(HttpStatusCode.BadRequest, (await c.PostAsync("/v1/rollouts", new StringContent("{nope", Encoding.UTF8, "application/json"))).StatusCode);
        Assert.Equal(HttpStatusCode.BadRequest, (await c.GetAsync("/v1/rollouts")).StatusCode); // ?env is required
        Assert.Equal(HttpStatusCode.BadRequest, (await c.GetAsync("/v1/rollouts?env=qa")).StatusCode);
    }

    [NeedsDbFact]
    public async Task TheWatchStreamSendsASnapshotThenChangesAndAcceptsTheTokenInTheUrl()
    {
        var (c, _, key) = await Setup();
        var id = (await Start(c, key)).GetProperty("id").GetString();

        // No token at all: refused. The token in the URL works for this route and only this route.
        Assert.Equal(HttpStatusCode.Unauthorized, (await _f.CreateClient().GetAsync($"/v1/rollouts/{id}/watch")).StatusCode);
        Assert.Equal(HttpStatusCode.Unauthorized, (await _f.CreateClient().GetAsync($"/v1/rollouts/{id}?access_token={ApiFactory.Token}")).StatusCode);

        using var plain = _f.CreateClient();
        using var req = new HttpRequestMessage(HttpMethod.Get, $"/v1/rollouts/{id}/watch?access_token={ApiFactory.Token}");
        using var res = await plain.SendAsync(req, HttpCompletionOption.ResponseHeadersRead);
        Assert.Equal(HttpStatusCode.OK, res.StatusCode);
        Assert.StartsWith("text/event-stream", res.Content.Headers.ContentType!.ToString());
        using var reader = new StreamReader(await res.Content.ReadAsStreamAsync());

        async Task<(string Name, JsonElement Data)> Next()
        {
            string? name = null, data = null;
            using var cts = new CancellationTokenSource(TimeSpan.FromSeconds(8));
            while (true)
            {
                var line = await reader.ReadLineAsync(cts.Token) ?? throw new InvalidOperationException("stream ended");
                if (line.StartsWith("event: ")) name = line[7..];
                else if (line.StartsWith("data: ")) data = line[6..];
                else if (line == "" && name is not null) return (name, JsonDocument.Parse(data!).RootElement.Clone());
            }
        }

        var snap = await Next();
        Assert.Equal("snapshot", snap.Name);
        Assert.Equal("shadow", snap.Data.GetProperty("rollout").GetProperty("status").GetString());

        await c.PostAsync($"/v1/rollouts/{id}:promote", null);
        var seen = new List<string>();
        for (var i = 0; i < 6 && !seen.Contains("delta"); i++)
        {
            var e = await Next();
            seen.Add(e.Name);
            if (e.Name == "delta") Assert.Equal("canary", e.Data.GetProperty("rollout").GetProperty("status").GetString());
        }
        Assert.Contains("delta", seen);
        Assert.Equal(HttpStatusCode.NotFound, (await c.GetAsync($"/v1/rollouts/{Guid.NewGuid()}/watch")).StatusCode);
    }

    [NeedsDbFact]
    public async Task OverviewAgentsKeysAuditMembersAndIncidents()
    {
        var (c, project, key) = await Setup();
        var o = await Body(await c.GetAsync("/v1/overview?env=prod"));
        Assert.Equal(24, o.GetProperty("decisionsSeries").GetArrayLength());
        Assert.Equal(24, o.GetProperty("blockedSeries").GetArrayLength());
        Assert.Equal("admin", o.GetProperty("user").GetProperty("role").GetString());
        Assert.True(o.GetProperty("agentsTotal").GetInt32() >= o.GetProperty("agentsConnected").GetInt32());
        Assert.Equal(HttpStatusCode.BadRequest, (await c.GetAsync("/v1/overview")).StatusCode);

        var agents = await Body(await c.GetAsync("/v1/agents?env=prod"));
        Assert.Equal(JsonValueKind.Array, agents.GetProperty("items").ValueKind);

        var made = await c.PostAsync("/v1/keys", Json(new { env = "prod", name = "console-made", project }));
        Assert.Equal(HttpStatusCode.Created, made.StatusCode);
        var m = await Body(made);
        var secret = m.GetProperty("secret").GetString()!;
        Assert.StartsWith("tg_live_", secret);
        var keys = await Body(await c.GetAsync("/v1/keys?env=prod"));
        var listed = keys.GetProperty("items").EnumerateArray().Single(k => k.GetProperty("id").GetString() == m.GetProperty("key").GetProperty("id").GetString());
        Assert.Equal("prod", listed.GetProperty("env").GetString());
        Assert.DoesNotContain(secret, keys.ToString()); // shown once, never again

        var audit = await Body(await c.GetAsync("/v1/audit"));
        Assert.Contains(audit.GetProperty("items").EnumerateArray(), a => a.GetProperty("action").GetString() == "sdk_key.create");
        Assert.Equal("admin", (await Body(await c.GetAsync("/v1/members"))).GetProperty("items")[0].GetProperty("role").GetString());
        Assert.Equal(0, (await Body(await c.GetAsync("/v1/incidents?env=prod"))).GetProperty("items").GetArrayLength());
        Assert.Equal(HttpStatusCode.NotFound, (await c.GetAsync("/v1/incidents/x")).StatusCode);

        foreach (var path in new[] { "/v1/overview?env=prod", "/v1/rollouts?env=prod", "/v1/agents?env=prod", "/v1/keys?env=prod", "/v1/audit", "/v1/members", "/v1/incidents?env=prod" })
            Assert.Equal(HttpStatusCode.Unauthorized, (await _f.CreateClient().GetAsync(path)).StatusCode);
        _ = key;
    }
    [NeedsDbFact]
    public async Task ReportedChangesAreStoredCheckedAndListed()
    {
        var c = _f.Authed();
        var label = "deploy-" + Guid.NewGuid().ToString("N")[..8];
        var ok = await c.PostAsync("/v1/changes", Json(new { env = "staging", kind = "deploy", label, changedAt = DateTimeOffset.UtcNow.AddMinutes(-10), scope = new { agents = new[] { "support-" } } }));
        Assert.Equal(HttpStatusCode.Created, ok.StatusCode);
        var list = await Body(await c.GetAsync("/v1/changes?env=staging"));
        Assert.Contains(list.GetProperty("items").EnumerateArray(), i => i.GetProperty("label").GetString() == label);
        Assert.Equal(HttpStatusCode.BadRequest, (await c.PostAsync("/v1/changes", Json(new { env = "staging", kind = "policy_version", label = "x" }))).StatusCode);
        Assert.Equal(HttpStatusCode.BadRequest, (await c.PostAsync("/v1/changes", Json(new { env = "staging", kind = "deploy" }))).StatusCode);
        Assert.Equal(HttpStatusCode.BadRequest, (await c.PostAsync("/v1/changes", Json(new { env = 5, kind = "deploy", label = "x" }))).StatusCode);
        Assert.Equal(HttpStatusCode.BadRequest, (await c.PostAsync("/v1/changes", Json(new { env = "staging", kind = "deploy", label = "x", changedAt = "not a date" }))).StatusCode);
        Assert.Equal(HttpStatusCode.NotFound, (await c.GetAsync("/v1/incidents/" + Guid.NewGuid())).StatusCode);
        Assert.Equal(HttpStatusCode.Unauthorized, (await _f.CreateClient().PostAsync("/v1/changes", Json(new { env = "staging", kind = "deploy", label = "x" }))).StatusCode);
    }
}
