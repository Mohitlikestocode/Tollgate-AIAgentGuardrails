using System.Net;
using System.Net.Http.Headers;
using System.Text.Json;

namespace Tollgate.Sdk;

public sealed class TollgateOptions
{
    /// <summary>Base address of the relay.</summary>
    public required Uri RelayUrl { get; init; }
    public required string SdkKey { get; init; }
    /// <summary>The compiler's public key as PEM. Bundles signed by anything else are refused.</summary>
    public required string PublicKeyPem { get; init; }
    public required string TenantId { get; init; }
    public required string EnvironmentId { get; init; }
    public TimeSpan PollInterval { get; init; } = TimeSpan.FromSeconds(5);
}

/// <summary>
/// Feature flags for .NET agents. It keeps the newest verified bundle in memory and answers from it, so a flag read
/// never waits for the network. If the relay is down or sends something that does not verify, the last good bundle
/// stays. Before the first bundle arrives every read returns the caller's fallback.
///
/// This SDK reads flags only. Tool call checks (Cedar, CEL, limits) are done by the Go SDK and the gateway.
/// It polls instead of holding a stream open, so a change can take up to PollInterval to arrive.
/// </summary>
public sealed class TollgateClient : IDisposable
{
    private readonly TollgateOptions _options;
    private readonly HttpClient _http;
    private readonly bool _ownsHttp;
    private readonly System.Security.Cryptography.ECDsa _key;
    private readonly string _keyId;
    private readonly SemaphoreSlim _refreshing = new(1, 1);
    private readonly CancellationTokenSource _stop = new();
    private Bundle? _bundle;
    private string? _etag;
    private Task? _loop;
    private long _rejected;

    public TollgateClient(TollgateOptions options, HttpClient? http = null)
    {
        _options = options;
        _ownsHttp = http == null;
        _http = http ?? new HttpClient { Timeout = TimeSpan.FromSeconds(10) };
        _key = BundleVerifier.LoadPublicKey(options.PublicKeyPem);
        _keyId = BundleVerifier.KeyId(_key);
    }

    /// <summary>Version of the bundle in use, 0 before the first one.</summary>
    public ulong Version => Volatile.Read(ref _bundle)?.Version ?? 0;

    /// <summary>How many bundles were refused. Alert on this: it means tampering or a wrong key.</summary>
    public long Rejected => Interlocked.Read(ref _rejected);

    /// <summary>Asks the relay once. Returns true if a newer bundle was installed.</summary>
    public async Task<bool> RefreshAsync(CancellationToken cancel = default)
    {
        await _refreshing.WaitAsync(cancel);
        try
        {
            using var request = new HttpRequestMessage(HttpMethod.Get, new Uri(_options.RelayUrl, "/v1/bundle"));
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", _options.SdkKey);
            if (_etag != null) request.Headers.TryAddWithoutValidation("If-None-Match", _etag);
            using var response = await _http.SendAsync(request, cancel);
            // 404 means nothing has been published yet.
            if (response.StatusCode is HttpStatusCode.NotModified or HttpStatusCode.NotFound) return false;
            response.EnsureSuccessStatusCode();

            var signed = JsonSerializer.Deserialize<SignedBundle>(await response.Content.ReadAsByteArrayAsync(cancel));
            if (signed == null) return false;
            var held = Version;
            if (held != 0 && signed.Version == held) return false;
            try
            {
                var bundle = BundleVerifier.Verify(signed, _key, _options.TenantId, _options.EnvironmentId, held);
                if (bundle.KeyId != _keyId) throw new BundleRejectedException("bundle names a key this SDK does not pin");
                Volatile.Write(ref _bundle, bundle);
                _etag = response.Headers.ETag?.ToString();
                return true;
            }
            catch (BundleRejectedException)
            {
                Interlocked.Increment(ref _rejected);
                throw;
            }
        }
        finally
        {
            _refreshing.Release();
        }
    }

    /// <summary>Starts polling in the background until Dispose.</summary>
    public void Start()
    {
        _loop ??= Task.Run(async () =>
        {
            while (!_stop.IsCancellationRequested)
            {
                try { await RefreshAsync(_stop.Token); }
                catch (OperationCanceledException) when (_stop.IsCancellationRequested) { return; }
                catch (Exception) { /* keep the last good bundle and try again */ }
                try { await Task.Delay(_options.PollInterval, _stop.Token); }
                catch (OperationCanceledException) { return; }
            }
        });
    }

    public FlagResult Evaluate(string key, string targetingKey, IReadOnlyDictionary<string, string>? attributes = null)
    {
        var bundle = Volatile.Read(ref _bundle);
        return bundle == null
            ? new FlagResult(key, null, "", Reason.Error, ErrorCode.FlagNotFound, 0)
            : FlagEvaluator.Evaluate(bundle, key, targetingKey, attributes);
    }

    public bool GetBoolean(string key, bool fallback, string targetingKey, IReadOnlyDictionary<string, string>? attributes = null) =>
        Evaluate(key, targetingKey, attributes).Value is { ValueKind: JsonValueKind.True or JsonValueKind.False } v ? v.GetBoolean() : fallback;

    public string GetString(string key, string fallback, string targetingKey, IReadOnlyDictionary<string, string>? attributes = null) =>
        Evaluate(key, targetingKey, attributes).Value is { ValueKind: JsonValueKind.String } v ? v.GetString()! : fallback;

    public double GetNumber(string key, double fallback, string targetingKey, IReadOnlyDictionary<string, string>? attributes = null) =>
        Evaluate(key, targetingKey, attributes).Value is { ValueKind: JsonValueKind.Number } v ? v.GetDouble() : fallback;

    public void Dispose()
    {
        _stop.Cancel();
        try { _loop?.Wait(TimeSpan.FromSeconds(2)); }
        catch (AggregateException) { }
        if (_ownsHttp) _http.Dispose();
        _key.Dispose();
    }
}
