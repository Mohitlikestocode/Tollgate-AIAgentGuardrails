using System.Reflection;
using Npgsql;

namespace Tollgate.PolicyApi;

/// <summary>Opens connections and runs work inside a transaction scoped to one tenant.</summary>
public sealed class Db(NpgsqlDataSource source)
{
    public static readonly Guid DefaultTenant = Guid.Parse("00000000-0000-0000-0000-000000000001");

    public NpgsqlDataSource Source => source;

    /// <summary>
    /// Runs work in one transaction with the tenant set, so row-level security applies.
    /// Commits if the work returns, rolls back if it throws.
    /// </summary>
    public async Task<T> InTenantAsync<T>(Guid tenant, Func<NpgsqlConnection, Task<T>> work, CancellationToken ct = default)
    {
        await using var conn = await source.OpenConnectionAsync(ct);
        await using var tx = await conn.BeginTransactionAsync(ct);
        await using (var set = new NpgsqlCommand("SELECT set_config('app.tenant_id', @t, true)", conn, tx))
        {
            set.Parameters.AddWithValue("t", tenant.ToString());
            await set.ExecuteNonQueryAsync(ct);
        }
        var result = await work(conn);
        await tx.CommitAsync(ct);
        return result;
    }
}

/// <summary>
/// Applies the numbered .sql files embedded in this assembly, once each, in order.
/// A Postgres advisory lock makes parallel starts safe. Forward only (ADR 0007).
/// </summary>
public static class Migrator
{
    private const long LockId = 7_246_001; // arbitrary, fixed

    public static async Task<int> RunAsync(NpgsqlDataSource source, CancellationToken ct = default)
    {
        await using var conn = await source.OpenConnectionAsync(ct);
        await Exec(conn, "SELECT pg_advisory_lock(" + LockId + ")", ct);
        try
        {
            await Exec(conn, "CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())", ct);
            var asm = Assembly.GetExecutingAssembly();
            var names = asm.GetManifestResourceNames()
                .Where(n => n.StartsWith("migrations/") && n.EndsWith(".sql"))
                .OrderBy(n => n, StringComparer.Ordinal)
                .ToList();
            var applied = 0;
            foreach (var name in names)
            {
                await using (var check = new NpgsqlCommand("SELECT 1 FROM schema_migrations WHERE name = @n", conn))
                {
                    check.Parameters.AddWithValue("n", name);
                    if (await check.ExecuteScalarAsync(ct) is not null) continue;
                }
                using var reader = new StreamReader(asm.GetManifestResourceStream(name)!);
                var sql = await reader.ReadToEndAsync(ct);
                await using var tx = await conn.BeginTransactionAsync(ct);
                await using (var run = new NpgsqlCommand(sql, conn, tx)) await run.ExecuteNonQueryAsync(ct);
                await using (var mark = new NpgsqlCommand("INSERT INTO schema_migrations (name) VALUES (@n)", conn, tx))
                {
                    mark.Parameters.AddWithValue("n", name);
                    await mark.ExecuteNonQueryAsync(ct);
                }
                await tx.CommitAsync(ct);
                applied++;
            }
            return applied;
        }
        finally
        {
            await Exec(conn, "SELECT pg_advisory_unlock(" + LockId + ")", ct);
        }
    }

    private static async Task Exec(NpgsqlConnection c, string sql, CancellationToken ct)
    {
        await using var cmd = new NpgsqlCommand(sql, c);
        await cmd.ExecuteNonQueryAsync(ct);
    }
}

/// <summary>
/// The relay role can read every tenant's keys and events. The role this service uses must never be
/// able to become it, or a bug that runs attacker SQL would be a cross-tenant read. Tests may allow it.
/// </summary>
public static class RoleCheck
{
    public static async Task RefuseRelayMembershipAsync(NpgsqlDataSource source, bool allow, CancellationToken ct = default)
    {
        if (allow) return;
        await using var cmd = source.CreateCommand("SELECT pg_has_role(current_user, 'tg_relay', 'MEMBER')");
        if (await cmd.ExecuteScalarAsync(ct) is true)
            throw new InvalidOperationException("The database role this service uses is a member of tg_relay. Use a different role: the relay role can read every tenant's data.");
    }
}
