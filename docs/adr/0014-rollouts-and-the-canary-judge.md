# 0014. Rollouts and the canary judge

- Status: accepted
- Date: 2026-12-02

## Context

Phase 2 makes a rule change safe: it is watched, then enforced for 1%, 5%, 25% and 100% of agents, and a statistical check
at each step stops a bad change by itself. SPEC section 5 gives the state machine. This record fixes the parts the SPEC leaves open.

## Decision

**A rollout moves one version of one rule through the steps of that rule's `rollout.steps`.** Its states are `shadow`,
`canary`, `paused`, `completed` and `rolled_back`. There is at most one active rollout per rule per environment. Every
change of state adds one to its `generation`, and a change is made with a row lock and a check of the current state, so a
retried or doubled command cannot skip a step.

**The bundle follows the rollout.** While a rollout is active, the rule's bundle item holds the old enforced version as the
baseline and the new version as the candidate. In `shadow` the candidate only runs for logging. In `canary` agents in the
first N percent of cohort buckets enforce the candidate. In `paused` the candidate goes back to shadow. When a rollout
completes, the new version becomes the enforced version. When it is rolled back, nothing changes for the baseline. Every
change of state publishes a new signed bundle in the same transaction.

**The judge is a pure statistics service.** The controller reads counts and latencies from the decision log and sends
them to `canary-judge`. It answers `pass`, `fail` or `waiting` for each gate. Keeping the database out of the judge means it
needs no cross-tenant access and can be tested with plain numbers.

- A gate fails only when we are confident it is broken: the confidence interval of the difference lies beyond the limit.
- A gate passes only when we are confident it is fine **and** enough samples exist. `waiting` is a real answer and never a pass.
- Rates (`block_rate_delta`) compare the share of denied decisions of the candidate with the baseline, with a confidence
  interval for the difference of two proportions.
- Latency (`p99_latency_ms_delta`) compares the 99th percentile of each group. The interval comes from a seeded bootstrap,
  and a Mann-Whitney U test must agree with it before a latency gate can fail.
- Looking at the data again and again would raise the false alarm rate. The error spent at look k is the total divided by k(k+1), so
  the shares add up to at most the total however many looks there are, and the interval at each look is wider than a single-look interval. This is simple and safe, and a little
  slow to decide. A proper sequential test can replace it later.

**On a failed gate the controller rolls back by itself.** The rollout becomes `rolled_back`, keeps the step it failed at, the
baseline is published again, and an event `gate_failed` records which gate and with what numbers. SPEC section 5 says a
failed gate pauses, rolls back and opens an incident. Incidents are Phase 5, so for now the event and the audit log are the record.

**A gate with no source of data never passes.** `task_success_delta` needs a task-success signal that does not exist yet. A rollout
with such a gate stays `waiting` until a person moves it on with `promote`, which is audited. The example rules use only gates that
have data.

**Cohort comparison uses the decision log.** Baseline and candidate decisions for the same step window are compared. In the shadow
step both run on every call. In a percent step the candidate decides for the cohort and the baseline for everyone else.

**The controller runs inside `policy-api` in Lite mode,** as a background service that holds one Postgres session advisory lock for as long as it leads (released by name when it stops), so only
one runs at a time even with several `policy-api` processes. It is the same code as a separate `rollout-controller` service would be
and can be split out later. Lite mode has one tenant, so the controller works on that tenant.

## Not in this phase

Hosted demo (needs a cloud account), the C# SDK and OFREP, login with roles (promote in production needing an approver), the error
budget rule, and the metrics that have no data source yet (`task_success_delta`, wrongly blocked, errors).

## Trade-offs

- Spending less error at each later look makes the judge careful, so a rollout that is clearly fine can take a little longer to pass.
- Because the judge sees only numbers, it cannot say why a gate failed. The controller adds the gate, values and sample counts to the event.
- Running the controller in the API process means a heavy API load shares CPU with it.

## What would change this decision

Measured judge latency or false alarm rates that matter, or a need to scale the controller separately from the API.

## Amendment: agents, not only calls, and steps that cannot be judged

The judge's first version treated calls as independent. They are not: one agent's calls are alike, and a cohort is a set
of agents. The controller now sends counts per agent. The block rate interval is the wider of the plain interval and a
ratio-estimator interval over agents, and a rate needs 5 agents per side to pass and 3 to fail (chosen numbers, not
measured). Latency is still call by call, which is a known limit. A step that cannot be judged for `TG_CONTROLLER_STALL_HOURS`
(default 24, a chosen number) is paused by the controller with a reason, so a quiet rule does not wait without end.
