# Why Tollgate

A one-page explanation of what this project does and why it fills a real gap in a market that is forming now.

## The problem in one paragraph

AI agents call tools. The tools send email, move money, read databases. Every team running agents in production puts a
set of rules in front of those tool calls: allow, deny, redact, require a human, hold for approval. Change the rules
and you instantly change what every agent is allowed to do. A rule that is a little too strict silently breaks agents.
A rule that is a little too loose lets damage through. There is no safe way to change a rule today. You just push it
and watch what happens.

## The gap in one sentence

Every AI agent control plane in the market today enforces policies. None of them treats the policy itself as a
release, with a shadow period, a staged rollout and an automatic rollback.

## The two halves of what exists

Two product categories already own two halves of this problem.

### AI agent control planes (policy enforcement)

Microsoft Agent 365, Kong AI Gateway, Portkey (now part of Palo Alto Networks as Prisma AIRS), LiteLLM, Solo.io
agentgateway, and the gateway Snowflake picked up when it bought Natoma. These sit between agents and tools, enforce
allow and deny rules, log decisions, apply rate limits and sometimes redact sensitive data. When you change a rule, it
takes effect immediately on every agent.

### Progressive delivery (safe releases)

LaunchDarkly, Statsig, Flagsmith, GrowthBook, Optimizely. They roll a change out to 1%, then 5%, 25%, 100%, watch a
set of guardrail metrics, and roll it back automatically if those metrics breach. LaunchDarkly even calls this
"guarded releases". None of these products enforces agent tool calls or understands what a policy decision is.

## What Tollgate adds

A control plane for AI agent policies that treats every policy change as a release.

* **Shadow mode.** The new rule checks every call but only the old rule can deny. You see exactly which calls the new
  rule would decide differently before it affects anyone.
* **Staged rollout.** 1% of agents, then 5%, 25%, 100%. The split is by stable hash, not by call, so an agent either
  stays on the old rule or on the new one.
* **Statistical gates.** A bootstrap confidence interval on the ratio of blocked calls, the latency added by the
  check, and the share of calls the old and new rules disagree on. Each gate has a limit you set when you write the
  rule.
* **Automatic rollback.** On the first step where any gate fails, the old rule goes back out everywhere. Nobody has to
  wake up.
* **Impact report.** Before a rule is switched on anywhere, you can see which calls it would decide differently, by
  agent and by tool, with the old and new decisions side by side.

## The one-line pitch

Tollgate is LaunchDarkly for AI agent guardrails.

## Why this is relevant to Microsoft

Microsoft Agent 365 became generally available on 1 May 2026 and is Microsoft's control plane for the agents built in
Copilot Studio and served through Microsoft 365. It does discovery, observability and policy enforcement. It does not
roll policy changes out progressively. Tollgate shows what that layer would look like.

The example agent in [`examples/agent-framework`](../examples/agent-framework) is built with Microsoft Agent Framework
and talks to its tools through the Tollgate gateway over MCP. The console signs in with Microsoft Entra ID through
OAuth 2.0 authorization code with PKCE ([`web/src/lib/msal.ts`](../web/src/lib/msal.ts) and
[`docs/entra-id.md`](entra-id.md)). The API verifies the same tokens in C# and maps the roles to Viewer, Editor,
Approver and Admin. Deployment is a Terraform module for Azure Container Apps and PostgreSQL
([`deploy/terraform`](../deploy/terraform), validated only; nothing is applied). The core is open source under
Apache-2.0 and the front-end components under React Bits keep their original licence.

## Who this is not

* It is not a model gateway. It does not route between OpenAI, Anthropic and local models. That is Portkey or
  LiteLLM's job.
* It is not a prompt-injection firewall on its own. The classifier is one of the rules you can plug in, not the whole
  product. That is NeMo Guardrails or Lakera's job.
* It is not an observability platform. It writes its decisions to Kafka so something like Datadog, Arize or Weights &
  Biases can read them.
* It is not Microsoft Agent 365. It is the release layer you would add on top.

## What would convince a sceptic

* Watch the [rollback demo](demo.md). A rule change that would have blocked 60 of 96 ordinary refund calls is caught
  while it is only watched, and is undone without any human acting.
* Read [docs/architecture.md](architecture.md) and the three diagrams in [docs/diagrams](diagrams) to see where every
  piece sits.
* Read the [ADRs in docs/adr](adr) to see the trade-offs that were considered and the ones that were deferred.

## Where this is going

Short term: hosted demo with real sign-in, OpenTelemetry on every path, the `wrongly_blocked` gate wired to a feedback
signal rather than labelled data.

Medium term: policy packs you can subscribe to (a prompt-injection pack, a financial-services pack), the console's
Microsoft Teams integration so that an approval shows up in the Teams app a team already uses, and a hosted tenant on
Azure Container Apps.
