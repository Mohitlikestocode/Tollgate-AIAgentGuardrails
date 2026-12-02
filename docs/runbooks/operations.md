# Runbook: when something goes wrong

Short steps for the problems this project knows about. Each one says what you see, what to check, and what to do. None of
this has been tested on a real production system. It was written from how the code behaves and from the tests.

## A rollout is paused and nobody paused it

**See:** `tg rollout list` shows `paused`. The event log says "Paused automatically".
**Cause:** the step had too few calls to judge for `TG_CONTROLLER_STALL_HOURS` (default 24). "Not enough data" never counts as a pass.
**Check:** do agents actually use this rule? `tg tail -project P -env prod` should show decisions for it.
**Do:** if traffic is real, lower `minSamplesPerStep` in the policy or wait, then `tg rollout resume ID`. If the rule is wrong, `tg rollout rollback ID`.

## A rollout was rolled back by a gate

**See:** status `rolled_back`, event `gate_failed` with the numbers in plain words.
**Do:** nothing is needed to stay safe, the old version is already live again. Read the message, fix the rule, publish a new version, start a new rollout. Do not reuse the same version.

## The relay is not accepting decisions (202 missing)

**Lite mode:** check Postgres first (`docker compose ps`). The relay writes decisions straight to it.
**Scale mode:** the relay answers 202 only after the queue has the batch on every in-sync replica. Check Redpanda is healthy. Gateways keep working and keep their last good bundle while the relay is down. Decisions that cannot be sent are dropped after the gateway's buffer fills, so a long outage loses decisions.

## Decisions are late or missing in the console (Scale mode)

**Check:** the `decision-sink` logs and its metrics on port 8085 (queue lag, failed batches).
**Cause:** a store is down. The sink retries and commits the queue offset only after every writer took the batch, so nothing is skipped. It catches up when the store returns.
**Note:** after a crash a batch can repeat. ClickHouse keeps one row for each queue message, Postgres may hold a few repeats.

## Rollouts stop moving, with no pause

**Check:** `TG_JUDGE_URL` is set on policy-api and the judge answers `/healthz`. Without it a rule with gates only waits.
**Check:** only one policy-api process leads the controller (Postgres advisory lock). Another process holding it is normal.

## A classifier rule blocks too much (or nothing)

**See:** many `injection_suspected` denials, or none.
**Check:** `TG_CLASSIFIER_URL` is set on the gateway. If the service is unreachable the rule follows its `failureMode`: `closed` denies everything it covers, `open` allows it. The shipped example is `open`.
**Do:** put the rule back to shadow, or roll back to the previous model version. The service keeps old versions, and a rule names the exact version it wants. Remember the false positive rate on real traffic is not known (see `classifier.md`).

## An incident is open

**See:** the console shows an incident, or `GET /v1/incidents?env=prod`.
**Read it as a lead, not a verdict.** The ranker was only measured on a simulated lab. Look at the top suspects and their numbers. If the top suspect is a rollout, `tg rollout rollback ID` is the fast, safe move. If it is a reported deploy or config change, undoing that is up to whoever owns it.
**Note:** if `rankedBy` says `rule`, the trained ranker was not used. Check `TG_RANKER_URL`.
**It closes by itself** when the blocked share is back under the line for 15 minutes.

## No incident appeared although something was wrong

The detector only watches the blocked share of enforced decisions, in 5 minute buckets, and needs 15 minutes above the line and at least 30 decisions per bucket. Slow calls, errors and task success are not watched. Changes made outside Tollgate are not suspects unless reported to `POST /v1/changes`.

## Rotating secrets

Change the value in `.env`, then `docker compose up -d` so the services read it. `TG_ADMIN_TOKEN` and the service tokens take effect at once. An SDK key is revoked with `tg keys revoke`, and a relay may still accept it for up to 30 seconds (the key cache time). The compiler's signing key is a different matter: a new key means every SDK must be given the new public key, because SDKs pin it. Plan that as a release.
