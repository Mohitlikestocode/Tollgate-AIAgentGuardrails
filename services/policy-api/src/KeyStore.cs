using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Npgsql;
using NpgsqlTypes;

namespace Tollgate.PolicyApi;

public sealed record SdkKeyCreated(Guid Id, string Name, string Prefix, string Project, string Environment, Guid TenantId, Guid EnvironmentId, string Secret, DateTimeOffset CreatedAt);

public sealed record SdkKeyInfo(Guid Id, string Name, string Prefix, DateTimeOffset CreatedAt, DateTimeOffset? RevokedAt);

/// <summary>
/// SDK keys let a relay, gateway or SDK read one environment's bundles. The secret is shown once.
/// Only its SHA-256 hash is stored, so a database leak does not leak working keys. The key is long
/// and random, so a fast hash is enough and no salt is needed (ADR 0008).
/// </summary>
public sealed class KeyStore(Db db)
{
    public const string Prefix = "tg_live_";
    private const int PrefixShown = 12; // "tg_live_" plus four characters, enough to tell keys apart

    /// <summary>The hash the relay looks keys up by. The relay does the same SHA-256 of the whole key string.</summary>
    public static byte[] Hash(string secret) => SHA256.HashData(Encoding.UTF8.GetBytes(secret));

    public static string NewSecret()
    {
        // 32 random bytes as URL-safe base64 without padding: 43 characters.
        var b64 = Convert.ToBase64String(RandomNumberGenerator.GetBytes(32)).TrimEnd('=').Replace('+', '-').Replace('/', '_');
        return Prefix + b64;
    }

    public Task<SdkKeyCreated> CreateAsync(Guid tenant, string project, string environment, string name, string author, CancellationToken ct = default)
    {
        name = name.Trim();
        if (name.Length is 0 or > 100)
            throw new UserError("INVALID_REQUEST", "A key needs a name of 1 to 100 characters, such as the service that will use it.");

        return db.InTenantAsync(tenant, async conn =>
        {
            Guid? envId;
            await using (var find = new NpgsqlCommand(
                "SELECT e.id FROM environments e JOIN projects p ON p.id = e.project_id WHERE p.name = @p AND e.name = @e", conn))
            {
                find.Parameters.AddWithValue("p", project);
                find.Parameters.AddWithValue("e", environment);
                envId = await find.ExecuteScalarAsync(ct) as Guid?;
            }
            if (envId is null)
                throw new UserError("NOT_FOUND", $"There is no environment '{environment}' in project '{project}'. Create a rule in that project first.", 404);

            var secret = NewSecret();
            var id = Guid.NewGuid();
            var now = DateTimeOffset.UtcNow;
            await using (var ins = new NpgsqlCommand(
                "INSERT INTO sdk_keys (id, tenant_id, environment_id, name, prefix, key_hash, created_at) VALUES (@id, @t, @e, @n, @p, @h, @c)", conn))
            {
                ins.Parameters.AddWithValue("id", id);
                ins.Parameters.AddWithValue("t", tenant);
                ins.Parameters.AddWithValue("e", envId.Value);
                ins.Parameters.AddWithValue("n", name);
                ins.Parameters.AddWithValue("p", secret[..PrefixShown]);
                ins.Parameters.AddWithValue("h", Hash(secret));
                ins.Parameters.AddWithValue("c", now);
                await ins.ExecuteNonQueryAsync(ct);
            }
            await Audit(conn, tenant, author, "sdk_key.create", $"{project}/{environment}", new { id, name, prefix = secret[..PrefixShown] }, ct);
            // The SDK needs both ids to check that a bundle is for its own tenant and environment.
            return new SdkKeyCreated(id, name, secret[..PrefixShown], project, environment, tenant, envId.Value, secret, now);
        }, ct);
    }

    public Task<IReadOnlyList<SdkKeyInfo>> ListAsync(Guid tenant, string project, string environment, CancellationToken ct = default) =>
        db.InTenantAsync<IReadOnlyList<SdkKeyInfo>>(tenant, async conn =>
        {
            var rows = new List<SdkKeyInfo>();
            await using var cmd = new NpgsqlCommand(
                "SELECT k.id, k.name, k.prefix, k.created_at, k.revoked_at FROM sdk_keys k " +
                "JOIN environments e ON e.id = k.environment_id JOIN projects p ON p.id = e.project_id " +
                "WHERE p.name = @p AND e.name = @e ORDER BY k.created_at", conn);
            cmd.Parameters.AddWithValue("p", project);
            cmd.Parameters.AddWithValue("e", environment);
            await using var r = await cmd.ExecuteReaderAsync(ct);
            while (await r.ReadAsync(ct))
                rows.Add(new SdkKeyInfo(r.GetGuid(0), r.GetString(1), r.GetString(2), r.GetFieldValue<DateTimeOffset>(3), r.IsDBNull(4) ? null : r.GetFieldValue<DateTimeOffset>(4)));
            return rows;
        }, ct);

    /// <summary>Revoking twice is fine and changes nothing the second time. Returns false if there is no such key.</summary>
    public Task<bool> RevokeAsync(Guid tenant, Guid keyId, string author, CancellationToken ct = default) =>
        db.InTenantAsync(tenant, async conn =>
        {
            await using var cmd = new NpgsqlCommand(
                "UPDATE sdk_keys SET revoked_at = COALESCE(revoked_at, now()) WHERE id = @id RETURNING prefix", conn);
            cmd.Parameters.AddWithValue("id", keyId);
            if (await cmd.ExecuteScalarAsync(ct) is not string prefix) return false;
            await Audit(conn, tenant, author, "sdk_key.revoke", keyId.ToString(), new { prefix }, ct);
            return true;
        }, ct);

    private static async Task Audit(NpgsqlConnection conn, Guid tenant, string actor, string action, string target, object detail, CancellationToken ct)
    {
        await using var au = new NpgsqlCommand("INSERT INTO audit_log (tenant_id, actor, action, target, detail) VALUES (@t, @a, @x, @k, @d)", conn);
        au.Parameters.AddWithValue("t", tenant);
        au.Parameters.AddWithValue("a", actor);
        au.Parameters.AddWithValue("x", action);
        au.Parameters.AddWithValue("k", target);
        au.Parameters.Add(new NpgsqlParameter("d", NpgsqlDbType.Jsonb) { Value = JsonSerializer.Serialize(detail) });
        await au.ExecuteNonQueryAsync(ct);
    }
}
