using System.Text.Json;

namespace Tollgate.Sdk;

/// <summary>OpenFeature reasons, the same strings OFREP uses.</summary>
public static class Reason
{
    public const string Static = "STATIC";
    public const string Default = "DEFAULT";
    public const string TargetingMatch = "TARGETING_MATCH";
    public const string Split = "SPLIT";
    public const string Error = "ERROR";
}

public static class ErrorCode
{
    public const string FlagNotFound = "FLAG_NOT_FOUND";
    public const string Parse = "PARSE_ERROR";
}

/// <summary>The answer for one flag. When ErrorCode is set, Value is null and Reason is ERROR.</summary>
public sealed record FlagResult(string Key, JsonElement? Value, string Variant, string Reason, string? ErrorCode, int Version);

/// <summary>Local flag evaluation. It must give the same answers as the Go reference (conformance/flags.json).</summary>
public static class FlagEvaluator
{
    public static FlagResult Evaluate(Bundle bundle, string key, string targetingKey, IReadOnlyDictionary<string, string>? attributes = null)
    {
        attributes ??= new Dictionary<string, string>();
        FlagResult Fail(string code) => new(key, null, "", Reason.Error, code, 0);

        var version = bundle.Items.FirstOrDefault(i => i.Key == key)?.Resolve(targetingKey);
        if (version == null || version.Spec.Type != "flag") return Fail(ErrorCode.FlagNotFound);
        var flag = version.Spec.Flag;
        if (flag == null) return Fail(ErrorCode.Parse);

        FlagResult Pick(string variant, string reason) =>
            flag.Variants.TryGetValue(variant, out var value)
                ? new FlagResult(key, value.Clone(), variant, reason, null, version.Version)
                : Fail(ErrorCode.Parse);

        foreach (var rule in flag.Targeting ?? new List<FlagRule>())
        {
            if (!Matches(key, rule, targetingKey, attributes)) continue;
            return Pick(rule.Variant, rule.Percent > 0 ? Reason.Split : Reason.TargetingMatch);
        }
        return Pick(flag.DefaultVariant, (flag.Targeting?.Count ?? 0) == 0 ? Reason.Static : Reason.Default);
    }

    private static bool Matches(string flagKey, FlagRule rule, string targetingKey, IReadOnlyDictionary<string, string> attributes)
    {
        if (rule.When != null)
            foreach (var (name, want) in rule.When)
                if (!attributes.TryGetValue(name, out var got) || got != want) return false;
        if (rule.Percent > 0)
        {
            if (targetingKey.Length == 0) return false; // a split needs someone to split
            return Bucket.InCohort(flagKey, targetingKey, rule.Percent);
        }
        return true;
    }
}
