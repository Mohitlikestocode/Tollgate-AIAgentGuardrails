using System.Net;
using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;
using Xunit;

namespace Tollgate.Sdk.Tests;

// The same vector files the Go code is checked against. If these pass, both languages agree.
public class ConformanceTests
{
    private static JsonNode Load(string name)
    {
        for (var dir = new DirectoryInfo(AppContext.BaseDirectory); dir != null; dir = dir.Parent)
        {
            var path = Path.Combine(dir.FullName, "conformance", name);
            if (File.Exists(path)) return JsonNode.Parse(File.ReadAllText(path))!;
        }
        throw new FileNotFoundException("conformance/" + name);
    }

    private static string Text(JsonNode? n) => n?.GetValue<string>() ?? "";

    [Fact]
    public void BucketsMatch()
    {
        var cases = Load("bucket.json")["cases"]!.AsArray();
        Assert.NotEmpty(cases);
        foreach (var c in cases)
            Assert.Equal(c!["bucket"]!.GetValue<int>(), Bucket.Of(Text(c["policy_key"]), Text(c["agent_id"])));
    }

    [Fact]
    public void FlagAnswersMatch()
    {
        var file = Load("flags.json");
        var bundle = file["bundle"].Deserialize<Bundle>()!;
        var cases = file["cases"]!.AsArray();
        Assert.NotEmpty(cases);
        foreach (var c in cases)
        {
            var name = Text(c!["name"]);
            var attributes = c["attributes"]?.Deserialize<Dictionary<string, string>>();
            var got = FlagEvaluator.Evaluate(bundle, Text(c["flag"]), Text(c["targetingKey"]), attributes);
            var want = c["expected"]!;
            Assert.True(Text(want["reason"]) == got.Reason, $"{name}: reason {got.Reason}");
            Assert.True(Text(want["errorCode"]) == (got.ErrorCode ?? ""), $"{name}: error {got.ErrorCode}");
            if (got.ErrorCode != null) continue;
            Assert.True(Text(want["variant"]) == got.Variant, $"{name}: variant {got.Variant}");
            Assert.True(want["version"]!.GetValue<int>() == got.Version, $"{name}: version {got.Version}");
            var value = JsonNode.Parse(got.Value!.Value.GetRawText());
            Assert.True(JsonNode.DeepEquals(want["value"], value), $"{name}: value {value}");
        }
    }

    [Fact]
    public void SignedBundlesAreAcceptedAndRefusedAlike()
    {
        var file = Load("signed-bundle.json");
        using var pinned = BundleVerifier.LoadPublicKey(Text(file["pinnedPublicKey"]));
        using var other = BundleVerifier.LoadPublicKey(Text(file["otherPublicKey"]));
        Assert.Equal(Text(file["keyId"]), BundleVerifier.KeyId(pinned));
        var cases = file["cases"]!.AsArray();
        Assert.NotEmpty(cases);
        foreach (var c in cases)
        {
            var name = Text(c!["name"]);
            var signed = c["signed"].Deserialize<SignedBundle>()!;
            var key = Text(c["key"]) == "other" ? other : pinned;
            Action verify = () => BundleVerifier.Verify(signed, key, Text(c["tenant"]), Text(c["environment"]), c["newerThan"]!.GetValue<ulong>());
            var error = Record.Exception(verify);
            if (c["accept"]!.GetValue<bool>()) Assert.True(error == null, $"{name}: {error?.Message}");
            else Assert.True(error is BundleRejectedException, $"{name}: {error?.GetType().Name ?? "accepted"}");
        }
    }

    private sealed class FakeRelay(Func<HttpRequestMessage, HttpResponseMessage> answer) : HttpMessageHandler
    {
        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken cancel) =>
            Task.FromResult(answer(request));
    }

    private static HttpResponseMessage Ok(JsonNode signed)
    {
        var body = signed.DeepClone().AsObject();
        body["version"] = 7;
        var response = new HttpResponseMessage(HttpStatusCode.OK)
        {
            Content = new StringContent(body.ToJsonString(), Encoding.UTF8, "application/json"),
        };
        response.Headers.ETag = new("\"7\"");
        return response;
    }

    private static TollgateClient Client(JsonNode file, Func<HttpRequestMessage, HttpResponseMessage> answer, string tenant = "t1") =>
        new(new TollgateOptions
        {
            RelayUrl = new Uri("http://relay.test"),
            SdkKey = "tg_test",
            PublicKeyPem = Text(file["pinnedPublicKey"]),
            TenantId = tenant,
            EnvironmentId = "prod",
        }, new HttpClient(new FakeRelay(answer)));

    [Fact]
    public async Task ClientInstallsAGoodBundleAndUsesTheEtag()
    {
        var file = Load("signed-bundle.json");
        var good = file["cases"]![0]!["signed"]!;
        var seen = new List<string>();
        using var client = Client(file, request =>
        {
            seen.Add(request.Headers.TryGetValues("If-None-Match", out var v) ? v.First() : "");
            Assert.Equal("Bearer tg_test", request.Headers.Authorization!.ToString());
            return seen.Count == 1 ? Ok(good) : new HttpResponseMessage(HttpStatusCode.NotModified);
        });

        Assert.True(client.GetBoolean("static-flag", true, "agent-001")); // nothing held yet: the fallback
        Assert.True(await client.RefreshAsync());
        Assert.False(await client.RefreshAsync());
        Assert.Equal(["", "\"7\""], seen);
        Assert.Equal(7UL, client.Version);
        Assert.False(client.GetBoolean("static-flag", true, "agent-001"));
    }

    [Fact]
    public async Task ClientRefusesABundleForAnotherTenantAndKeepsNothing()
    {
        var file = Load("signed-bundle.json");
        using var client = Client(file, _ => Ok(file["cases"]![0]!["signed"]!), tenant: "someone-else");
        await Assert.ThrowsAsync<BundleRejectedException>(() => client.RefreshAsync());
        Assert.Equal(0UL, client.Version);
        Assert.Equal(1, client.Rejected);
    }
}
