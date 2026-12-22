# LinkedIn post, Tollgate

Draft for when the project goes up on your profile. Short version first, long version after. The short one is what
LinkedIn shows before the "see more" fold. Numbers in the long version come from `bench/results/`.

Repository: https://github.com/Mohitlikestocode/Tollgate-AIAgentGuardrails

## Short (fits above the fold)

AI agents now send emails, move money and query databases. The thing standing between them and the damage they could
do is a set of rules. A rule change that is a little too strict silently breaks agents. One that is too loose lets
things through.

I built Tollgate to roll out those rule changes the same way we roll out code: watched quietly first, widened in
steps, undone automatically if it does harm.

Open source, Apache-2.0: https://github.com/Mohitlikestocode/Tollgate-AIAgentGuardrails

## Long

AI agents now send emails, move money and query databases. The thing standing between them and the damage they could
do is a set of rules. A rule change that is a little too strict silently breaks agents. One that is too loose lets
things through.

So I built Tollgate. It sits between your agents and their tools, speaks MCP (so an agent only changes one URL), and
treats a rule change like a software release:

* Shadow mode: the new rule is only watched, never enforced.
* Staged rollout: 1%, then 5%, 25%, 100% of agents. A canary judge runs a bootstrap confidence interval against the
  limits you set.
* Automatic rollback: on the first step where the check fails, the old rule goes back out everywhere.
* Change Insights: when the blocked share jumps, a LightGBM ranker scores which recent change is most likely to
  blame.

What is in the box:
* Control plane in **C# on .NET 10** (policy-api, rollout controller).
* Data plane in **Go**: a gateway that enforces rules next to the agents, with a local copy so it keeps working if
  the control plane is down.
* An **MCP** server so any Microsoft Agent Framework / Copilot / custom agent can go through it by changing one URL.
* A **prompt-injection classifier** trained in Python, exported to **ONNX** and served from Go.
* **Kafka**-API event bus (Redpanda), **PostgreSQL** for policy state, **ClickHouse** for history, **Valkey** as the
  key cache.
* **Microsoft Entra ID** sign-in for the console (PKCE in the browser) and the API (JWT in C#/.NET), with Viewer,
  Editor, Approver and Admin roles.
* Packaged with **Docker Compose** for one machine and **Helm** for Kubernetes; **Argo CD** for GitOps; **Terraform**
  for Azure Container Apps and PostgreSQL (validated, not applied — I didn't want to pay).
* React + TypeScript console.

It runs end-to-end locally. The included demo tightens a refund limit from 5000 to 50, lets scripted agents keep
working while the new rule is watched, catches it on the 5% step and rolls it back before it blocks a single real
request.

Measured on one machine (details in the repo): 10,000 SDK clients, each verifying the signature, all picked up a
newly published rule bundle within 226 ms.

Honest limits are called out in the README. The code is open source under Apache-2.0.

I would love feedback, especially from people working on agent platforms, developer tools, or trustworthy AI at
Microsoft.

Repository: https://github.com/Mohitlikestocode/Tollgate-AIAgentGuardrails

## Suggested tags

Some people and teams it might be useful to mention (verify each account before tagging — these are areas, not
endorsements):

* Microsoft AI, Azure AI, Microsoft for Startups
* People on the Microsoft Agent Framework team (search "Microsoft Agent Framework")
* People on Semantic Kernel (search "Semantic Kernel")
* People on the Model Context Protocol team at Anthropic (MCP is the agent-to-tool protocol Tollgate speaks)

Pick two or three. Do not tag more than that: it comes across as spam.

## Image to attach

Use `docs/images/landing.jpg`. The first impression should be the landing page, not a screenshot of a diagram.

## What to say when someone asks what you learned

* How to design a release flow that is statistically honest (bootstrap confidence intervals over a ratio).
* How to run a control plane in C# alongside a Go data plane without coupling them.
* How to ship a Kubernetes application end-to-end: images, Helm, Argo CD, autoscaling with KEDA.
* How to export a Python-trained model to ONNX and serve it from a Go service.
* How to make a product feel honest about what it has and does not have.
