using System.Net.Http.Json;
using System.Text.Json;

namespace Tollgate.PolicyApi;

public sealed record Issue(int Line, string Severity, string Message);

/// <summary>What the compiler says about one policy document.</summary>
public sealed record CheckResult(bool Valid, IReadOnlyList<Issue> Issues, string Key, string Project, string Type, string ContentHash, string SpecJson);

/// <summary>
/// The compiler is the only parser of policy documents (ADR 0008). The control plane sends it the
/// raw text and stores what comes back, so Go and C# never disagree about what a policy means.
/// </summary>
public interface ICompiler
{
    Task<CheckResult> CheckAsync(string yaml, CancellationToken ct = default);

    /// <summary>Signs a bundle. Bundle is the JSON the compiler expects (tenant, environment, version, items).</summary>
    Task<SignedBundle> BuildAsync(string bundleJson, CancellationToken ct = default);
}

/// <summary>A bundle as it travels: the exact signed bytes, their hash and the signature.</summary>
public sealed record SignedBundle(byte[] Bundle, string Hash, string Signature);

public sealed class HttpCompiler(HttpClient http) : ICompiler
{
    public static readonly TimeSpan SignTimeout = TimeSpan.FromSeconds(5);

    private sealed record Wire(bool Valid, List<Issue>? Issues, string? Key, string? Project, string? Type, string? ContentHash, JsonElement? SpecJson);

    public async Task<CheckResult> CheckAsync(string yaml, CancellationToken ct = default)
    {
        HttpResponseMessage res;
        try
        {
            res = await http.PostAsJsonAsync("/v1/check", new { spec = yaml }, ct);
        }
        catch (HttpRequestException e)
        {
            throw new UserError("COMPILER_UNAVAILABLE", "The policy checker is not reachable, so nothing was saved. Try again in a moment. " + e.Message, 503);
        }
        if (!res.IsSuccessStatusCode)
            throw new UserError("COMPILER_ERROR", $"The policy checker refused the request ({(int)res.StatusCode}).", 502);

        var w = await res.Content.ReadFromJsonAsync<Wire>(new JsonSerializerOptions(JsonSerializerDefaults.Web), ct)
            ?? throw new UserError("COMPILER_ERROR", "The policy checker sent an empty answer.", 502);
        return new CheckResult(w.Valid, w.Issues ?? [], w.Key ?? "", w.Project ?? "", w.Type ?? "", w.ContentHash ?? "", w.SpecJson?.GetRawText() ?? "");
    }

    public async Task<SignedBundle> BuildAsync(string bundleJson, CancellationToken ct = default)
    {
        HttpResponseMessage res;
        // Signing holds a database lock, so it gets a short deadline of its own.
        using var deadline = CancellationTokenSource.CreateLinkedTokenSource(ct);
        deadline.CancelAfter(SignTimeout);
        try
        {
            using var content = new StringContent("{\"bundle\":" + bundleJson + "}", System.Text.Encoding.UTF8, "application/json");
            res = await http.PostAsync("/v1/build", content, deadline.Token);
        }
        catch (Exception e) when (e is HttpRequestException || (e is OperationCanceledException && !ct.IsCancellationRequested))
        {
            throw new UserError("COMPILER_UNAVAILABLE", "The signer did not answer in time, so nothing was published. Try again in a moment.", 503);
        }
        // The signer's own message can describe internals, so it is not passed on.
        if (res.StatusCode == System.Net.HttpStatusCode.UnprocessableEntity)
            throw new UserError("INVALID_BUNDLE", "The signer refused to sign this bundle.", 422);
        if (!res.IsSuccessStatusCode)
            throw new UserError("COMPILER_ERROR", $"The signer refused the request ({(int)res.StatusCode}).", 502);

        var s = await res.Content.ReadFromJsonAsync<SignedBundle>(new JsonSerializerOptions(JsonSerializerDefaults.Web), ct)
            ?? throw new UserError("COMPILER_ERROR", "The signer sent an empty answer.", 502);
        if (s.Bundle is null || s.Bundle.Length == 0 || string.IsNullOrEmpty(s.Hash) || string.IsNullOrEmpty(s.Signature))
            throw new UserError("COMPILER_ERROR", "The signer sent an incomplete bundle.", 502);
        return s;
    }
}
