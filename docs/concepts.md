# Concepts

Tollgate sits between AI agents and the tools they use. It treats every guardrail as a versioned rule and
rolls a change out slowly, so a bad rule cannot hit every agent at once.

## The parts

| Part | What it does |
|---|---|
| **policy-api** | Stores rules. Every change is a new immutable version. Publishes signed bundles. |
| **compiler** | Checks rules and signs bundles. It is the only code that reads a rule's text. |
| **relay** | Streams the newest bundle to gateways and SDKs. Takes decisions back from them. |
| **gateway** | An MCP proxy. An agent points its tool server URL at it. It checks every tool call. |
| **SDK** | The same checks inside your own program, with no network call per check. |
| **tg** | The command line tool. |

## Rules, versions and bundles

A **rule** (also called a guardrail) has a key such as `refund-limit`, a type, and a list of versions. A version
never changes. Saving a changed rule makes version 2. Saving the same text again does nothing.

A **bundle** is everything one environment (dev, staging or prod) needs: the rules and which version of each to
run. Bundles are signed with ECDSA P-256. Each bundle has a number that only goes up. A client refuses a bundle
that is not newer than the one it has, that is for another tenant or environment, or that is not signed by the
key it was told to trust.

## Watching before enforcing

A new environment **enforces nothing**. Every rule is only watched (shadow mode): it runs on real calls and
writes down what it would have done, but the call is not changed or blocked. When you are happy with what the
log shows, you turn a rule on:

```
tg publish -project support -env prod -enforce refund-limit
```

The enforced version never moves by itself. If you edit an enforced rule, the new version is only watched, next
to the old one that stays enforced, until you promote it with `-enforce` again. `-unenforce` goes back to
watching.

Gradual rollout (1%, 5%, 25%, 100%) with automatic checks and rollback arrives in Phase 2. The bundle format
already carries a baseline and a candidate version and a percentage, and an agent's place in the percentage is
fixed by a hash of the rule key and the agent id, so an agent never flips in the middle of a rollout.

## What a check can do

For each tool call the gateway or SDK runs the rules that apply, cheapest first:

1. **Tool permissions** (Cedar). Is this agent allowed to call this tool with these arguments?
2. **Budgets.** Calls per minute and spend per day, per agent.
3. **Content rules.** Find personal data or secrets in the arguments or in the tool's answer, then redact,
   deny or ask for approval.
4. **Classifier.** Prompt-injection score. Arrives in Phase 4. Until then a rule that needs it follows its
   `failureMode`.

The answer is the strongest of the enforced results: deny, then escalate, then redact, then allow. Every redaction
is applied. Results from rules that are only watched are recorded and never change the answer.

A tool that no permission rule mentions is not blocked by permissions. A tool that a permission rule does
mention is denied unless some permit matches.

## When a check cannot run

Each rule says what to do: `failureMode: closed` blocks the call, `open` lets it through with a warning. There is
no default. You have to choose.

## The decision log

Every check writes one row: which agent, which tool, which rule and version, whether it was enforced or watched,
the outcome, a reason code and how long it took. The log never holds the call's arguments or the tool's answer.

Reason codes: `PERMISSION_DENIED`, `BUDGET_EXCEEDED`, `PII_REDACTED`, `PII_BLOCKED`, `INJECTION_SUSPECTED`,
`CHECK_UNAVAILABLE_FAIL_CLOSED`, `CHECK_UNAVAILABLE_FAIL_OPEN`, `KILL_SWITCH`.

```
tg tail -project support -env prod
```

## Rolling out in steps

A rollout moves one version of one rule through the steps in its `rollout.steps`, for example `[shadow, 1, 5, 100]`.
`shadow` only watches. A number is the share of agents that enforce the new version. Which agents are in that share does
not change: each agent has a fixed bucket from 0 to 9,999 for each rule, so the agents at 1% are still in at 5%.

At each step a separate service, the canary judge, compares calls on the new version with calls on the old one. It
answers `pass`, `fail` or `waiting`. `waiting` is a real answer: it means there is not enough data to tell, and it never
counts as a pass. A pass moves the rollout to the next step. A fail rolls it back to the old version. Only the controller
(or a person) moves a rollout; the judge only answers. If the judge is down, nothing moves.

Gates you can use today: `block_rate_delta` (how many more calls are blocked) and `p99_latency_ms_delta` (how much slower).
Other metrics stay "waiting" until their data exists. Details and the reasons are in
[ADR 0014](adr/0014-rollouts-and-the-canary-judge.md).

Calls from one agent look alike, so the judge counts agents, not only calls. The block rate interval is widened to the
agent level, and a rate needs calls from at least 5 different agents on each side to pass and 3 to fail. (Latency is still
judged call by call.) If a step cannot be judged for 24 hours, because too few calls arrive, the controller pauses it and
says why in the rollout history. Change the time with `TG_CONTROLLER_STALL_HOURS`. Without `TG_JUDGE_URL` the controller
still runs, but only rules with no checks move on their own.

Commands: `tg rollout start|list|status|pause|resume|rollback|promote`.

## What you can rely on, and what you cannot yet

- If the relay or policy-api is down, gateways and SDKs keep using the last bundle they verified, and start from
  a copy on disk after a restart.
- Lite mode login is one admin token and a signed agent id. It is meant for trying Tollgate on one machine. Real
  login (OIDC) and roles are still to come (TODO(phase-2b)).
- Messages the tool server sends on its own stream are not scanned, so the gateway refuses that stream by
  default.
