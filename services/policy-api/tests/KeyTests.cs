using System.Net;
using System.Net.Http.Json;
using System.Text;
using System.Text.Json;
using Npgsql;
using Xunit;

namespace Tollgate.PolicyApi.Tests;

public class KeyTests(DbFixture fx) : IClassFixture<DbFixture>
{
    private KeyStore Keys => new(fx.Db!);

    private async Task<Guid> TenantWithRule(string project = "keys")
    {
        var t = await fx.NewTenantAsync();
        await fx.Store!.CreateVersionAsync(t,
            $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: r-{Guid.NewGuid():N}, project: {project} }}\nspec: {{ type: flag }}\n",
            "alice");
        return t;
    }

    [Fact]
    public void SecretsAreLongRandomAndPrefixed()
    {
        var a = KeyStore.NewSecret();
        var b = KeyStore.NewSecret();
        Assert.StartsWith("tg_live_", a);
        Assert.Equal(8 + 43, a.Length);
        Assert.NotEqual(a, b);
        Assert.Matches("^tg_live_[A-Za-z0-9_-]{43}$", a); // safe in a header and a URL
        Assert.Equal(32, KeyStore.Hash(a).Length);
    }

    [NeedsDbFact]
    public async Task CreateShowsTheSecretOnceAndStoresOnlyItsHash()
    {
        var t = await TenantWithRule();
        var created = await Keys.CreateAsync(t, "keys", "prod", "checkout-gateway", "alice");
        Assert.StartsWith("tg_live_", created.Secret);
        Assert.Equal(created.Secret[..12], created.Prefix);
        Assert.Equal(t, created.TenantId);
        Assert.NotEqual(Guid.Empty, created.EnvironmentId);

        // The row has the hash and the prefix. The secret itself is nowhere in it.
        var (hash, prefix, name, dump) = await fx.Db!.InTenantAsync(t, async c =>
        {
            await using var cmd = new NpgsqlCommand("SELECT key_hash, prefix, name, k::text FROM sdk_keys k WHERE id = @i", c);
            cmd.Parameters.AddWithValue("i", created.Id);
            await using var r = await cmd.ExecuteReaderAsync();
            await r.ReadAsync();
            return ((byte[])r[0], r.GetString(1), r.GetString(2), r.GetString(3));
        });
        Assert.Equal(KeyStore.Hash(created.Secret), hash);
        Assert.Equal(created.Prefix, prefix);
        Assert.Equal("checkout-gateway", name);
        Assert.DoesNotContain(created.Secret, dump);

        var listed = (await Keys.ListAsync(t, "keys", "prod")).Single();
        Assert.Equal(created.Id, listed.Id);
        Assert.Null(listed.RevokedAt);
        Assert.Equal(1, await fx.CountAsync(t, "audit_log") - 1); // the rule's audit row plus this one
        Assert.DoesNotContain(created.Secret, await AuditText(t));
    }

    private async Task<string> AuditText(Guid t) => await fx.Db!.InTenantAsync(t, async c =>
    {
        await using var cmd = new NpgsqlCommand("SELECT string_agg(a::text, ' ') FROM audit_log a", c);
        return (string)(await cmd.ExecuteScalarAsync())!;
    });

    [NeedsDbFact]
    public async Task RevokeIsRepeatableAndOnlyForTheOwningTenant()
    {
        var t = await TenantWithRule();
        var other = await fx.NewTenantAsync();
        var k = await Keys.CreateAsync(t, "keys", "prod", "svc", "alice");

        Assert.False(await Keys.RevokeAsync(other, k.Id, "mallory"));        // not theirs
        Assert.Null((await Keys.ListAsync(t, "keys", "prod")).Single().RevokedAt);
        Assert.True(await Keys.RevokeAsync(t, k.Id, "alice"));
        var first = (await Keys.ListAsync(t, "keys", "prod")).Single().RevokedAt;
        Assert.NotNull(first);
        Assert.True(await Keys.RevokeAsync(t, k.Id, "alice"));               // again: still fine
        Assert.Equal(first, (await Keys.ListAsync(t, "keys", "prod")).Single().RevokedAt); // and the time does not move
        Assert.False(await Keys.RevokeAsync(t, Guid.NewGuid(), "alice"));    // no such key
    }

    [NeedsDbFact]
    public async Task BadRequestsAreRefused()
    {
        var t = await TenantWithRule();
        Assert.Equal(404, (await Assert.ThrowsAsync<UserError>(() => Keys.CreateAsync(t, "nope", "prod", "svc", "a"))).Status);
        Assert.Equal(404, (await Assert.ThrowsAsync<UserError>(() => Keys.CreateAsync(t, "keys", "qa", "svc", "a"))).Status);
        Assert.Equal(400, (await Assert.ThrowsAsync<UserError>(() => Keys.CreateAsync(t, "keys", "prod", "  ", "a"))).Status);
        Assert.Equal(400, (await Assert.ThrowsAsync<UserError>(() => Keys.CreateAsync(t, "keys", "prod", new string('n', 101), "a"))).Status);
    }

    [NeedsDbFact]
    public async Task TheRelayFindsAKeyByHashUntilItIsRevoked()
    {
        var t = await TenantWithRule();
        var k = await Keys.CreateAsync(t, "keys", "prod", "svc", "alice");

        async Task<int> Lookup() => await fx.RelayDb!.InTenantAsync(Guid.NewGuid(), async c =>
        {
            await using var cmd = new NpgsqlCommand("SELECT count(*) FROM sdk_keys WHERE key_hash = @h AND revoked_at IS NULL", c);
            cmd.Parameters.AddWithValue("h", KeyStore.Hash(k.Secret));
            return (int)(long)(await cmd.ExecuteScalarAsync())!;
        });

        Assert.Equal(1, await Lookup());
        await Keys.RevokeAsync(t, k.Id, "alice");
        Assert.Equal(0, await Lookup());
    }
}

[Collection("process-env")]
public class KeyHttpTests : IClassFixture<ApiFactory>
{
    private readonly ApiFactory _f;
    public KeyHttpTests(ApiFactory f) => _f = f;

    [NeedsDbFact]
    public async Task CreateListRevokeOverHttp()
    {
        var c = _f.Authed();
        var project = "kh" + Guid.NewGuid().ToString("N")[..8];
        var spec = $"apiVersion: tollgate/v1\nkind: Guardrail\nmetadata: {{ key: r-{project}, project: {project} }}\nspec: {{ type: flag }}\n";
        await c.PostAsync("/v1/policies", new StringContent(JsonSerializer.Serialize(new { spec }), Encoding.UTF8, "application/json"));
        var url = $"/v1/projects/{project}/environments/prod/keys";

        var res = await c.PostAsync(url, new StringContent("{\"name\":\"gw\"}", Encoding.UTF8, "application/json"));
        Assert.Equal(HttpStatusCode.Created, res.StatusCode);
        Assert.Contains("no-store", res.Headers.CacheControl!.ToString());
        var created = await res.Content.ReadFromJsonAsync<JsonElement>();
        var secret = created.GetProperty("secret").GetString()!;
        Assert.StartsWith("tg_live_", secret);

        var listText = await (await c.GetAsync(url)).Content.ReadAsStringAsync();
        Assert.DoesNotContain(secret, listText);          // never shown again
        Assert.Contains(created.GetProperty("prefix").GetString()!, listText);

        var id = created.GetProperty("id").GetString();
        Assert.Equal(HttpStatusCode.NoContent, (await c.PostAsync($"/v1/keys/{id}/revoke", null)).StatusCode);
        Assert.Equal(HttpStatusCode.NotFound, (await c.PostAsync($"/v1/keys/{Guid.NewGuid()}/revoke", null)).StatusCode);

        Assert.Equal(HttpStatusCode.BadRequest, (await c.PostAsync(url, new StringContent("{}", Encoding.UTF8, "application/json"))).StatusCode);
        Assert.Equal(HttpStatusCode.BadRequest, (await c.PostAsync(url, new StringContent("{nope", Encoding.UTF8, "application/json"))).StatusCode);
        Assert.Equal(HttpStatusCode.Unauthorized, (await _f.CreateClient().PostAsync(url, new StringContent("{\"name\":\"x\"}", Encoding.UTF8, "application/json"))).StatusCode);
    }
}
