# 0013. Decisions reach the log through the relay

- Status: accepted
- Date: 2026-12-02

## Context

Gateways produce one decision per check. They need to send them somewhere, and `tg tail` needs to read them.
The control plane's database role is tenant scoped, and a gateway only holds an SDK key.

## Decision

A gateway sends decisions to the relay (`POST /v1/decisions`), authenticated with its SDK key. The relay already
authenticates SDK keys and already has the narrow `tg_relay` database role, so it stores the rows. It sets the tenant
and environment from the key, never from the request. The relay can add rows to `decisions` and cannot read,
change or delete them. `policy-api` reads them with `GET /v1/decisions`, filtered by project and environment, in
the normal tenant-scoped way.

A decision describes the call: agent, tool, phase, rule, version, whether it was enforced or watched, the outcome, a
reason code, latency and a trace id. It holds no arguments and no answers, so personal data never lands in the log.

The gateway sends decisions in batches from a bounded queue. If the queue is full the oldest events are dropped and
counted. An agent never waits for the log. A batch the relay refuses as malformed is dropped once, not retried.

The table is append only (no update, delete or truncate) and partitioned by time, with one default partition for now.

## Hardening

- The relay stamps the time itself. A sender cannot backdate its own events.
- The relay cleans each event (control characters and NUL removed, names cut to their limits) and keeps the valid ones
  when others in the batch are bad. It answers with how many it accepted and rejected. A request with nothing valid is a 400.
- The gateway cleans tool and agent names before it reports them, and the CLI strips control characters when it prints, so a
  hostile tool name cannot wedge the log or spoof a terminal.
- The reporter splits a batch the relay calls too large, and drops one event that is too large on its own.
- A stream is re-checked against the key every 30 seconds, so a revoked key loses its open connection. A refused key is
  remembered for 5 seconds, so a flood of bad keys is not a flood of database queries. These are chosen values.
- An optional per-key connection limit exists and is off by default, because a whole fleet normally shares one key.

## Still open

- The same SDK key that reads bundles writes decisions, so any holder can write false decisions for its environment. A
  separate decision-writer key and a rate limit per key are TODO(phase-2), before the canary judge relies on this data.
- Updates are sent as whole bundles, not deltas (SPEC section 6). TODO(phase-2).

## Trade-offs

- A compromised gateway key could fill the log for its own environment. The relay caps a batch at 500 events and a
  request at 1 MB. Per-key rate limits are not built yet.
- Dropping events under pressure means the log is not a complete record in a bad hour. The drop count is on the
  gateway's `/healthz`.
- Lite mode keeps decisions in Postgres. Scale mode moves them to ClickHouse behind the same `DecisionStore` idea.

## What would change this decision

A need for a complete, lossless audit trail. That would use a disk-backed queue in the gateway. TODO(phase-3): monthly
partitions and a retention job.
