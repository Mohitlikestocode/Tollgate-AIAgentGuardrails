# 0004. Lite mode first, Scale mode second

- Status: accepted
- Date: 2026-12-02

## Context

One person is building this on a zero budget. Outside teams need to try it in five minutes. The free hosted demo has strict limits.

## Decision

Build Lite mode first: Postgres only, started with `docker compose up`. Scale mode (Redpanda, ClickHouse, Valkey, Helm) comes in Phase 3. Both sit behind the same two interfaces, `ChangeFeed` and `DecisionStore`, so service code does not change between modes.

## Trade-offs

- Every phase is useful on its own and the quickstart stays small.
- Scale claims wait until Phase 3 and Phase 6. We publish only numbers that appear in `bench/results/`.
- The two interfaces must be designed early so Scale mode does not force a rewrite.

## What would change this decision

If Lite mode cannot handle the 10k simulated client test in Phase 1, we pull the bus forward.
