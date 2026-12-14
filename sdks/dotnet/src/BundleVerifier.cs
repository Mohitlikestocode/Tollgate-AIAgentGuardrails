using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace Tollgate.Sdk;

/// <summary>A bundle as it travels: the exact signed bytes, their hash and a signature. Same shape as the relay sends.</summary>
public sealed class SignedBundle
{
    [JsonPropertyName("version")] public ulong Version { get; set; }
    [JsonPropertyName("keyId")] public string KeyId { get; set; } = "";
    [JsonPropertyName("hash")] public string Hash { get; set; } = "";
    [JsonPropertyName("signature")] public string Signature { get; set; } = "";

    /// <summary>Base64 on the wire, which System.Text.Json reads straight into bytes.</summary>
    [JsonPropertyName("bundle")] public byte[] Bundle { get; set; } = Array.Empty<byte>();
}

public sealed class BundleRejectedException(string message) : Exception(message);

/// <summary>
/// Checks a signed bundle the same way the Go SDK does: hash of the bytes, ECDSA P-256 signature over
/// "tollgate-bundle-v1", a zero byte and the bytes, then tenant, environment and version order.
/// The bytes are verified as received and never encoded again.
/// </summary>
public static class BundleVerifier
{
    private static readonly byte[] Domain = Encoding.ASCII.GetBytes("tollgate-bundle-v1\0");

    public static Bundle Verify(SignedBundle signed, ECDsa pinnedKey, string tenant, string environment, ulong newerThan)
    {
        if (tenant.Length == 0 || environment.Length == 0)
            throw new ArgumentException("Verify needs the expected tenant and environment.");

        var hash = Convert.ToHexString(SHA256.HashData(signed.Bundle)).ToLowerInvariant();
        if (hash != signed.Hash) throw new BundleRejectedException("bundle hash does not match its bytes");

        byte[] signature;
        try { signature = Convert.FromBase64String(signed.Signature); }
        catch (FormatException) { throw new BundleRejectedException("bundle signature is not valid base64"); }

        byte[] data = [.. Domain, .. signed.Bundle];
        bool ok;
        try { ok = pinnedKey.VerifyData(data, signature, HashAlgorithmName.SHA256, DSASignatureFormat.Rfc3279DerSequence); }
        catch (CryptographicException) { ok = false; }
        if (!ok) throw new BundleRejectedException("bundle signature is not valid");

        Bundle bundle;
        try { bundle = JsonSerializer.Deserialize<Bundle>(signed.Bundle) ?? throw new JsonException("empty"); }
        catch (JsonException e) { throw new BundleRejectedException("bundle is not valid JSON: " + e.Message); }

        if (bundle.Tenant != tenant || bundle.Environment != environment)
            throw new BundleRejectedException($"bundle is for {bundle.Tenant}/{bundle.Environment}, not {tenant}/{environment}");
        if (bundle.Version <= newerThan)
            throw new BundleRejectedException($"bundle version {bundle.Version} is not newer than the {newerThan} already held");
        return bundle;
    }

    public static ECDsa LoadPublicKey(string pem)
    {
        var key = ECDsa.Create();
        key.ImportFromPem(pem);
        if (key.KeySize != 256) throw new ArgumentException("the public key must be ECDSA P-256");
        return key;
    }

    /// <summary>The first 8 bytes of the SHA-256 of the public key in hex. It names a key without carrying it.</summary>
    public static string KeyId(ECDsa key) =>
        Convert.ToHexString(SHA256.HashData(key.ExportSubjectPublicKeyInfo()).AsSpan(0, 8)).ToLowerInvariant();
}
