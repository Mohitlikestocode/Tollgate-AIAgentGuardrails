using System.Buffers.Binary;
using System.Security.Cryptography;
using System.Text;

namespace Tollgate.Sdk;

/// <summary>
/// Cohort buckets. Must match conformance/bucket.json and the Go compiler: SHA-256 of the policy key, a zero byte,
/// then the agent id. The first 8 bytes as a big-endian number, modulo 10000.
/// </summary>
public static class Bucket
{
    public const int Count = 10000;

    public static int Of(string policyKey, string agentId)
    {
        var key = Encoding.UTF8.GetBytes(policyKey);
        var agent = Encoding.UTF8.GetBytes(agentId);
        var buffer = new byte[key.Length + 1 + agent.Length];
        key.CopyTo(buffer, 0);
        agent.CopyTo(buffer, key.Length + 1);
        var sum = SHA256.HashData(buffer);
        return (int)(BinaryPrimitives.ReadUInt64BigEndian(sum) % Count);
    }

    public static bool InCohort(string policyKey, string agentId, int percent)
    {
        if (percent <= 0) return false;
        if (percent >= 100) return true;
        return Of(policyKey, agentId) < percent * Count / 100;
    }
}
