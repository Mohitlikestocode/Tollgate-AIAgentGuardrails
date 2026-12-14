# 0019. Show which calls a rule change affects

- Status: accepted
- Date: 2026-12-14

## Context

A block rate says that something changed, not what. A person deciding about a rule wants to see which agents and tools
would be treated differently. The console already listed the latest disagreements, at most 100 rows, with no totals.

## Decision

Add `GET /v1/rollouts/{id}/impact`: calls compared, how many differ (newly blocked, newly allowed, other), and the
largest groups by agent, tool and phase. It is computed from the decision log when asked, with no new table. A call is
compared when the new version checked it in shadow and, if there was an old version, the old one enforced it under the
same trace id.

## Trade-offs

- No call content is stored or shown, only what the decision log already holds, so the list says who and what tool, not the arguments.
- Totals exist only for calls seen in the shadow step.
- Calls are paired by trace id. Agents often send one `traceparent` for a whole task, so the gateway adds a part of
  its own to make the id unique per call. A reporter that does not do this cannot inflate the count, but its pairing is
  approximate.
- The query reads all of the rollout's decisions each time.
- Permission rules that apply to the same tool are enforced together and logged under a joined name such as `a,b`, while
  a watched version is checked alone. They are not paired, because the two answers are not about the same question.
- In scale mode the decision sink can write a batch twice after a crash, which would count those calls twice.

## What would change this decision

If the query gets slow on large rollouts, keep running totals as decisions arrive. If redacted call samples are ever stored, a change could be tried on past calls before any rollout starts.
