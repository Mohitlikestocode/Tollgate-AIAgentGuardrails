using System.Text.Json;
using System.Text.Json.Serialization;

namespace Tollgate.Sdk;

// The parts of a bundle this SDK reads. Unknown fields are ignored, so a newer compiler does not break an older SDK.

public sealed class FlagRule
{
    [JsonPropertyName("variant")] public string Variant { get; set; } = "";
    [JsonPropertyName("when")] public Dictionary<string, string>? When { get; set; }
    [JsonPropertyName("percent")] public int Percent { get; set; }
}

public sealed class FlagSpec
{
    [JsonPropertyName("variants")] public Dictionary<string, JsonElement> Variants { get; set; } = new();
    [JsonPropertyName("defaultVariant")] public string DefaultVariant { get; set; } = "";
    [JsonPropertyName("targeting")] public List<FlagRule>? Targeting { get; set; }
}

public sealed class Spec
{
    [JsonPropertyName("type")] public string Type { get; set; } = "";
    [JsonPropertyName("flag")] public FlagSpec? Flag { get; set; }
}

public sealed class VersionRef
{
    [JsonPropertyName("version")] public int Version { get; set; }
    [JsonPropertyName("spec")] public Spec Spec { get; set; } = new();
}

public sealed class Item
{
    [JsonPropertyName("key")] public string Key { get; set; } = "";
    [JsonPropertyName("baseline")] public VersionRef? Baseline { get; set; }
    [JsonPropertyName("candidate")] public VersionRef? Candidate { get; set; }
    [JsonPropertyName("mode")] public string Mode { get; set; } = "";
    [JsonPropertyName("percent")] public int Percent { get; set; }

    /// <summary>The version this agent gets. In shadow mode that is always the baseline.</summary>
    public VersionRef? Resolve(string agentId)
    {
        if (Mode == "shadow") return Baseline;
        if (Candidate != null && Bucket.InCohort(Key, agentId, Percent)) return Candidate;
        return Baseline;
    }
}

public sealed class Bundle
{
    [JsonPropertyName("tenant")] public string Tenant { get; set; } = "";
    [JsonPropertyName("environment")] public string Environment { get; set; } = "";
    [JsonPropertyName("keyId")] public string KeyId { get; set; } = "";
    [JsonPropertyName("version")] public ulong Version { get; set; }
    [JsonPropertyName("items")] public List<Item> Items { get; set; } = new();
}
