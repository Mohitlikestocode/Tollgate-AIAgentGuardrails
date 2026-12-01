using Npgsql;

namespace Tollgate.PolicyApi;

/// <summary>
/// Replays the first result of a write that is retried with the same Idempotency-Key.
/// The key row, the write and the saved response all live in one transaction, so a crash
/// leaves nothing behind and two parallel calls with one key cannot both do the work.
/// </summary>
public static class Idempotency
{
    public const int MaxKeyLength = 255;

    public static async Task<(int Status, string Body)> RunAsync(
        Db db, Guid tenant, string key, string requestHash,
        Func<NpgsqlConnection, Task<(int Status, string Body)>> work, CancellationToken ct)
    {
        if (key.Length is 0 or > MaxKeyLength)
            throw new UserError("INVALID_IDEMPOTENCY_KEY", $"Idempotency-Key must be 1 to {MaxKeyLength} characters.");

        return await db.InTenantAsync(tenant, async conn =>
        {
            // Keys are only useful for retries, so old ones are removed as we go.
            await using (var purge = new NpgsqlCommand("DELETE FROM idempotency_keys WHERE created_at < now() - interval '24 hours'", conn))
                await purge.ExecuteNonQueryAsync(ct);

            int claimed;
            await using (var ins = new NpgsqlCommand(
                "INSERT INTO idempotency_keys (tenant_id, key, request_hash) VALUES (@t, @k, @h) ON CONFLICT DO NOTHING", conn))
            {
                ins.Parameters.AddWithValue("t", tenant);
                ins.Parameters.AddWithValue("k", key);
                ins.Parameters.AddWithValue("h", requestHash);
                claimed = await ins.ExecuteNonQueryAsync(ct);
            }

            if (claimed == 0)
            {
                // Someone used this key before. If they are still running, this waits for them to commit.
                await using var sel = new NpgsqlCommand(
                    "SELECT request_hash, status_code, response_body FROM idempotency_keys WHERE key = @k FOR UPDATE", conn);
                sel.Parameters.AddWithValue("k", key);
                await using var r = await sel.ExecuteReaderAsync(ct);
                if (!await r.ReadAsync(ct) || r.IsDBNull(1))
                    throw new UserError("IDEMPOTENCY_IN_PROGRESS", "A request with this Idempotency-Key is still running. Try again.", 409);
                if (r.GetString(0) != requestHash)
                    throw new UserError("IDEMPOTENCY_MISMATCH", "This Idempotency-Key was already used with a different request.", 422);
                return (r.GetInt32(1), r.GetString(2));
            }

            var (status, body) = await work(conn);
            await using var upd = new NpgsqlCommand(
                "UPDATE idempotency_keys SET status_code = @s, response_body = @b WHERE key = @k", conn);
            upd.Parameters.AddWithValue("s", status);
            upd.Parameters.AddWithValue("b", body);
            upd.Parameters.AddWithValue("k", key);
            await upd.ExecuteNonQueryAsync(ct);
            return (status, body);
        }, ct);
    }
}
