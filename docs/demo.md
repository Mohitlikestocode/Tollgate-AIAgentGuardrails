# The rollback demo

One command shows what Tollgate is for: a rule change that would break ordinary work is caught while it is only watched,
and is undone without anyone being blocked.

```
make up              # the services
make demo            # example rules, an SDK key, the gateway
make demo-rollback   # the story below
```

Without `make`, the last step is `sh scripts/demo-rollback.sh` from the repository root. Go is not required: without it
the two scripts run the tools in containers.

## What happens

1. The refund rule in `support/prod` is set to "up to 5000" and enforced.
2. A new version says "up to 50". It is rolled out, and the first step is **shadow**: the new rule checks every call,
   but only the old rule can block.
3. Twelve scripted agents make 96 ordinary refunds. There is no model. All of them succeed.
4. The controller asks the statistical judge about the watched decisions. The new version blocks far more than the
   rule's gate allows (`block_rate_delta`, at most 0.05), so the rollout is rolled back.
5. `tg rollout impact <id>` lists which agents and tools would have been treated differently, and how often.

You can run it again. It leaves the limit at 5000.

## Sample output

From one run on a laptop. The agents' names and amounts are made up by the demo.

```
3. 12 agents go on making ordinary refunds (96 calls).
   Calls actually blocked: 0

4. Nobody touches anything. The controller checks the watched decisions.
   The controller rolled the change back, and wrote down why:
   "At step shadow: 62.5 percentage points more calls would have been blocked than before, over the limit of 5
   percentage points (96 calls on the new version, 96 on the old). While it was only watched, it decided 60 of 96
   calls differently (60 newly blocked)."

5. What the change would have broken:
96 calls checked by both versions, 60 decided differently: 60 newly blocked, 0 newly allowed, 0 other.
       8  support-bot-11  crm.refund  allowed -> blocked
       ...
```

## Saying which calls a change affects

```
tg rollout impact <id>
```

The console shows the same totals on a rollout, on the Disagreements tab. It counts calls that **both** versions checked,
which happens while the new one is only watched: in the shadow step, or while the rollout is paused. In the percent
steps each agent gets one version or the other, and there is nothing to pair. Counting stops when the rollout finishes. The counts are for the one rule being changed: another rule may already block a call that this one newly denies.

## Limits

- It leaves `refund-limit` enforced at 5000, and adds 5000 again as the newest version. The longer tour in the README
  starts with every rule watched only, so do the tour first, or expect its 9000 refund to be blocked already.
- It rolls back any rollout of `refund-limit` that is still running. Use it on a demo stack only.
- The agents and their amounts are made up, chosen so the mistake is obvious. This shows that the parts work together.
  It says nothing about how fast a subtle mistake would be found.
- With little traffic the judge cannot decide, and the rollout waits instead of passing. The totals and the list still
  help, because you can read the individual calls.
