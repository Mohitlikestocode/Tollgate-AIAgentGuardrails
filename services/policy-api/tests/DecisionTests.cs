using System.Net;
using System.Net.Http.Json;
using System.Text;
using System.Text.Json;
using Npgsql;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

public class DecisionTests(DbFixture fx) : IClassFixture<DbFixture>
{
    private DecisionStore Store => new(fx.Db!);

    private async Task<(Guid Tenant, Guid Env, string Project)> Seed()
    {
        var t = await fx.NewTenantAsync();
        var project = "dp" + Guid.NewGuid().ToString("N")[..8];
        await fx.Store!.CreateVersionAsync(t, $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: r-{project}, project: {project} }}\nspec: {{ type: flag }}\n", "alice");
        var env = await fx.Db!.InTenantAsync(t, async c =>
        {
            await using var cmd = new NpgsqlCommand("SELECT e.id FROM environments e WHERE e.name = 'prod'", c);
            return (Guid)(await cmd.ExecuteScalarAsync())!;
        });
        return (t, env, project);
    }

    private async Task Add(Guid tenant, Guid env, string agent = "a1", string tool = "email.send", string outcome = "allow", string mode = "enforce", int n = 1)
    {
        for (var i = 0; i < n; i++)
            await fx.Db!.InTenantAsync(tenant, async c =>
            {
                await using var cmd = new NpgsqlCommand(
                    "INSERT INTO decisions (tenant_id, environment_id, agent_id, tool, phase, rule, version, mode, outcome, latency_us) VALUES (@t, @e, @a, @tool, 'request', 'r', 1, @m, @o, 10)", c);
                cmd.Parameters.AddWithValue("t", tenant);
                cmd.Parameters.AddWithValue("e", env);
                cmd.Parameters.AddWithValue("a", agent);
                cmd.Parameters.AddWithValue("tool", tool);
                cmd.Parameters.AddWithValue("m", mode);
                cmd.Parameters.AddWithValue("o", outcome);
                return await cmd.ExecuteNonQueryAsync();
            });
    }

    [NeedsDbFact]
    public async Task NewestFirstWithFiltersAndPaging()
    {
        var (t, env, p) = await Seed();
        await Add(t, env, "a1", "email.send", "allow");
        await Add(t, env, "a2", "crm.refund", "deny");
        await Add(t, env, "a1", "crm.refund", "redact", "shadow");

        var all = await Store.QueryAsync(t, new DecisionQuery(p, "prod"));
        Assert.Equal(3, all.Count);
        Assert.True(all[0].Id > all[1].Id && all[1].Id > all[2].Id);

        Assert.Equal(2, (await Store.QueryAsync(t, new DecisionQuery(p, "prod", Agent: "a1"))).Count);
        Assert.Equal(2, (await Store.QueryAsync(t, new DecisionQuery(p, "prod", Tool: "crm.refund"))).Count);
        Assert.Single(await Store.QueryAsync(t, new DecisionQuery(p, "prod", Outcome: "deny")));
        Assert.Single(await Store.QueryAsync(t, new DecisionQuery(p, "prod", Mode: "shadow")));
        Assert.Empty(await Store.QueryAsync(t, new DecisionQuery(p, "dev")));

        var page = await Store.QueryAsync(t, new DecisionQuery(p, "prod", Limit: 2));
        var older = await Store.QueryAsync(t, new DecisionQuery(p, "prod", BeforeId: page[^1].Id));
        Assert.Equal(2, page.Count);
        Assert.Single(older);
        Assert.Equal(all[2].Id, older[0].Id);
    }

    [NeedsDbFact]
    public async Task ATailAsksForNewerRowsOldestFirstAndNeverRepeats()
    {
        var (t, env, p) = await Seed();
        await Add(t, env, n: 3);
        var first = await Store.QueryAsync(t, new DecisionQuery(p, "prod", AfterId: 0));
        Assert.Equal(3, first.Count);
        Assert.True(first[0].Id < first[1].Id && first[1].Id < first[2].Id);

        var none = await Store.QueryAsync(t, new DecisionQuery(p, "prod", AfterId: first[^1].Id));
        Assert.Empty(none);
        await Add(t, env, "late");
        var newer = await Store.QueryAsync(t, new DecisionQuery(p, "prod", AfterId: first[^1].Id));
        Assert.Equal("late", Assert.Single(newer).AgentId);
    }

    [NeedsDbFact]
    public async Task TenantsOnlySeeTheirOwnDecisionsAndRowsCannotBeChanged()
    {
        var (t, env, p) = await Seed();
        var other = await fx.NewTenantAsync();
        await Add(t, env);
        Assert.Empty(await Store.QueryAsync(other, new DecisionQuery(p, "prod")));

        foreach (var sql in new[] { "UPDATE decisions SET outcome = 'allow'", "DELETE FROM decisions", "TRUNCATE decisions" })
        {
            var ex = await Assert.ThrowsAsync<PostgresException>(() => fx.Db!.InTenantAsync(t, async c =>
            {
                await using var cmd = new NpgsqlCommand(sql, c);
                return await cmd.ExecuteNonQueryAsync();
            }));
            Assert.Contains("append only", ex.MessageText);
        }
    }

    [NeedsDbFact]
    public async Task BadQueriesAreRefused()
    {
        var (t, _, p) = await Seed();
        foreach (var q in new[]
        {
            new DecisionQuery(p, "prod", Limit: 0), new DecisionQuery(p, "prod", Limit: DecisionStore.MaxLimit + 1),
            new DecisionQuery(p, "prod", Outcome: "block"), new DecisionQuery(p, "prod", Mode: "maybe"),
            new DecisionQuery(p, "prod", AfterId: 1, BeforeId: 2),
        })
            await Assert.ThrowsAsync<UserError>(() => Store.QueryAsync(t, q));
    }
}

[Collection("process-env")]
public class DecisionHttpTests : IClassFixture<ApiFactory>
{
    private readonly ApiFactory _f;
    public DecisionHttpTests(ApiFactory f) => _f = f;

    [NeedsDbFact]
    public async Task QueryOverHttp()
    {
        var c = _f.Authed();
        Assert.Equal(HttpStatusCode.Unauthorized, (await _f.CreateClient().GetAsync("/v1/decisions?project=p&env=prod")).StatusCode);
        Assert.Equal(HttpStatusCode.BadRequest, (await c.GetAsync("/v1/decisions?env=prod")).StatusCode);          // project is required
        Assert.Equal(HttpStatusCode.BadRequest, (await c.GetAsync("/v1/decisions?project=p&env=prod&limit=abc")).StatusCode);
        Assert.Equal(HttpStatusCode.BadRequest, (await c.GetAsync("/v1/decisions?project=p&env=prod&outcome=block")).StatusCode);
        var res = await c.GetAsync("/v1/decisions?project=nothing-here&env=prod");
        Assert.Equal(HttpStatusCode.OK, res.StatusCode);
        Assert.Empty((await res.Content.ReadFromJsonAsync<JsonElement>()).GetProperty("items").EnumerateArray());
    }
}
