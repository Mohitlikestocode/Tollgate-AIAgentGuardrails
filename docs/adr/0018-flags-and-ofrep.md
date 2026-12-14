# 18. Flags are one more rule type, evaluated locally, with OFREP on the relay

- Status: accepted
- Date: 2026-12-14

## Context

Agents need feature flags and config, changed as carefully as rules. Some clients cannot run a Tollgate SDK.

## Decision

- A flag is a guardrail of type `flag` inside the same signed bundle, so versions, rollouts, rollback and audit work without new machinery.
- SDKs evaluate flags locally. The relay also answers OFREP from the bundle it holds.
- The Go evaluator is the reference. Shared JSON vectors check the other implementations.
- Targeting is small on purpose: attribute equality and a percent split using the rollout bucket function.

## Consequences

- No new service or store.
- Flag reads are not recorded, so automatic gates cannot judge a flag rollout. A person promotes it.
- OFREP answers trust the relay. Signature checks happen only in SDKs.
- No segments, comparisons or prerequisites. Add them only when someone needs them, with vectors first.
