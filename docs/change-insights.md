# Change Insights

When the share of blocked calls jumps and stays up, Tollgate opens an incident, lists every change from the two hours
before, and ranks them by how likely each one is the cause. The design is in [ADR 0017](adr/0017-change-insights.md).

## Read this first

- The ranker was trained and tested on **simulated incidents** from a fault-injection lab (`services/insights-ranker/tollgate_ranker/sim.py`).
  The true cause is known there because the lab plants it. No real incident has been used.
- So the scores below describe how well the ranker solves the lab's puzzle. They do **not** say how often it names the right
  cause in your system. Treat them as proof that the method works on a hard synthetic case, nothing more.
- Only **blocked-call** incidents are found live. Slow-call incidents exist in the lab and the ranker, but nothing detects them live yet.
- Rule changes are read from Tollgate's own rollouts. Changes made elsewhere (deploys, config edits, Terraform applies, model
  releases) are known only if something reports them to `POST /v1/changes`.

## What was measured

From `bench/results/change-insights-lab-20261202.json`: 300 simulated incidents the ranker never saw (different seeds from
training and validation), with 4 to 12 candidate changes each.

| Method | Cause ranked first | Cause in top 3 |
|---|---|---|
| Trained ranker (LightGBM LambdaRank) | 78.0% | 96.7% |
| Blame the most recent change | 5.7% | 31.3% |
| Blame the change whose own calls moved most (no model) | 58.0% | 87.7% |

The ranker's gain over "most recent change" in the top 3 is 60 to 71 points (95% bootstrap interval on these 300 incidents).
The most recent change does worse than a random pick because the lab forces a harmless change after the culprit in 55% of
incidents. With that switched off, the same test gives the ranker 76.7% first and 95.7% top 3, and the most recent change
12.7% first and 38.0% top 3. Both runs are in the result file. Scoring one incident takes about 0.15 ms in the Python
process, not counting the HTTP call.

An earlier run drew the culprit's age from a narrower range than the other changes, so age alone leaked the answer. It was
fixed (same range for all) and the ranker retrained. The numbers above are after the fix.

The strongest signal is the **difference in differences**: how much the change's own calls moved compared with all other
calls. It is the same idea as the cohort comparison in a rollout.

## Known gaps between the lab and live

- The detector counts rule decisions, not distinct calls (the table holds one row for each rule that looked at a call). Adding
  a rule that allows everything lowers the measured share. The text says "blocked calls" for readability.
- A rollout's percentage is read when the incident is raised, not when the anomaly began. In the lab it is the share live
  during the incident. Deploys and config changes are always 100% live, while the lab gives any kind a rollout percentage.
- The incident worker watches the default tenant only.

## How it works

1. **Detect.** Every minute, for dev, staging and prod, Tollgate counts enforced calls in 5 minute buckets for 3 hours. It
   raises an incident when the blocked share stays above a line for 15 minutes. The line is the older half of the window's
   rate plus the larger of 3 points and 4 standard deviations. Fewer than 30 calls in a bucket counts for nothing.
2. **Collect candidates.** Rollouts that enforce a rule, and changes reported with `POST /v1/changes`, made in the 2 hours
   before the anomaly began. Shadow rollouts are left out, because they block nothing.
3. **Measure each one.** For every candidate, the blocked share of the calls it can touch, before and after, against every
   other call.
4. **Rank.** The numbers go to the ranker (`TG_RANKER_URL`). If it is not set or cannot be reached, a plain rule orders them
   by the same difference, and the incident says so (`rankedBy: "rule"`).
5. **Explain.** Each suspect gets a sentence built from the same numbers the ranker used. No language model writes it, so it
   cannot claim more than the data shows.

An incident resolves when the newest 15 minutes are back under the line.

## Report a change

```
curl -X POST $TG_API/v1/changes -H "Authorization: Bearer $TG_ADMIN_TOKEN" -H "Content-Type: application/json" \
  -d '{"env":"prod","kind":"deploy","label":"support-agent image 2.4","scope":{"agents":["support-"]}}'
```

`kind` is `deploy`, `config`, `terraform` or `model_version`. `scope` says which calls the change can touch: agent name
prefixes, rule keys, or both. Leave it out when the change can touch everything. `changedAt` defaults to now.

## Run the ranker

```
cd services/insights-ranker
python -m tollgate_ranker.rank --out models/ranker --report ../../bench/results/change-insights-lab-YYYYMMDD.json
python -m tollgate_ranker.serve --model models/ranker/ranker.txt --listen 127.0.0.1:8095
```

Then start the API with `TG_RANKER_URL=http://127.0.0.1:8095`. Set `TG_RANKER_TOKEN` on both sides to require a token.
`TG_INSIGHTS=off` turns the detector off. `TG_INSIGHTS_TICK_SECONDS` changes how often it looks (default 60).

## Not done

- No live detection of slow calls or of task success.
- No real incidents. The lab is one simulator written by the same people who wrote the ranker, so the ranker may have
  learned the simulator's habits.
- No agent that writes a brief with a language model. The sentences are templates.
- The console button "Undo that change" is demo only. Rolling back a suspect is a normal `tg rollout rollback`.
- The Go `insights-ingest` stub is unused. Reported changes go straight to the API (`TODO(phase-5b)`: remove or use it).
- The ranker is in Docker Compose (trained during the image build) and the API is pointed at it there. The full Compose
  stack was not brought up with it in this session, only the ranker image was run. Not in the Helm chart yet (`TODO(phase-5b)`).
