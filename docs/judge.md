# How good is the judge?

The canary judge decides whether a new rule version blocks too much. This page says what was measured, and what the
measurement does not show. Numbers come from [`bench/results/judge-calibration.json`](../bench/results/judge-calibration.json).
To run it again:

```
TG_WRITE_BENCH=1 go test ./services/canary-judge -run WriteCalibration
```

## Setup

A simulation of one rollout step with **made-up traffic**. The gate allows the new version to block at most 2 points
more than the old one, which blocks 2% of calls. Each side gets 250 new calls between two looks, for at most 40 looks,
from 100 agents. Each case ran 2,000 times. "Naive" means testing at 95% confidence at every look and ignoring that you
have looked before, which is what an alert on a dashboard does.

## When every call is alike

| New version really blocks | Naive rolled back | Judge rolled back | Judge: median new calls to roll back |
|---|---|---|---|
| the same as before | 0% | 0% | |
| exactly 2 points more (on the limit, so allowed) | 15.1% | 1.1% | |
| 5 points more | 100% | 100% | 750 |
| 10 points more | 100% | 100% | 250 |

The judge stays inside its promise of at most 5% false rollbacks over all looks. Naive checking does not. The price is
that the judge needs more calls for a change that is only somewhat over its limit.

## When only a few agents are affected

Here all blocking comes from about a tenth of the agents, chosen by chance.

| New version really blocks | Naive rolled back | Judge rolled back | Judge: still undecided after 10,000 calls |
|---|---|---|---|
| the same as before | 0.6% | 0% | 70% |
| exactly 2 points more | 39% | 0.5% | 97% |
| 5 points more | 89% | 5.7% | 94% |
| 10 points more | 97% | 19% | 81% |

This is the weak spot. The judge knows that calls from one agent are alike, so it treats the result as coming from a
handful of affected agents, not from thousands of calls. It then usually cannot decide, even when the change is far
over its limit. It is safe in one way: a change that is over its limit passed in at most 0.35% of runs in any case
above. But the rollout waits, is paused after 24 hours, and a person has to look. `tg rollout impact <id>` is what that
person should read.

One idea was tried and dropped: judging a watched step on the calls both versions checked. It halved the calls needed in
the first table's 5 point case, and helped little here, because the doubt is about which agents are affected.

## What this does not show

Real traffic is not like this. How many agents there are, how unlike they are and how calls arrive all change the
numbers. The latency gate was not simulated.
