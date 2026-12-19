using System.Security.Cryptography;
using System.Text;

namespace Tollgate.Examples.AgentFramework;

/// <summary>
/// Tells the Tollgate gateway which agent is calling: four headers, signed with a secret the two share. This is the
/// whole integration on the agent's side. The format is in services/gateway/identity.go.
/// </summary>
public sealed class TollgateIdentity(string secret, string agentId, string[] groups) : DelegatingHandler(new HttpClientHandler())
{
    public static string Sign(string secret, string agentId, string[] groups, long unixSeconds)
    {
        // Each name has its length in front, so two different identities can never produce the same text.
        static string Part(string s) => $"{Encoding.UTF8.GetByteCount(s)}:{s}\n";
        var text = $"tollgate-agent-v2\n{unixSeconds}\n{Part(agentId)}{groups.Length}\n{string.Concat(groups.Select(Part))}";
        return Convert.ToHexStringLower(HMACSHA256.HashData(Encoding.UTF8.GetBytes(secret), Encoding.UTF8.GetBytes(text)));
    }

    protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct)
    {
        var now = DateTimeOffset.UtcNow.ToUnixTimeSeconds();
        request.Headers.Add("X-Tollgate-Agent", agentId);
        request.Headers.Add("X-Tollgate-Groups", string.Join(',', groups));
        request.Headers.Add("X-Tollgate-Timestamp", now.ToString());
        request.Headers.Add("X-Tollgate-Signature", Sign(secret, agentId, groups, now));
        return base.SendAsync(request, ct);
    }
}
