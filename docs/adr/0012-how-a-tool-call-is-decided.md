# 0012. How a tool call is decided

- Status: accepted
- Date: 2026-12-02

## Context

The gateway and every SDK must give the same answer for the same call. Several rules can apply to one call, some
enforced and some only watched, and a check can fail to run.

## Decision

One package, `services/evaluator`, decides a call, and the gateway and the Go SDK both use it.

- **Order:** Cedar permissions, then budgets, then content rules, then the classifier. After an enforced denial the
  later enforced checks are skipped.
- **Strength:** deny beats escalate beats redact beats allow. Every redaction is applied, one after another.
- **Shadow:** a rule that is only watched runs on a copy of the call, so it can never change the answer. Its verdict
  is recorded.
- **Permissions:** all enforced permission rules that apply to a tool are merged into one Cedar policy set and judged
  together, so one rule's permit is not undone by another rule that says nothing about the agent. A tool that one does
  mention is denied unless a permit matches.
- **A tool no permission rule mentions is allowed.** This differs from SPEC section 8, which says that if no permission rule
  matches, the answer is deny. We chose it on purpose for now: in observe mode and on a new install nothing may block, and
  a new tool should not stop working by accident. The cost is that an unmentioned tool is unprotected. Recorded here so it
  is a decision and not a surprise. TODO(phase-2): an environment setting `defaultPermission: deny`, and a report of tools
  seen in the decision log that no rule names.
- **Tool names:** a pattern's `*` matches any run of characters, including `.` and `/`.
- **A check that cannot run** (broken Cedar, an unreadable argument, no classifier yet) follows the rule's
  `failureMode`: closed denies with `CHECK_UNAVAILABLE_FAIL_CLOSED`, open allows with
  `CHECK_UNAVAILABLE_FAIL_OPEN`. There is no default.
- **Numbers in Cedar:** every JSON number becomes a Cedar `Decimal`, whole or not, so a rule compares numbers one way
  every time (`context.args.amount.lessThanOrEqual(decimal("5000.00"))`). An earlier version used `Long` for whole
  numbers and `Decimal` for the rest, which made a refund rule work for 4000 and fail for 49.99. A number with more than
  four decimal places has no Decimal form and counts as a check that could not run.
- **Cedar errors:** Cedar skips a rule that errors while it evaluates, so a `forbid` that cannot be evaluated (a string
  where a number was expected, a missing argument) would be ignored and the call allowed. Any Cedar error is therefore
  treated as a check that could not run, and `failureMode` decides, whatever the decision would have been.
- **Look-alike text:** before detectors run, the text is normalised: digits from other scripts become 0 to 9, and zero-width
  and combining characters are dropped. Matches are mapped back to the original text, so the right bytes are redacted.
  Map keys and JSON numbers are scanned too. Cards are found as whole groups of digits, so other digits written next to a card
  do not hide it. Base64 or otherwise encoded data is not decoded. That limit is real.
- **Detectors:** `aadhaar` is checked with its Verhoeff check digit and `card_number` with the Luhn test, so
  look-alike numbers are not redacted.
- **Identity:** the agent's groups come from its signed identity. Tool groups come from the gateway's config.

Each rule in that set gets its own row in the decision log, with the set's one answer, under its own name and version.
A watched version of a permission rule is judged together with the enforced permission rules of the other keys, as it
would be once enforced. Before December 2026 it was judged alone and the set was logged under a joined name, so a
harmless edit to one of two rules on a tool looked as if it would block calls, and was rolled back.

So with two permission rules on a tool, one call writes two rows. A budget or content rule added a row per rule already.
The incident detector and the console overview count calls, not rows.

A watched version that stops applying to a call (a narrower `appliesTo`) still writes a row, with what would happen
without it, so the difference shows before it is enforced.

One limit follows. A denial by the set is recorded against every rule in it, also one that only holds permits, so the
per rule figures can overstate what a rule did. A watched version that starts covering new calls is compared from its own side,
with no old row to pair, so those calls are missing from `tg rollout impact`.

## Trade-offs

- Merging permission rules makes a decision depend on which rules are present, which is what Cedar's own
  permit-and-forbid model does.
- A tool that is not mentioned is allowed, so a new tool is not blocked by accident, but it is also not protected
  until a rule names it. Observe mode and the decision log show unprotected tools.
- Budget counters are in memory per process. Two gateways count separately. TODO(phase-3).

## What would change this decision

A need for default deny on every tool, or counters shared across gateways.
