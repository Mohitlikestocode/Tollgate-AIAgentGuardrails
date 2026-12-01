# 0007. Share contracts, not code, across C# and Go

- Status: accepted
- Date: 2026-12-02

## Context

The outbox writer is C# (`policy-api`). The change feed reader is Go (`relay`). The decision writer is Go (`gateway`). Decisions are read by Go (`canary-judge`) and by C# through `DecisionService.Query`.

## Decision

`ChangeFeed` and `DecisionStore` are Go interfaces that live only in the Go data plane. Each has a Postgres implementation first, and Kafka and ClickHouse implementations in Phase 3. The things shared across languages are:

- the `outbox` table shape and the NOTIFY channel name,
- `ChangeEvent` and `DecisionEvent` messages in `proto/tollgate/v1`,
- the JSON cases in `conformance/`.

Generated Go proto code is committed so `make test` needs no plugins. C# proto code is generated at build time from `proto/`.

`policy-api` owns the database schema. Migrations are forward-only numbered `.sql` files in `services/policy-api/migrations/`, applied at startup under a Postgres advisory lock. Go services never migrate. They check a schema version at startup and report not ready if it is behind. Row-level security is on from the first migration, with `tenant_id` set per transaction.

## Trade-offs

- No cross-language interface code to keep in sync.
- Raw SQL migrations instead of an ORM, because row-level security and partitioned tables need hand-written SQL.

## What would change this decision

Needing a third language to read or write the outbox.
