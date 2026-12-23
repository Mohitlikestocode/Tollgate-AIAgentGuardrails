# The walkthrough: narration script

The visuals are [`web/public/promo/tollgate-walkthrough.html`](../web/public/promo/tollgate-walkthrough.html). This page
is what to say over them.

It is cut into ten chapters that each play on their own, so a line can be re-recorded without redoing the take. Record
one chapter, check it, move on. Total screen time is 7 minutes 20 seconds.

Read it at a normal speaking pace, around 150 words a minute. Each chapter is timed to its own narration, so the
visuals arrive as you say the words rather than all at once at the start. Every chapter has a few seconds of tail after
its last beat, so there is room to finish a sentence without being cut off.

## How to record

With the site running (`cd web && npm run dev`), open:

```
http://localhost:5173/promo/tollgate-walkthrough.html
```

| Key | Does |
|---|---|
| `←` `→` | Previous or next chapter |
| `R` | Replay the chapter from the top |
| `A` | Play the whole thing straight through |
| `Space` | Pause and resume |
| `F` | Full screen |
| `H` | Hide the chapter rail and the key hints, for recording |

Press `F` then `H`, pick the chapter, then `R` when you are ready to speak. The page holds the last frame at the end of
a chapter, so there is no rush to stop the recorder. The address bar keeps the chapter number, so `#4` opens the
architecture chapter directly. `hold(seconds)` on the console parks a chapter mid-beat if you want to frame a still.

The stage is a fixed 1920x1080 that scales to the window, so recording a 1080p display is a pixel exact capture.

---

## 0. Cold open (27s)

> A support agent is about to issue a refund. Four thousand eight hundred.
>
> Before that call leaves the building, something decides whether it is allowed. Today it is, because a rule says
> refunds up to five thousand are fine.
>
> Change that five thousand to fifty, and every refund in the company stops. One line, in one file, reaching every
> agent at once.

## 1. The problem (39s)

> Agents stopped being things that answer questions. They act. They send email, issue refunds, read customer
> records, and increasingly they write to production.
>
> A rule sits in front of every one of those. And those rules change constantly, because the attacks change and the
> business changes.
>
> Two ways to get it wrong. Too loose, and harm gets through. Too strict, and every agent breaks in the same second,
> because the rule went everywhere at once.
>
> And when it breaks, nobody can tell you which of last week's twelve changes did it.

## 2. The idea (33s)

> The idea is deliberately not a clever one. Ship a guardrail the way you already ship code.
>
> Run the new rule beside the old one first, on real traffic, deciding nothing. Then widen it: one percent, five,
> twenty five, everyone. Check real numbers before each step. Undo it automatically when a check goes over.
>
> None of this is new. It is what progressive delivery has done for application code for a decade. Agent guardrails
> never got it.

## 3. How you use it (44s)

> A rule is a file. That is the whole interface.
>
> This one says agents in the support group may call refund, when the amount is five thousand or less. The permission
> logic is Cedar, the same language AWS uses for Verified Permissions, so that part has a specification and a test
> suite behind it.
>
> The rollout block is the interesting half. It says how this change is allowed to reach agents, and the limit it has
> to stay inside.
>
> Apply it, start the rollout. In this run, the status comes back rolled back: sixty of ninety six calls would have
> been decided differently.

## 4. System design (69s)

> Two paths through this system, and only one is ever in your way.
>
> The control plane runs when a rule changes. Policy-api, in C sharp, owns the rules and the audit log. The compiler,
> in Go, checks the change and signs it. The relay pushes the signed bundle out.
>
> The data plane runs on every tool call. Your agent talks to the gateway instead of the tool.
>
> Here is the part that matters. The relay pushes one bundle, once. The gateway already holds the rules in memory,
> signature verified. So deciding a call is a local check, not a round trip to us. If the whole control plane goes
> down, every agent keeps being checked.
>
> The gateway reports what it decided, without the contents. The canary judge answers one question: is the new rule
> worse? The controller acts on that, and the loop closes.
>
> It is also why this is cheap. Server cost follows how often you change a rule, not how many calls your agents make.

## 5. The decision (54s)

> Something has to decide the word "worse", and that is statistics, not opinion.
>
> Before every step, four readings, each with a limit from the rule file. One going over is enough to undo the change.
>
> The hard part is not the reading. It is that you take it over and over as data arrives. Test at ninety five percent
> confidence forty times running, and you will cry wolf.
>
> In two thousand simulated steps where the rule sat exactly on its limit and was allowed, naive checking undid the
> rollout fifteen percent of the time. The judge, one percent.
>
> And where it is weak, it says so. When blocking comes from a tenth of the agents, the judge often cannot decide at
> all. It reports that instead of guessing.

## 6. The models (69s)

> Two places a model earns its keep.
>
> On the hot path: reading what a tool hands back, before the agent sees it, and scoring how hard that text is trying
> to give the agent orders. It caught just under seventy four percent of attacks in the one family it had never been
> trained on.
>
> I want to be straight about that. It was trained on text I wrote myself. Not real attacks, not a public benchmark.
> It is one layer beside the permission rules, never on its own.
>
> The second runs after something breaks. It gathers every change from the two hours before and ranks them by how
> likely each is the cause. Real cause first, seventy eight percent of the time, against six percent for blaming the
> newest change. Three hundred incidents from a lab, where I know the answer because I planted it.
>
> And when that classifier is retrained, the new model goes out as a normal Tollgate rollout. Same gates, same
> automatic undo.

## 7. Proof (41s)

> Everything so far is a claim. This is the run.
>
> The refund rule allows five thousand. Somebody tightens it to fifty by mistake and rolls it out. Twelve agents carry
> on making ordinary refunds.
>
> Ninety six calls. Sixty of them the new rule would have blocked. Zero actually blocked, because it was still only
> watching.
>
> Nobody touched anything. The controller saw sixty two and a half points more blocking than before, against a limit
> of five, and put the old rule back. Three seconds.
>
> Caught while watching, undone on its own, nobody paged. One command to reproduce.

## 8. Where it stands (54s)

> Last thing, and it is the part most demos skip.
>
> Proven on real processes: the rollback you just watched, the whole stack from docker compose, and a Microsoft Agent
> Framework agent running through the gateway.
>
> Measured, but in a lab: ten thousand clients picking up a rule in two hundred and twenty six milliseconds. Twenty
> four thousand connections on one relay. Both models.
>
> And still only a goal: a hundred thousand connections, which I have never run. A five minute quickstart that takes
> five hundred and four seconds cold. Anything on Azure, where the Terraform has never been applied.
>
> Every number comes out of a results directory, written by a command you can run. A system you cannot see the edges
> of is a system nobody should trust.

## 9. End card (10s)

> Open source, Apache 2.0, and it comes up with docker compose. Link is on screen. Thanks for watching.

---

## Notes on delivery

- The numbers are the spine. Say them slowly and let them land: **60 of 96**, **226 milliseconds**, **15.1 against 1.1**,
  **three seconds**.
- Chapter 8 is the one that separates this from a demo. Do not rush the third column.
- If you want a shorter cut, chapters 0, 2, 4, 7 and 9 stand alone as a two minute version.
- There is also a sixty second advert with no narration at all: see [promo.md](promo.md).
