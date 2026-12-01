# 0002. Postgres as the main store

- Status: accepted
- Date: 2026-12-02

## Context

The control plane needs transactions, row-level tenant isolation and a simple way to publish change events. It must be easy for an outside team to run with one command.

## Decision

Use Postgres for tenants, policies, rollouts, audit and the outbox. Cosmos DB from the earlier draft is dropped and may return later as an optional adapter.

## Trade-offs

- Every company can run Postgres, and the outbox pattern is simple inside one transaction.
- Row-level security gives tenant isolation in the database itself.
- It maps one to one to Azure Database for PostgreSQL.
- High-volume decision data does not fit well in Postgres at scale. That is why Scale mode adds ClickHouse (ADR 0004).

## What would change this decision

A customer need for multi-region writes that Postgres cannot meet.
