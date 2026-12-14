# Policy reference

A policy is one YAML file with one rule. `tg policy apply FILE` checks it and stores a new version.

```yaml
apiVersion: tollgate/v1
kind: Guardrail
metadata:
  key: pii-outbound-email     # 2 to 63 characters: lowercase letters, digits, dashes
  project: support
spec:
  type: content_rule
  appliesTo: { tools: ["email.send"], phase: request }
  detectors: [email_address, phone_in, aadhaar, card_number]
  action: redact
  failureMode: closed
  rollout:
    steps: [shadow, 1, 5, 25, 100]
    minSamplesPerStep: 2000
    minDurationPerStep: 30m
    gates:
      - { metric: block_rate_delta, max: 0.02 }
```

A rule key is unique across your workspace, because a rule's rollout percentage is decided by hashing the key.

Unknown fields are errors, so a typo such as `failuremode` is caught instead of ignored. YAML anchors and aliases
are not allowed. A policy can be at most 64 KB.

## Common fields

| Field | Meaning |
|---|---|
| `spec.type` | `tool_permission`, `content_rule`, `classifier_rule`, `budget` or `flag` |
| `spec.appliesTo.tools` | Tool names the rule looks at. `*` stands for any run of characters, including `.` and `/`, so `email.*` and `*` both work. |
| `spec.appliesTo.phase` | `request` (the arguments) or `response` (the tool's answer). Optional for a tool permission, which is always `request`. |
| `spec.failureMode` | `closed` blocks when the check cannot run. `open` lets the call through. Required. |
| `spec.rollout` | How a change reaches agents. Used from Phase 2. `minSamplesPerStep` must be above 0. |

## Tool permissions (Cedar)

```yaml
spec:
  type: tool_permission
  appliesTo: { tools: ["crm.refund"] }
  cedar: |
    permit (
      principal in Tollgate::AgentGroup::"support-agents",
      action == Tollgate::Action::"call_tool",
      resource == Tollgate::Tool::"crm.refund"
    ) when { context.args.amount.lessThanOrEqual(decimal("5000.00")) };
```

- Principal: `Tollgate::Agent::"<agent id>"`. Its parents are the agent's groups, `Tollgate::AgentGroup::"<name>"`.
- Action: always `Tollgate::Action::"call_tool"`.
- Resource: `Tollgate::Tool::"<tool name>"`. Its parents are tool groups, `Tollgate::ToolGroup::"<name>"`, which the
  gateway config sets (for example `destructive`).
- Context: `context.args` holds the call's arguments. `context.approved_by_human` is `false` unless a human approval
  is attached.

A permit that names neither an action nor a tool is refused, because it would allow everything.

**Numbers.** Every number in a call reaches Cedar as a decimal, whether it was written `4000`, `49.99` or `1e3`.
Compare numbers with Cedar's decimal functions: `.lessThan`, `.lessThanOrEqual`, `.greaterThan`,
`.greaterThanOrEqual`, each taking `decimal("...")`. A decimal can have at most four places after the point, so a
number like `1.00001` has no Cedar form. A comparison that cannot be evaluated (a number with too many places, a
value that is a string, a missing argument) is a check that could not run, and `failureMode` decides. This matters for
`forbid` rules: Cedar normally skips a rule that errors, so Tollgate treats any error as a failure instead of
quietly ignoring the rule.

## Content rules

```yaml
spec:
  type: content_rule
  appliesTo: { tools: ["db.query"], phase: response }
  detectors: [email_address, phone_in]
  patterns:
    - { name: order_number, regex: 'ORD-\d{8}' }
  action: redact          # redact, deny or escalate
  failureMode: closed
```

Detectors: `email_address`, `phone_in` (Indian mobile numbers), `aadhaar` (checked with its check digit),
`card_number` (checked with the Luhn test), `ssn`, `api_key`, `ip_address`.

`redact` replaces each match with `[REDACTED:<name>]`, anywhere in the arguments or the answer, including inside
lists and nested objects. `deny` blocks the call. `escalate` asks for a human to approve it.

Custom `patterns` use the part of RE2 syntax that Go and .NET treat the same way. Lookahead, backreferences,
named groups, `\Q..\E` and `\p{..}` are refused.

## Budgets

```yaml
spec:
  type: budget
  appliesTo: { tools: ["*"], phase: request }
  budget: { maxCallsPerMinute: 60, maxSpendPerDay: 500 }
  failureMode: closed
```

Counted per agent. Calls use one-minute windows and spend uses UTC days. Counters live in the gateway's memory
for now.

## Classifier rules

`type: classifier_rule` with `model` and a `threshold` above 0 and up to 1. The model is named `tollgate-injection@v2`: a name and a version. A rule asks the classifier service for exactly that version, so changing the version in a policy is a rule change and goes through a rollout like any other. Set `TG_CLASSIFIER_URL` on the gateway (or pass `Options.Classifier` in the Go SDK) to turn the check on. Without a classifier, or if it is slow or down, the rule's `failureMode` decides. See [classifier.md](classifier.md).

## Flags

`type: flag` is a feature flag or a piece of config that agents read. It never blocks a tool call. It is compiled, signed and published like any rule, so a change to it can be rolled out to 1, 5, 25 and 100 percent and rolled back.

```yaml
spec:
  type: flag
  failureMode: open
  rollout: { steps: [1, 5, 25, 100], minSamplesPerStep: 100 }
  flag:
    variants: { on: true, off: false }
    defaultVariant: off
    targeting:
      - { variant: on, when: { team: support }, percent: 25 }
```

Rules are tried in order and the first match wins. A rule matches when every `when` entry equals the same attribute of the context (compared as text), and, with `percent`, the targeting key falls in that share of the 10,000 buckets. A percent rule needs a targeting key. Limits: 50 variants, 50 rules, 10 `when` entries, 4096 bytes for each value.

**Read flags** with the C# SDK ([sdk-dotnet.md](sdk-dotnet.md)) or over HTTP with OFREP ([ofrep.md](ofrep.md)).

**Rolling out a flag is stepped by hand.** Flag reads are not recorded, so the automatic gates have nothing to measure. Move it on with `tg rollout promote ID` and back with `tg rollout rollback ID`. Left alone it pauses after the stall time. `TODO(phase-3b)`: record flag reads so gates can judge them.

## Gates

```yaml
gates:
  - { metric: block_rate_delta,     max: 0.02 }
  - { metric: p99_latency_ms_delta, max: 2 }
  - { metric: task_success_delta,   min: -0.01 }
```

Each gate has exactly one of `max` or `min`, and a finite number. Gates run from Phase 2.
