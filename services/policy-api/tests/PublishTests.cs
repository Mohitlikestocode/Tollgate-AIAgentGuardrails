using System.Text.Json;
using Npgsql;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

public class PublishTests(DbFixture fx) : IClassFixture<DbFixture>
{
    private static string Policy(string key, string project = "shop") =>
        $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: {key}, project: {project} }}\nspec: {{ type: flag }}\n";

    private static string Key() => "rule-" + Guid.NewGuid().ToString("N")[..10];

    private async Task<(int Status, Published P)> PublishRaw(Guid t, string project, string env, string[]? enforce = null, string[]? unenforce = null)
    {
        var (status, body) = await fx.Db!.InTenantAsync(t, conn =>
            fx.Publisher!.PublishAsync(conn, t, project, env, new PublishRequest(enforce, unenforce), "alice", default));
        return (status, JsonSerializer.Deserialize<Published>(body, new JsonSerializerOptions(JsonSerializerDefaults.Web))!);
    }

    private async Task<Published> Publish(Guid t, string project, string env, string[]? enforce = null, string[]? unenforce = null)
    {
        var (status, p) = await PublishRaw(t, project, env, enforce, unenforce);
        Assert.Equal(201, status);
        return p;
    }

    private async Task<List<JsonElement>> Items(Guid t, string env = "prod")
    {
        var b = (await fx.Publisher!.LatestAsync(t, "shop", env))!;
        return JsonDocument.Parse(b.Bundle).RootElement.GetProperty("items").EnumerateArray().ToList();
    }

    private static JsonElement Item(List<JsonElement> items, string key) => items.Single(i => i.GetProperty("key").GetString() == key);

    [NeedsDbFact]
    public async Task FirstPublishIsVersionOneAndEveryRuleIsOnlyWatched()
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t, Policy(Key()), "alice");
        await fx.Store.CreateVersionAsync(t, Policy(Key()), "alice");

        var p = await Publish(t, "shop", "prod");
        Assert.Equal(1, p.Version);
        Assert.Equal(2, p.Rules);
        Assert.Equal(0, p.Enforced);
        Assert.False(p.Unchanged);

        var bundle = (await fx.Publisher!.LatestAsync(t, "shop", "prod"))!;
        var root = JsonDocument.Parse(bundle.Bundle).RootElement;
        Assert.Equal(t.ToString(), root.GetProperty("tenant").GetString());
        Assert.Equal(bundle.EnvironmentId.ToString(), root.GetProperty("environment").GetString());
        Assert.Equal(t, bundle.TenantId);
        Assert.Equal("fake-key-id", bundle.KeyId);
        Assert.Equal(1, root.GetProperty("version").GetInt64());
        foreach (var item in root.GetProperty("items").EnumerateArray())
        {
            Assert.Equal("shadow", item.GetProperty("mode").GetString());
            Assert.Equal(0, item.GetProperty("percent").GetInt32());
            Assert.False(item.TryGetProperty("baseline", out _)); // nothing is enforced yet
            Assert.Equal("flag", item.GetProperty("candidate").GetProperty("spec").GetProperty("type").GetString()); // the spec, not the whole document
        }
        Assert.Equal(p.Hash, bundle.Hash);
    }

    [NeedsDbFact]
    public async Task EnforcingSticksAndUnenforcingStops()
    {
        var t = await fx.NewTenantAsync();
        var a = Key();
        await fx.Store!.CreateVersionAsync(t, Policy(a), "alice");
        await fx.Store.CreateVersionAsync(t, Policy(Key()), "alice");

        await Publish(t, "shop", "prod");
        var enforced = await Publish(t, "shop", "prod", enforce: [a]);
        Assert.Equal(2, enforced.Version);
        Assert.Equal(1, enforced.Enforced);

        var item = Item(await Items(t), a);
        Assert.Equal("enforce", item.GetProperty("mode").GetString());
        Assert.Equal(1, item.GetProperty("baseline").GetProperty("version").GetInt32());
        Assert.False(item.TryGetProperty("candidate", out _));

        var same = await PublishRaw(t, "shop", "prod"); // no body: nothing changes
        Assert.Equal(200, same.Status);
        Assert.True(same.P.Unchanged);
        Assert.Equal(2, same.P.Version);
        Assert.Equal(1, same.P.Enforced);

        var stopped = await Publish(t, "shop", "prod", unenforce: [a]);
        Assert.Equal(3, stopped.Version);
        Assert.Equal(0, stopped.Enforced);
    }

    [NeedsDbFact]
    public async Task ANewVersionOfAnEnforcedRuleIsWatchedUntilSomeonePromotesIt()
    {
        var t = await fx.NewTenantAsync();
        var a = Key();
        await fx.Store!.CreateVersionAsync(t, Policy(a), "alice");
        await Publish(t, "shop", "prod", enforce: [a]);

        await fx.Store.CreateVersionAsync(t, Policy(a) + "# stricter\n", "alice"); // version 2
        var next = await Publish(t, "shop", "prod");                                 // no one asked to enforce it
        Assert.Equal(2, next.Version);
        Assert.Equal(1, next.Enforced);

        var item = Item(await Items(t), a);
        Assert.Equal("shadow", item.GetProperty("mode").GetString());
        Assert.Equal(1, item.GetProperty("baseline").GetProperty("version").GetInt32());   // v1 is still enforced
        Assert.Equal(2, item.GetProperty("candidate").GetProperty("version").GetInt32());  // v2 only watches

        await Publish(t, "shop", "prod", enforce: [a]); // now promote it
        var promoted = Item(await Items(t), a);
        Assert.Equal("enforce", promoted.GetProperty("mode").GetString());
        Assert.Equal(2, promoted.GetProperty("baseline").GetProperty("version").GetInt32());
        Assert.False(promoted.TryGetProperty("candidate", out _));
    }

    [NeedsDbFact]
    public async Task NewVersionsOfWatchedRulesReachTheNextBundle()
    {
        var t = await fx.NewTenantAsync();
        var a = Key();
        await fx.Store!.CreateVersionAsync(t, Policy(a), "alice");
        await Publish(t, "shop", "prod");
        await fx.Store.CreateVersionAsync(t, Policy(a) + "# edit\n", "alice");
        await Publish(t, "shop", "prod");
        Assert.Equal(2, Item(await Items(t), a).GetProperty("candidate").GetProperty("version").GetInt32());
    }

    [NeedsDbFact]
    public async Task PublishingWithNothingNewMakesNoBundleAndNoEvent()
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t, Policy(Key()), "alice");
        await Publish(t, "shop", "prod");
        var bundles = await fx.CountAsync(t, "bundles");
        var events = await fx.CountAsync(t, "outbox");
        var audit = await fx.CountAsync(t, "audit_log");

        for (var i = 0; i < 3; i++)
        {
            var (status, p) = await PublishRaw(t, "shop", "prod");
            Assert.Equal(200, status);
            Assert.True(p.Unchanged);
            Assert.Equal(1, p.Version);
        }
        Assert.Equal(bundles, await fx.CountAsync(t, "bundles"));
        Assert.Equal(events, await fx.CountAsync(t, "outbox"));
        Assert.Equal(audit, await fx.CountAsync(t, "audit_log"));
    }

    [NeedsDbFact]
    public async Task EnvironmentsAreIndependent()
    {
        var t = await fx.NewTenantAsync();
        var a = Key();
        await fx.Store!.CreateVersionAsync(t, Policy(a), "alice");
        await Publish(t, "shop", "dev", enforce: [a]);
        var prod = await Publish(t, "shop", "prod");
        Assert.Equal(1, prod.Version);   // prod has its own counter
        Assert.Equal(0, prod.Enforced);  // and its own enforced versions
    }

    [NeedsDbFact]
    public async Task PublishWritesOneBundleOneEventOneAuditRowAndTheEventCarriesWhatTheRelayNeeds()
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t, Policy(Key()), "alice");
        var eventsBefore = await fx.CountAsync(t, "outbox");
        await Publish(t, "shop", "prod");
        Assert.Equal(1, await fx.CountAsync(t, "bundles"));
        Assert.Equal(eventsBefore + 1, await fx.CountAsync(t, "outbox"));

        var (topic, payload) = await fx.Db!.InTenantAsync(t, async c =>
        {
            await using var cmd = new NpgsqlCommand("SELECT topic, payload::text FROM outbox ORDER BY id DESC LIMIT 1", c);
            await using var r = await cmd.ExecuteReaderAsync();
            await r.ReadAsync();
            return (r.GetString(0), r.GetString(1));
        });
        Assert.Equal("bundle.published", topic);
        var p = JsonDocument.Parse(payload).RootElement;
        foreach (var field in new[] { "environmentId", "project", "environment", "version", "hash", "keyId", "createdAt" })
            Assert.True(p.TryGetProperty(field, out _), $"event is missing {field}");
    }

    [NeedsDbFact]
    public async Task BadRequestsAreRefusedAndChangeNothing()
    {
        var t = await fx.NewTenantAsync();
        var a = Key();
        await fx.Store!.CreateVersionAsync(t, Policy(a), "alice");

        async Task<UserError> Fail(string project, string env, string[]? enforce = null, string[]? unenforce = null) =>
            await Assert.ThrowsAsync<UserError>(() => fx.Db!.InTenantAsync(t, conn =>
                fx.Publisher!.PublishAsync(conn, t, project, env, new PublishRequest(enforce, unenforce), "alice", default)));

        Assert.Equal(404, (await Fail("nope", "prod")).Status);
        Assert.Equal(404, (await Fail("shop", "qa")).Status);
        Assert.Equal(400, (await Fail("shop", "prod", enforce: ["no-such-rule"])).Status);
        Assert.Equal(400, (await Fail("shop", "prod", unenforce: ["no-such-rule"])).Status);
        Assert.Equal(400, (await Fail("shop", "prod", enforce: [a], unenforce: [a])).Status);
        Assert.Equal(400, (await Fail("shop", "prod", enforce: [""])).Status);
        Assert.Equal(0, await fx.CountAsync(t, "bundles"));
        Assert.Null(await fx.Publisher!.LatestAsync(t, "shop", "prod"));
    }

    [NeedsDbFact]
    public async Task AFailedSigningLeavesNoBundleAndNoWastedVersion()
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t, Policy(Key()), "alice");
        fx.Compiler.FailBuild = true;
        try
        {
            await Assert.ThrowsAsync<UserError>(() => fx.Db!.InTenantAsync(t, conn =>
                fx.Publisher!.PublishAsync(conn, t, "shop", "prod", new PublishRequest(null, null), "alice", default)));
        }
        finally { fx.Compiler.FailBuild = false; }
        Assert.Equal(0, await fx.CountAsync(t, "bundles"));
        Assert.Equal(1, (await Publish(t, "shop", "prod")).Version); // the failed attempt did not use up version 1
    }

    [NeedsDbFact]
    public async Task ParallelPublishesTakeTurnsAndGetDistinctVersions()
    {
        var t = await fx.NewTenantAsync();
        var keys = Enumerable.Range(0, 5).Select(_ => Key()).ToArray();
        foreach (var k in keys) await fx.Store!.CreateVersionAsync(t, Policy(k), "alice");
        // Each call changes something different, so each one must get a bundle of its own.
        var results = await Task.WhenAll(keys.Select(k => Publish(t, "shop", "prod", enforce: [k])));
        Assert.Equal(Enumerable.Range(1, 5).Select(i => (long)i), results.Select(r => r.Version).Order());
    }

    [NeedsDbFact]
    public async Task APublishStuckBehindAnotherOneGivesUpWithAConflict()
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t, Policy(Key()), "alice");
        await Publish(t, "shop", "prod");

        // Someone else holds the environment lock, as a slow signer would.
        await using var holder = await fx.Source!.OpenConnectionAsync();
        await using var tx = await holder.BeginTransactionAsync();
        await using (var set = new NpgsqlCommand("SELECT set_config('app.tenant_id', @t, true)", holder, tx))
        {
            set.Parameters.AddWithValue("t", t.ToString());
            await set.ExecuteNonQueryAsync();
        }
        await using (var lck = new NpgsqlCommand("SELECT e.id FROM environments e JOIN projects p ON p.id = e.project_id WHERE p.name = 'shop' AND e.name = 'prod' FOR UPDATE OF e", holder, tx))
            await lck.ExecuteScalarAsync();

        var err = await Assert.ThrowsAsync<UserError>(() => PublishRaw(t, "shop", "prod"));
        Assert.Equal("PUBLISH_IN_PROGRESS", err.Code);
        Assert.Equal(409, err.Status);
        await tx.RollbackAsync();
    }

    [NeedsDbFact]
    public async Task OneTenantCannotReadAnothersBundle()
    {
        var a = await fx.NewTenantAsync();
        var b = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(a, Policy(Key()), "alice");
        await Publish(a, "shop", "prod");
        Assert.NotNull(await fx.Publisher!.LatestAsync(a, "shop", "prod"));
        Assert.Null(await fx.Publisher.LatestAsync(b, "shop", "prod"));
    }

    [Fact]
    public void ComparingBundlesIgnoresPropertyOrder()
    {
        var a = System.Text.Json.Nodes.JsonNode.Parse("{\"b\":1,\"a\":{\"y\":[1,2],\"x\":0.02}}");
        var b = System.Text.Json.Nodes.JsonNode.Parse("{\"a\":{\"x\":0.02,\"y\":[1,2]},\"b\":1}");
        var c = System.Text.Json.Nodes.JsonNode.Parse("{\"a\":{\"x\":0.02,\"y\":[2,1]},\"b\":1}");
        Assert.Equal(Publisher.Canon(a), Publisher.Canon(b));
        Assert.NotEqual(Publisher.Canon(a), Publisher.Canon(c)); // array order does matter
    }
}

/// <summary>The relay logs in as its own role, which belongs to tg_relay. The app role does not.</summary>
public class RelayRoleTests(DbFixture fx) : IClassFixture<DbFixture>
{
    private static string Policy(string key) =>
        $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: {key}, project: relay }}\nspec: {{ type: flag }}\n";

    private static async Task<long> Count(NpgsqlConnection c, string sql)
    {
        await using var cmd = new NpgsqlCommand(sql, c);
        return (long)(await cmd.ExecuteScalarAsync())!;
    }

    private async Task NewKey(Guid tenant) =>
        await fx.Db!.InTenantAsync(tenant, async c =>
        {
            await using var cmd = new NpgsqlCommand(
                "INSERT INTO sdk_keys (id, tenant_id, environment_id, name, prefix, key_hash) " +
                "SELECT gen_random_uuid(), tenant_id, id, 'k', 'tg_live_ab12', sha256(gen_random_uuid()::text::bytea) FROM environments LIMIT 1", c);
            return await cmd.ExecuteNonQueryAsync();
        });

    [NeedsDbFact]
    public async Task RelaySeesEveryTenantsEventsAndKeysButNotTheirRules()
    {
        var a = await fx.NewTenantAsync();
        var b = await fx.NewTenantAsync();
        foreach (var t in new[] { a, b })
        {
            await fx.Store!.CreateVersionAsync(t, Policy("rule-" + Guid.NewGuid().ToString("N")[..8]), "alice");
            await NewKey(t);
        }

        var seen = await fx.RelayDb!.InTenantAsync(Guid.NewGuid(), async c =>
            (await Count(c, $"SELECT count(DISTINCT tenant_id) FROM outbox WHERE tenant_id IN ('{a}','{b}')"),
             await Count(c, $"SELECT count(DISTINCT tenant_id) FROM sdk_keys WHERE tenant_id IN ('{a}','{b}')")));
        Assert.Equal((2L, 2L), seen);
        var envs = await fx.RelayDb.InTenantAsync(Guid.NewGuid(), c => Count(c, $"SELECT count(DISTINCT tenant_id) FROM environments WHERE tenant_id IN ('{a}','{b}')"));
        Assert.Equal(2, envs); // the relay can list every environment, to load their bundles at start

        foreach (var table in new[] { "guardrails", "guardrail_versions", "audit_log", "idempotency_keys", "environment_guardrails", "tenants" })
        {
            var ex = await Assert.ThrowsAsync<PostgresException>(() => fx.RelayDb.InTenantAsync(Guid.NewGuid(), c => Count(c, $"SELECT count(*) FROM {table}")));
            Assert.Equal("42501", ex.SqlState); // permission denied: no grant at all
        }
    }

    [NeedsDbFact]
    public async Task RelayCanMarkAnEventPublishedOnceAndNothingElse()
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t, Policy("rule-" + Guid.NewGuid().ToString("N")[..8]), "alice");

        async Task<int> Run(string sql) => await fx.RelayDb!.InTenantAsync(Guid.NewGuid(), async c =>
        {
            await using var cmd = new NpgsqlCommand(sql, c);
            return await cmd.ExecuteNonQueryAsync();
        });

        // Un-marking an event, or changing anything but published_at, is refused.
        var payload = await Assert.ThrowsAsync<PostgresException>(() => Run($"UPDATE outbox SET payload = '{{}}' WHERE tenant_id = '{t}'"));
        Assert.Equal("42501", payload.SqlState);
        var unmark = await Assert.ThrowsAsync<PostgresException>(() => Run($"UPDATE outbox SET published_at = NULL WHERE tenant_id = '{t}'"));
        Assert.Equal("42501", unmark.SqlState);
        var del = await Assert.ThrowsAsync<PostgresException>(() => Run("DELETE FROM outbox"));
        Assert.Equal("42501", del.SqlState);

        Assert.True(await Run($"UPDATE outbox SET published_at = now() WHERE tenant_id = '{t}'") >= 1);
        // Already published rows are out of reach, so an event cannot be replayed or pushed into the future.
        Assert.Equal(0, await Run($"UPDATE outbox SET published_at = now() + interval '1 day' WHERE tenant_id = '{t}'"));
    }

    [NeedsDbFact]
    public async Task RelayStillNeedsATenantToReadBundles()
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t, Policy("rule-" + Guid.NewGuid().ToString("N")[..8]), "alice");
        await fx.Db!.InTenantAsync(t, conn => fx.Publisher!.PublishAsync(conn, t, "relay", "prod", new PublishRequest(null, null), "alice", default));

        Assert.Equal(0, await fx.RelayDb!.InTenantAsync(Guid.NewGuid(), c => Count(c, "SELECT count(*) FROM bundles")));
        Assert.Equal(1, await fx.RelayDb.InTenantAsync(t, c => Count(c, "SELECT count(*) FROM bundles")));
    }

    [NeedsDbFact]
    public async Task TheAppRoleCannotBecomeTheRelay()
    {
        var ex = await Assert.ThrowsAsync<PostgresException>(() => fx.Db!.InTenantAsync(Guid.NewGuid(), async c =>
        {
            await using var cmd = new NpgsqlCommand("SET LOCAL ROLE tg_relay", c);
            return await cmd.ExecuteNonQueryAsync();
        }));
        Assert.Equal("42501", ex.SqlState);
    }

    [NeedsDbFact]
    public async Task StartupRefusesARoleThatIsARelay()
    {
        await RoleCheck.RefuseRelayMembershipAsync(fx.Source!, allow: false); // the app role passes
        await Assert.ThrowsAsync<InvalidOperationException>(() => RoleCheck.RefuseRelayMembershipAsync(fx.RelaySource!, allow: false));
        await RoleCheck.RefuseRelayMembershipAsync(fx.RelaySource!, allow: true); // tests may opt out on purpose
    }
}
