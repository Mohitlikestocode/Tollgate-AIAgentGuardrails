using Npgsql;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

public class PolicyStoreTests(DbFixture fx) : IClassFixture<DbFixture>
{
    private static string Policy(string key, string action = "redact", string type = "content_rule", string project = "support") =>
        $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: {key}, project: {project} }}\nspec:\n  type: {type}\n  action: {action}\n";

    private static string NewKey() => "rule-" + Guid.NewGuid().ToString("N")[..10];

    [NeedsDbFact]
    public async Task MigrationsApplyOnceAndRerunDoesNothing() =>
        Assert.Equal(0, await Migrator.RunAsync(fx.Source!));

    [NeedsDbFact]
    public async Task NewVersionsCountUpAndSameTextIsNotDuplicated()
    {
        var t = await fx.NewTenantAsync();
        var key = NewKey();

        var v1 = await fx.Store!.CreateVersionAsync(t, Policy(key), "alice");
        var again = await fx.Store.CreateVersionAsync(t, Policy(key), "bob");
        var v2 = await fx.Store.CreateVersionAsync(t, Policy(key, "deny"), "alice");

        Assert.Equal(1, v1.Version);
        Assert.True(v1.Created);
        Assert.Equal(1, again.Version);
        Assert.False(again.Created);
        Assert.Equal("alice", again.Author); // the original author is kept
        Assert.Equal(2, v2.Version);

        var detail = await fx.Store.GetAsync(t, key);
        Assert.Equal([2, 1], detail!.Versions.Select(v => v.Version).ToArray());
    }

    [NeedsDbFact]
    public async Task ParallelWritersGetDistinctVersionNumbers()
    {
        var t = await fx.NewTenantAsync();
        var key = NewKey();
        var results = await Task.WhenAll(Enumerable.Range(0, 8).Select(i =>
            fx.Store!.CreateVersionAsync(t, Policy(key, "deny") + $"# change {i}\n", "alice")));
        Assert.Equal(Enumerable.Range(1, 8), results.Select(r => r.Version).Order());
    }

    [NeedsDbFact]
    public async Task PublishWritesOneOutboxRowAndOneAuditRow()
    {
        var t = await fx.NewTenantAsync();
        var key = NewKey();
        await fx.Store!.CreateVersionAsync(t, Policy(key), "alice");
        await fx.Store.CreateVersionAsync(t, Policy(key), "alice"); // no change, no new events
        Assert.Equal(1, await fx.CountAsync(t, "outbox"));
        Assert.Equal(1, await fx.CountAsync(t, "audit_log"));
    }

    [NeedsDbFact]
    public async Task InvalidPolicyIsRefusedWithIssuesAndNothingIsStored()
    {
        var t = await fx.NewTenantAsync();
        var err = await Assert.ThrowsAsync<UserError>(() => fx.Store!.CreateVersionAsync(t, Policy(NewKey()) + "# INVALID\n", "alice"));
        Assert.Equal(422, err.Status);
        Assert.NotNull(err.Details);
        Assert.Equal(0, await fx.CountAsync(t, "guardrails"));
        Assert.Equal(0, await fx.CountAsync(t, "projects"));
    }

    [NeedsDbFact]
    public async Task OversizedPolicyIsRefusedBeforeTheCompilerIsAsked()
    {
        var t = await fx.NewTenantAsync();
        var before = fx.Compiler.Calls;
        var err = await Assert.ThrowsAsync<UserError>(() => fx.Store!.CreateVersionAsync(t, new string('a', PolicyStore.MaxSpecBytes + 1), "alice"));
        Assert.Equal(413, err.Status);
        Assert.Equal(before, fx.Compiler.Calls);
    }

    [NeedsDbFact]
    public async Task ARuleCannotChangeType()
    {
        var t = await fx.NewTenantAsync();
        var key = NewKey();
        await fx.Store!.CreateVersionAsync(t, Policy(key), "alice");
        var err = await Assert.ThrowsAsync<UserError>(() => fx.Store.CreateVersionAsync(t, Policy(key, type: "budget"), "alice"));
        Assert.Equal(409, err.Status);
        Assert.Single((await fx.Store.GetAsync(t, key))!.Versions);
    }

    [NeedsDbFact]
    public async Task AKeyBelongsToOneProject()
    {
        var t = await fx.NewTenantAsync();
        var key = NewKey();
        await fx.Store!.CreateVersionAsync(t, Policy(key, project: "support"), "alice");
        var err = await Assert.ThrowsAsync<UserError>(() => fx.Store.CreateVersionAsync(t, Policy(key, project: "finance"), "alice"));
        Assert.Equal("KEY_IN_USE", err.Code);
        Assert.Single((await fx.Store.GetAsync(t, key))!.Versions);
    }

    [NeedsDbFact]
    public async Task AppendOnlyTablesRefuseUpdateDeleteAndTruncate()
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t, Policy(NewKey()), "alice");

        // Row triggers only fire when a row exists, so put one bundle in first.
        await fx.Db!.InTenantAsync(t, async c =>
        {
            await using var cmd = new NpgsqlCommand(
                "INSERT INTO bundles (id, tenant_id, environment_id, version, hash, signature, body) " +
                "SELECT gen_random_uuid(), tenant_id, id, 1, 'h', 's', '\\x00'::bytea FROM environments LIMIT 1", c);
            return await cmd.ExecuteNonQueryAsync();
        });

        foreach (var sql in new[]
        {
            "UPDATE guardrail_versions SET author = 'mallory'", "DELETE FROM guardrail_versions", "TRUNCATE guardrail_versions",
            "DELETE FROM audit_log", "TRUNCATE audit_log", "DELETE FROM bundles", "TRUNCATE bundles",
        })
        {
            var ex = await Assert.ThrowsAsync<PostgresException>(() =>
                fx.Db!.InTenantAsync(t, async c =>
                {
                    await using var cmd = new NpgsqlCommand(sql, c);
                    return await cmd.ExecuteNonQueryAsync();
                }));
            Assert.Contains("append only", ex.MessageText);
        }
    }

    [NeedsDbFact]
    public async Task OneTenantCannotSeeAnothersRules()
    {
        var a = await fx.NewTenantAsync();
        var b = await fx.NewTenantAsync();
        var key = NewKey();
        await fx.Store!.CreateVersionAsync(a, Policy(key), "alice");

        Assert.NotNull(await fx.Store.GetAsync(a, key));
        Assert.Null(await fx.Store.GetAsync(b, key));
        Assert.DoesNotContain(await fx.Store.ListAsync(b), p => p.Key == key);
    }

    [NeedsDbFact]
    public async Task ASessionSeesOnlyItsOwnTenantRow()
    {
        var a = await fx.NewTenantAsync();
        await fx.NewTenantAsync();
        Assert.Equal(1, await fx.CountAsync(a, "tenants"));
    }

    [NeedsDbFact]
    public async Task NoTenantSetMeansNoRows()
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t, Policy(NewKey()), "alice");

        await using var conn = await fx.Source!.OpenConnectionAsync();
        foreach (var table in new[] { "guardrails", "tenants", "outbox", "audit_log" })
        {
            await using var cmd = new NpgsqlCommand($"SELECT count(*) FROM {table}", conn);
            Assert.Equal(0L, await cmd.ExecuteScalarAsync());
        }
    }

    [NeedsDbFact]
    public async Task CannotWriteRowsForAnotherTenant()
    {
        var a = await fx.NewTenantAsync();
        var b = await fx.NewTenantAsync();
        await Assert.ThrowsAsync<PostgresException>(() =>
            fx.Db!.InTenantAsync(a, async c =>
            {
                await using var cmd = new NpgsqlCommand("INSERT INTO outbox (tenant_id, topic, payload) VALUES (@t, 'x', '{}')", c);
                cmd.Parameters.AddWithValue("t", b);
                return await cmd.ExecuteNonQueryAsync();
            }));
    }

    [NeedsDbFact]
    public async Task CannotPointAtAnotherTenantsParentRow()
    {
        var a = await fx.NewTenantAsync();
        var b = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(a, Policy(NewKey()), "alice");
        var aGuardrail = await fx.Db!.InTenantAsync(a, async c =>
        {
            await using var cmd = new NpgsqlCommand("SELECT id FROM guardrails LIMIT 1", c);
            return (Guid)(await cmd.ExecuteScalarAsync())!;
        });

        // Tenant B writes a row of its own that names tenant A's guardrail. The composite key refuses it.
        var ex = await Assert.ThrowsAsync<PostgresException>(() =>
            fx.Db.InTenantAsync(b, async c =>
            {
                await using var cmd = new NpgsqlCommand(
                    "INSERT INTO guardrail_versions (id, tenant_id, guardrail_id, version, spec_yaml, spec_json, content_hash, author) " +
                    "VALUES (gen_random_uuid(), @b, @g, 99, 'x', '{}', 'h', 'mallory')", c);
                cmd.Parameters.AddWithValue("b", b);
                cmd.Parameters.AddWithValue("g", aGuardrail);
                return await cmd.ExecuteNonQueryAsync();
            }));
        Assert.Equal("23503", ex.SqlState);
    }
}

public class IdempotencyTests(DbFixture fx) : IClassFixture<DbFixture>
{
    private static string Policy(string key) =>
        $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: {key}, project: demo }}\nspec: {{ type: flag }}\n";

    private async Task<(int Status, string Body)> Create(Guid t, string key, string idemKey, string hash = "h1")
    {
        var yaml = Policy(key);
        var check = await fx.Store!.CheckAsync(yaml);
        return await Idempotency.RunAsync(fx.Db!, t, idemKey, hash, async conn =>
        {
            var v = await PolicyStore.CreateVersionAsync(conn, t, yaml, check, "alice", default);
            return (v.Created ? 201 : 200, System.Text.Json.JsonSerializer.Serialize(v));
        }, default);
    }

    [NeedsDbFact]
    public async Task RetryReplaysTheFirstResultAndDoesNotRepeatTheWrite()
    {
        var t = await fx.NewTenantAsync();
        var key = "rule-" + Guid.NewGuid().ToString("N")[..8];
        var first = await Create(t, key, "k1");
        var second = await Create(t, key, "k1");
        Assert.Equal(201, first.Status);
        Assert.Equal(first, second);
        Assert.Equal(1, await fx.CountAsync(t, "guardrail_versions"));
        Assert.Equal(1, await fx.CountAsync(t, "outbox"));
    }

    [NeedsDbFact]
    public async Task SameKeyWithADifferentRequestIsRefused()
    {
        var t = await fx.NewTenantAsync();
        await Create(t, "rule-" + Guid.NewGuid().ToString("N")[..8], "k1", "hash-a");
        var err = await Assert.ThrowsAsync<UserError>(() => Create(t, "rule-" + Guid.NewGuid().ToString("N")[..8], "k1", "hash-b"));
        Assert.Equal(422, err.Status);
    }

    [NeedsDbFact]
    public async Task ParallelCallsWithOneKeyDoTheWorkOnce()
    {
        var t = await fx.NewTenantAsync();
        var key = "rule-" + Guid.NewGuid().ToString("N")[..8];
        var results = await Task.WhenAll(Enumerable.Range(0, 6).Select(_ => Create(t, key, "same-key")));
        Assert.Single(results.Distinct());
        Assert.Equal(201, results[0].Status);
        Assert.Equal(1, await fx.CountAsync(t, "guardrail_versions"));
    }

    [NeedsDbFact]
    public async Task AFailedWriteLeavesNoKeyBehind()
    {
        var t = await fx.NewTenantAsync();
        await Assert.ThrowsAsync<InvalidOperationException>(() =>
            Idempotency.RunAsync(fx.Db!, t, "k-fail", "h", _ => throw new InvalidOperationException("boom"), default));
        Assert.Equal(0, await fx.CountAsync(t, "idempotency_keys"));
    }

    [NeedsDbFact]
    public async Task KeyLengthIsLimited()
    {
        var t = await fx.NewTenantAsync();
        await Assert.ThrowsAsync<UserError>(() => Create(t, "rule-abcdef12", new string('k', Idempotency.MaxKeyLength + 1)));
        await Assert.ThrowsAsync<UserError>(() => Create(t, "rule-abcdef12", ""));
    }
}
