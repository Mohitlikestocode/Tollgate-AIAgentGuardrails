# .NET SDK

Feature flags for .NET agents. It holds a signed bundle in memory, so reading a flag does not use the network.

```csharp
using var tollgate = new TollgateClient(new TollgateOptions
{
    RelayUrl = new Uri("http://localhost:8081"),
    SdkKey = Environment.GetEnvironmentVariable("TG_SDK_KEY")!,
    PublicKeyPem = File.ReadAllText("compiler-public.pem"),
    TenantId = "...",
    EnvironmentId = "...",
});
await tollgate.RefreshAsync();   // first load
tollgate.Start();                // then poll, every 5 seconds by default

bool on = tollgate.GetBoolean("new-refund-flow", false, targetingKey: "support-agent-1");
```

A bundle is used only if its hash, signature (with your pinned key), tenant, environment and version order all check out. A refused bundle counts in `Rejected` and the last good one stays. Before the first bundle arrives, reads return your fallback value.

It is tested against the same files as the Go code: `conformance/bucket.json`, `flags.json` and `signed-bundle.json`.

```
dotnet test sdks/dotnet/tests
```

## Not done

- **It reads flags only.** Tool call checks (Cedar, CEL, limits, classifier) are in the Go SDK and the gateway.
- It polls. It does not use the relay's stream, so a change can take up to the poll interval.
- No disk cache, no OpenFeature provider package, and it is not published to NuGet (`TODO(phase-3b)`).
- It was tested against a fake relay in the tests, not against a running one.
