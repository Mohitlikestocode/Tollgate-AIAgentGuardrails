# Go SDK

The SDK keeps the newest signed bundle in memory, so a check makes no network call.

```go
c, err := tollgate.New(tollgate.Options{
    RelayURL:      "https://relay.example.com",
    SDKKey:        os.Getenv("TG_SDK_KEY"),
    PublicKeyPEM:  pinnedKey,               // the compiler's public key. Pin it yourself.
    TenantID:      "…",                     // shown when you create the SDK key
    EnvironmentID: "…",
    CachePath:     "/var/lib/myapp/tollgate-bundle.json",
})
if err != nil { log.Fatal(err) }
go c.Start(ctx) // connects, keeps the bundle current, reconnects forever

res := c.Check(evaluator.Call{
    AgentID: "agent-7", Groups: []string{"support-agents"},
    Tool: "crm.refund", Phase: "request",
    Args: map[string]any{"amount": 9000},
})
switch res.Outcome {
case evaluator.Deny:     // res.Reason is a fixed reason code
case evaluator.Redact:   // use res.Args instead of the original arguments
case evaluator.Escalate: // ask a human
}
```

## What the SDK checks before it trusts a bundle

1. The signature matches the public key you pinned.
2. The bundle names your tenant and your environment.
3. Its version is newer than the one you hold.
4. It was signed by the key you pinned (the key id inside matches).

A bundle that fails any of these is dropped, `OnReject` is called, and the last good bundle stays in place. Pin
the public key in your own config. Do not fetch it from the relay, or the signature proves nothing.

## Start order and outages

1. Read the disk cache (it goes through the same checks).
2. Connect to the relay and resume from the version you hold, using `Last-Event-ID`.
3. If the relay is unreachable, keep the bundle you have and retry. Waits grow with jitter, up to 30 seconds by
   default, and a `Retry-After` from the relay is honoured. A connection that goes silent (no event and no
   heartbeat) for 60 seconds is dropped and retried.

With no bundle at all, `Check` allows the call: a new environment enforces nothing.

## What `Check` returns

`Result.Decisions` lists every rule that ran, with its version, whether it was enforced or only watched, its
outcome, and how long it took. Report them to the relay with `POST /v1/decisions` (the gateway does this for
you), so they show up in `tg tail`. Decisions carry no arguments and no answers.

C# and Python SDKs are planned. A thin Python client and the C# flag client arrive with Phase 2.
