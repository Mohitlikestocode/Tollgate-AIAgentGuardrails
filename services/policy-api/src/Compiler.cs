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
}

public sealed class HttpCompiler(HttpClient http) : ICompiler
{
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
}
