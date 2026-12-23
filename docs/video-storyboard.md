# Tollgate video storyboard

For the sixty second version, which is already built and plays itself, see
[promo.md](promo.md). This page is the plan for the longer walkthrough.

Target length: 4 to 5 minutes, you narrate. Record the screens first, then lay the animation and your voice over them.
Every number here comes from `bench/results/`. Say "on one machine, one run" each time you use one.

## Before you record

- Run the site with `npm run build && npm run preview` in `web/`. Open `/#nointro` to skip the beam intro, or leave it for the opening shot.
- Mock console: `/demo`. Real console: `make up`, then sign in with the admin token.
- Screens at 1920x1080, browser zoom 100%, dark console theme for the console scenes, no bookmarks bar.
- Reduced motion must be off, or the cards will not animate.

## Scenes

| # | Time | On screen | You say (plain words) | Animation idea |
|---|---|---|---|---|
| 1 | 0:00 | Landing hero with the laser beam, then the rollout card playing | AI agents now send email and move money. Rules sit in front of every tool call. Change one rule and you change what every agent can do, instantly. | Beam draws in, title lands, percent counter climbs |
| 2 | 0:25 | Landing "problem" cards | A rule can look fine in review and still block half your customers. There is no try it on a few first. | Three cards slide in, one red alert |
| 3 | 0:50 | Hero card: press **Break it** | So Tollgate treats a rule change like a deploy. Test quietly, widen in steps, undo by itself. Watch: the check fails and the old rule comes back. Nobody was paged. | Phone number turns to dots, meter turns orange, rail resets |
| 4 | 1:20 | Architecture section, tabs 1, 2, 3 | A rule goes out through policy-api, the compiler signs it, the relay pushes it. A tool call goes through the gateway. Results come back to the controller, and the judge says if the new rule is worse. | Dashed packets travel the lit path |
| 5 | 2:00 | Terminal: `make demo && make demo-rollback` output (`bench/results/demo-rollback.txt`) | Real run: a refund limit goes from 5000 to 50. Twelve scripted agents keep working while it is only watched. It is caught on the first step and rolled back before it blocks a real request. | Type the transcript live, highlight the rollback line |
| 6 | 2:40 | Console: Rollouts, then one rollout, then Insights | Each step has checks you set: wrongly blocked, extra blocks, slowdown, errors. If something still goes wrong, Change Insights ranks which change did it. | Zoom on the dot field, meters, suspect list |
| 7 | 3:20 | Landing "Cheap to run" section | Checks run next to the agent, cheap checks first, changes are pushed. 10,000 clients picked up a rule in 226 ms or less on one machine. A 25,000 connection run opened 24,287. What I have not measured yet: cost per million checks. | Bars grow, three numbers count up |
| 8 | 3:50 | Landing "Open source" and the GitHub page | C#, Go and Python, Postgres, Redpanda, ClickHouse, Helm. Apache 2.0. The limits are written in the README. | Tech logos fade in, star button pulse |
| 9 | 4:20 | End card: logo, repo address | Try `docker compose up`. Feedback welcome from anyone building agent platforms. | Beam, repo URL, fade |

## Honest limits to say out loud (builds trust)

- The classifier is trained on synthetic data. The ranker is tested on simulated incidents.
- Azure Terraform is validated, not applied.
- 100,000 connections is a design goal. The biggest run so far is 25,000 attempts on one machine.
- The quickstart took 504 seconds cold against a 5 minute goal (update this line if you fix it).

## Assets already in the repo

- `docs/diagrams/1-architecture.png`, `2-one-tool-call.png`, `3-safe-rollout.png` (and `.svg`)
- `docs/images/` console screenshots and `landing.jpg`
- `web/public/og.png` (link preview card)
- `bench/results/demo-rollback.txt` (the rollback transcript to show in scene 5)
