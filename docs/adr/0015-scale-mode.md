# 0015. Scale mode: a queue, a history store and a shared cache

- Status: accepted
- Date: 2026-12-02

## Context

Lite mode writes every decision straight to Postgres from the relay. That is simple and fine for one machine. It does not
survive many gateways reporting at once, it keeps the long history in a database built for transactions, and every relay
replica asks Postgres about the same SDK keys after a restart. SPEC section 9 asks for relays that scale on connections and
for decisions that do not depend on one database being fast at the moment of a burst.

## Decision

**Decisions go through a queue.** With `TG_RELAY_KAFKA_BROKERS` set, the relay no longer writes decisions to Postgres. It
produces them to a Kafka compatible topic (Redpanda) and answers 202 only after every in-sync replica has the batch. The key
is the environment, so one environment's decisions stay in order on one partition. The relay still checks, cleans and
time-stamps every event first, exactly as in Lite mode.

**A separate service writes them.** `decision-sink` reads the topic in a consumer group and gives each batch to its writers:
Postgres (what the canary judge and `tg tail` read) and ClickHouse (the long history). It commits the queue offset only after
every writer took the batch. A writer that fails is retried with a pause, and nothing is skipped. A message that is not a
valid decision is counted and left out, so one bad message cannot block the queue. The sink checks messages again with the
relay's own rules, because it does not trust the queue.

**Delivery is at least once.** A crash after a write and before the commit repeats the batch. ClickHouse keeps one row for
each queue message (ReplacingMergeTree on partition and offset), so counts with `FINAL` are exact after a repeat. Postgres has
no such key, so a repeat can leave a few duplicate rows there. The judge compares rates over thousands of calls, so a repeated
batch moves them very little, but it is a known limit. A later change can add an offset column to Postgres.

**ClickHouse is written over its HTTP interface.** This needs no driver and no extra dependency. The schema is created by the sink.

**Valkey is a shared cache for key lookups, nothing else.** A relay asks Valkey before it asks Postgres. Only good answers are
shared, under a hash of the key, never the key. If Valkey is slow or down, the relay goes straight to Postgres, so Valkey can
never take the relay down. A revoked key can still work for the cache time (30 seconds), the same trade the relay already makes.

**The canary judge keeps reading Postgres.** Rolling decisions into ClickHouse for the judge is possible later. For now the
sink writes recent decisions to Postgres too. A retention job for that table is `TODO(phase-3b)`.

**Packaging is a Helm chart plus a render check.** Every service is one entry in `values.yaml`, rendered by one template.
KEDA scales relays on `tollgate_relay_connections` and the sink on queue lag. The chart can also run single copy
dev versions of Postgres, Redpanda and ClickHouse, for kind. A Go test renders the chart without Helm and checks the result.
That test does not replace `helm lint` and `helm template` in CI.

## Consequences

- A burst of decisions is absorbed by the queue, and the stores catch up.
- There are four more things to run (queue, history store, cache, sink). Lite mode still needs none of them.
- Exact decision counts need `FINAL` in ClickHouse, and Postgres can hold a few repeats after a crash.
- Not done in this phase: OpenTelemetry traces (`TODO(phase-3b)`), a retention job for the Postgres decisions table,
  running the chart on a real kind cluster (no `kind` or `helm` on the dev machine), and the 100k run (Phase 6).
