# 0009. How an agent is assigned to a cohort

- Status: accepted
- Date: 2026-12-02

## Context

A rollout exposes a new rule version to 1%, 5%, 25% and then all agents. The same agent must always land in the same place for the same rule, and every language (Go gateway, Go SDK, C# SDK, console) must agree on the answer.

## Decision

`bucket = first 8 bytes of SHA-256(policyKey + 0x00 + agentID), read big-endian, modulo 10000`.

An agent is exposed at P percent when `bucket < P * 100`. Buckets only grow, so an agent exposed at 5% is still exposed at 25%.

The zero byte stops two different pairs, such as ("ab", "c") and ("a", "bc"), from hashing the same input. SPEC says `hash(policy_key + agent_id) mod 10000` and this keeps that meaning. Shared test cases live in `conformance/bucket.json`, and every language must pass them.

Scope note: cohorts are Phase 2 work in SPEC section 19. The rule is fixed now because the bundle format and the shared test cases depend on it.

A bundle item carries a baseline version, an optional candidate version, a mode and a percent. In enforce mode an agent in the cohort gets the candidate and everyone else gets the baseline. In shadow mode everyone gets the baseline and the candidate only runs for logging. `Item.Resolve` in the compiler is the one place that decides this.

## Trade-offs

- SHA-256 is slower than a simple hash, but a check happens once per agent per policy and the result can be cached.
- A different key gives a different assignment, so one unlucky agent is not always first in every rollout.

## What would change this decision

Measured cost of hashing on the gateway hot path, which would only be a number from `bench/results/`.
