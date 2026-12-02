# 0017. Change Insights: detect, collect, measure, rank

- Status: accepted
- Date: 2026-12-02

## Context

SPEC section 10.3 wants Tollgate to name the likely cause of an incident among recent changes. Real incidents come without
labels: nobody records the true cause. The decision data already carries which rule and version made each decision, and
rollouts record when each rule version went live.

## Decision

**Detection lives in the policy API.** A background worker (one process at a time, by Postgres advisory lock 7_246_003, like the
rollout controller) reads 5 minute buckets of enforced decisions and raises an incident when the blocked share stays above
a line for 15 minutes. The line comes from the older half of a 3 hour window, so a long problem cannot make itself look
normal. Only blocked-call incidents are found live. The decisions table has latency, but a slow-call definition needs a
chosen cut-off and no real traffic to check it against.

**Candidates come from rollouts and from reported changes.** Rollouts that enforce a rule are read from the rollouts table.
Anything else (deploy, config edit, Terraform apply, model release) is reported with `POST /v1/changes` and stored in
`change_events`, append only. Tollgate does not guess at changes it was not told about.

**The ranker gets numbers, not text.** For each candidate the API sends how many calls the change can touch and how many were
blocked, before and after the anomaly began, and the same for all other calls. A separate Python service turns that into
features, scores it with LightGBM LambdaRank, and returns the order and a sentence for each suspect. All feature code is in
that service, so training and serving cannot differ. The same JSON comes from the lab and from the live API.

**Labels come from a fault-injection lab.** A simulator makes incidents with a known culprit, hidden among harmless changes
that overlap in the calls they touch, include late decoys, canary rollouts and weak effects. The ranker trains on 1,500 of
them and is measured on 300 others, against two baselines: the most recent change, and the change whose own calls moved
most. The result file says it is lab data.

**An honest fallback.** With no ranker, a plain rule orders the suspects by the same difference. The incident stores
`ranked_by` and shows it, so nobody takes a plain rule for the model.

**No language model in the loop.** The sentence for each suspect is built from the ranker's own numbers. SPEC allows an LLM
brief on top. It is left out so that every claim on screen is backed by a number.

## Consequences

- The measured accuracy is about the simulator. It is an upper-bound-style sanity check, not a promise.
- A change nobody reports cannot be named. Wiring Argo CD, Terraform and CI to `/v1/changes` is the user's job.
- Overlap between changes is guessed from their scopes. When a scope is not given the change is assumed to touch everything.
- A rollout at a low percentage shows a diluted effect in the calls of its rule. The ranker saw that in the lab through the
  `rollout_pct` feature, but it has not seen real rollouts.
- Not done: slow-call detection, an LLM brief, Compose and Helm packaging (`TODO(phase-5b)`).
