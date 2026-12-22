# LinkedIn post, Tollgate

Draft for when the project goes up on your profile. Short version first (fits above the fold), long version after.
Numbers come from `bench/results/`.

Repository: https://github.com/Mohitlikestocode/Tollgate-AIAgentGuardrails

## Short (fits above the fold)

AI agents now send emails, move money and query databases. Every team puts a set of rules in front of those tool
calls. Change a rule and you change what every agent can do instantly. Too strict, agents silently break. Too loose,
damage gets through.

Every big AI agent control plane today (Microsoft Agent 365, Kong AI Gateway, Portkey, LiteLLM) enforces policies.
None of them roll a policy change out safely. Feature flag tools (LaunchDarkly, Statsig) do that for software, but
they don't understand agent tool calls.

I built Tollgate to put the two together: a control plane for AI agent guardrails that treats every rule change like
a deploy. Shadow mode first, staged rollout, automatic rollback.

Open source, Apache-2.0: https://github.com/Mohitlikestocode/Tollgate-AIAgentGuardrails

## Long

AI agents now send emails, move money and query databases. Every team running agents in production puts a set of
rules in front of those tool calls: allow, deny, redact, require a human, hold for approval. Change the rules and
you instantly change what every agent is allowed to do. A rule that is a little too strict silently breaks agents.
A rule that is a little too loose lets damage through. Today there is no safe way to change a rule.

I built Tollgate to roll out those rule changes the same way we roll out code.

What is in the box:

* **C# on .NET 10** control plane (policy-api, rollout controller) with **Microsoft Entra ID** sign-in on both the API
  (JWT) and the console (OAuth 2.0 with PKCE).
* **Go** data plane: a gateway that enforces rules next to the agents, with a local copy so it keeps working if the
  control plane is down.
* **MCP** server, so any Microsoft Agent Framework / Copilot / custom agent can go through it by changing one URL.
  There is a sample Microsoft Agent Framework agent in `examples/agent-framework`.
* A **prompt-injection classifier** trained in Python, exported to **ONNX** and served from Go.
* **Kafka** API event bus (Redpanda), **PostgreSQL** for policy state, **ClickHouse** for history, **Valkey** as the
  key cache.
* Packaged with **Docker Compose** for one machine and **Helm** for Kubernetes; **Argo CD** for GitOps; **Terraform**
  for **Azure Container Apps** and PostgreSQL (validated, not applied, because the project has no budget).
* **React + TypeScript** console.

What is unique about it:

Every big AI agent control plane (Microsoft Agent 365, Kong AI Gateway, Portkey, LiteLLM, Solo.io agentgateway)
enforces policies and logs decisions. Nothing I could find treats the policy itself as a release. Progressive-delivery
tools (LaunchDarkly, Statsig, Flagsmith) do roll a change out with automatic rollback, but they don't understand
agent tool calls. Tollgate sits where the two overlap.

Proof it works:

The included demo tightens a refund limit from 5000 to 50, lets twelve scripted agents keep working while the new
rule is only watched, catches it on the first step and rolls it back before it blocks a single real request. The
captured transcript is in `bench/results/demo-rollback.txt`.

Measured on one machine: 10,000 SDK clients, each verifying the signature, all picked up a newly published rule
bundle within 226 ms. One run, one machine, details in `bench/results/`.

Honest limits are called out in the README. Azure Terraform is validated, not applied. The classifier is trained on
synthetic data. The code is open source under Apache-2.0.

I would love feedback, especially from people working on agent platforms, developer tools or trustworthy AI at
Microsoft.

Repository: https://github.com/Mohitlikestocode/Tollgate-AIAgentGuardrails

## Image to attach

Use `docs/images/landing.jpg`. The first impression should be the landing page.

## Suggested tags

Pick two or three. More than that reads as spam. Verify each account before tagging.

* People on the Microsoft Agent Framework team
* People on Semantic Kernel
* People on Microsoft AI, Azure AI or Microsoft for Startups
* People on the Model Context Protocol team (MCP is the agent-to-tool protocol Tollgate speaks)

## What to say when someone asks what you learned

* How to design a release flow that is statistically honest (bootstrap confidence intervals on a ratio).
* How to run a control plane in C# alongside a Go data plane without coupling them.
* How to ship a Kubernetes application end-to-end: images, Helm, Argo CD, autoscaling with KEDA.
* How to export a Python-trained model to ONNX and serve it from a Go service.
* How to make a product feel honest about what it has and what it does not.
