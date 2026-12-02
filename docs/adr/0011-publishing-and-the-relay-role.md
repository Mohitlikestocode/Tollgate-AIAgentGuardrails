# 0011. Publishing, enforced versions and the relay role

- Status: accepted
- Date: 2026-12-02

## Context

Publishing turns the rules of a project into one signed bundle per environment. The relay then streams bundles to SDKs and gateways. Two things needed a decision: what a publish enforces, and how the relay may read across tenants.

## Decision

**What a publish enforces.** Each environment remembers, per rule, the version that is enforced (`environment_guardrails.enforced_version`). It is empty until someone enforces the rule. The enforced version never moves by itself.

- Never enforced: the latest version is only watched (shadow). A new environment starts this way, so installing Tollgate blocks nothing.
- Enforced at the latest version: the bundle item has a baseline and no candidate.
- Enforced at an older version: the older one stays enforced (baseline) and the latest runs next to it in shadow (candidate), until a person promotes it.

A publish request can name rules to `enforce` (promote the latest version) or `unenforce`. Unknown fields are errors. If nothing changed since the last bundle, no new version or event is made and the answer says `unchanged`.

**Version numbers.** Each environment has a counter that is raised under a row lock, so publishes to one environment take turns. The lock is held while the signer answers. A lock wait of 3 seconds ends in a 409, and the signer has a 5 second deadline, so a slow signer cannot pile up requests. We chose these numbers as limits, not as measurements.

**The relay role.** The relay must find an SDK key before it knows the tenant, and it reads events for every tenant. It logs in as a role that belongs to `tg_relay`. That role can read keys, environments (to load their bundles at start), bundles and events, and can mark an unpublished event as published once. It has no access to rules, audit or anything else. The app role is never a member of `tg_relay`, and `policy-api` refuses to start if it is.

This is a narrow door, not a tenant wall. A compromised relay can read every tenant's keys and, by setting the tenant itself, every tenant's bundles. We accept that because the relay already has to serve all tenants.

**The signer.** The compiler signs whatever tenant and environment it is given. It requires a bearer token (at least 32 characters) for `/v1/check` and `/v1/build` and should listen on a private address only. Each bundle carries the id of the key that signed it, and the id is stored with the bundle.

## Trade-offs

- Holding the lock across the signer call keeps version numbers gap free and simple. It costs throughput on one environment, which is low.
- Two lists (`enforce`, `unenforce`) are enough for now. Gradual percentages arrive with the rollout controller in Phase 2.
- Key rotation, with a set of trusted keys and a republish, is not built. TODO(phase-2).

## What the relay needs next

- Read events with `published_at IS NULL` using `FOR UPDATE SKIP LOCKED`, and catch up when it starts or reconnects. `LISTEN` is only a hint, because ids can commit out of order.
- Check `revoked_at` on SDK keys. A way to issue and revoke keys is still to build.
- Read a bundle by (environment, version) after setting the tenant, to answer `Last-Event-ID`.

## What would change this decision

Measured publish contention that matters, or a need to keep the relay from seeing other tenants' bundles.
