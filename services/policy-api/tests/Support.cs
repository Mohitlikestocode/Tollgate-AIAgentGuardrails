using System.Text.Json;
using Npgsql;
using Xunit;
using YamlDotNet.Serialization;

namespace Tollgate.PolicyApi.Tests;

/// <summary>Runs only when TG_TEST_DATABASE points at a Postgres the test role owns. The Makefile always sets it.</summary>
public sealed class NeedsDbFact : FactAttribute
{
    public NeedsDbFact()
    {
        if (Environment.GetEnvironmentVariable("TG_TEST_DATABASE") is null)
            Skip = "Set TG_TEST_DATABASE to run database tests (make test does this).";
    }
}

/// <summary>
/// Stands in for the Go compiler. It reads just enough YAML to give back key, project and type.
/// A document containing the word INVALID is reported as invalid. The real parser is tested in Go.
/// </summary>
public sealed class FakeCompiler : ICompiler
{
    public int Calls;
    public volatile bool FailBuild;

    public Task<SignedBundle> BuildAsync(string bundleJson, CancellationToken ct = default)
    {
        if (FailBuild) throw new UserError("COMPILER_UNAVAILABLE", "signer is down", 503);
        // The real signer stamps its key id into the bundle. The fake does the same.
        var node = System.Text.Json.Nodes.JsonNode.Parse(bundleJson)!.AsObject();
        node["keyId"] = "fake-key-id";
        var bytes = System.Text.Encoding.UTF8.GetBytes(node.ToJsonString());
        var hash = Convert.ToHexString(System.Security.Cryptography.SHA256.HashData(bytes)).ToLowerInvariant();
        return Task.FromResult(new SignedBundle(bytes, hash, "fake-signature"));
    }

    public Task<CheckResult> CheckAsync(string yaml, CancellationToken ct = default)
    {
        Interlocked.Increment(ref Calls);
        if (yaml.Contains("INVALID"))
            return Task.FromResult(new CheckResult(false, [new Issue(3, "error", "this is invalid")], "", "", "", "", ""));
        var root = (Dictionary<object, object>)new DeserializerBuilder().Build().Deserialize<object>(yaml);
        string F(string s, string f) => (string)((Dictionary<object, object>)root[s])[f];
        var hash = Convert.ToHexString(System.Security.Cryptography.SHA256.HashData(System.Text.Encoding.UTF8.GetBytes(yaml))).ToLowerInvariant();
        return Task.FromResult(new CheckResult(true, [], F("metadata", "key"), F("metadata", "project"), F("spec", "type"), hash, JsonSerializer.Serialize(root)));
    }
}

public sealed class DbFixture : IAsyncLifetime
{
    public NpgsqlDataSource? Source { get; private set; }
    public Db? Db { get; private set; }
    public FakeCompiler Compiler { get; } = new();
    public PolicyStore? Store { get; private set; }
    public Publisher? Publisher { get; private set; }
    public RolloutEngine? Engine { get; private set; }
    /// <summary>The same database as the relay's own login role, which belongs to tg_relay.</summary>
    public NpgsqlDataSource? RelaySource { get; private set; }
    public Db? RelayDb { get; private set; }

    public async Task InitializeAsync()
    {
        var cs = Environment.GetEnvironmentVariable("TG_TEST_DATABASE");
        if (cs is null) return;
        Source = NpgsqlDataSource.Create(cs);
        await Migrator.RunAsync(Source);
        Db = new Db(Source);
        Store = new PolicyStore(Db, Compiler);
        Publisher = new Publisher(Db, Compiler);
        Engine = new RolloutEngine(Db, Publisher);

        var relay = new NpgsqlConnectionStringBuilder(cs) { Username = "tg_relay_test", Password = "tg_relay_test_pw" };
        RelaySource = NpgsqlDataSource.Create(relay.ConnectionString);
        RelayDb = new Db(RelaySource);
    }

    public async Task DisposeAsync()
    {
        if (Source is not null) await Source.DisposeAsync();
        if (RelaySource is not null) await RelaySource.DisposeAsync();
    }

    /// <summary>A new tenant, so tests never see each other's rows. The row is written as that tenant, as RLS requires.</summary>
    public async Task<Guid> NewTenantAsync()
    {
        var id = Guid.NewGuid();
        await Db!.InTenantAsync(id, async conn =>
        {
            await using var cmd = new NpgsqlCommand("INSERT INTO tenants (id, name) VALUES (@i, @n)", conn);
            cmd.Parameters.AddWithValue("i", id);
            cmd.Parameters.AddWithValue("n", "t-" + id.ToString("N")[..8]);
            return await cmd.ExecuteNonQueryAsync();
        });
        return id;
    }

    public async Task<long> CountAsync(Guid tenant, string table) =>
        await Db!.InTenantAsync(tenant, async c =>
        {
            await using var cmd = new NpgsqlCommand($"SELECT count(*) FROM {table}", c);
            return (long)(await cmd.ExecuteScalarAsync())!;
        });
}
