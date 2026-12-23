<h1 align="center">Tollgate</h1>

<p align="center"><b>Ship AI agent guardrails the same way you ship code.</b></p>

<p align="center">
Shadow mode on real traffic, staged rollout by agent cohort, automatic rollback. For every rule your AI agents follow.
</p>

<p align="center">
<code>Go</code> · <code>C# / .NET 10</code> · <code>Python</code> · <code>React + TypeScript</code> · <code>PostgreSQL</code> · <code>Kafka API</code> · <code>MCP</code> · <code>Microsoft Entra ID</code> · <code>Microsoft Agent Framework</code> · <code>Docker</code> · <code>Helm</code> · <code>Azure Container Apps</code> · <code>Terraform</code>
</p>

<p align="center"><img src="docs/images/landing.jpg" alt="The Tollgate landing page" width="900"></p>

## The sixty-second version

AI agents call tools. The tools send email, move money, read databases. Every team running agents in production puts a
set of rules in front of those tool calls: allow, deny, redact, require a human. Change the rules and you instantly
change what every agent can do. A rule that is a little too strict silently breaks agents. A rule that is a little too
loose lets damage through.

Every big agent control plane in the market today (Microsoft Agent 365, Kong AI Gateway, Portkey, LiteLLM, Solo.io
agentgateway) enforces policies. None of them treats the policy itself as a release. Progressive-delivery tools
(LaunchDarkly, Statsig, Flagsmith) do roll a change out in steps with automatic rollback, but they don't understand
agent tool calls.

**Tollgate puts the two together**: a control plane for AI agent guardrails that treats every rule change as a
software release. Shadow mode first, staged rollout by agent cohort, statistical gates on blocked-call ratio and added
latency, automatic rollback on the first gate that fails. See [docs/why.md](docs/why.md) for the full market context.

## A tour

The screenshots show the built-in demo. The numbers come from example data so the pages work on a laptop without a
tenant.

### Home: what is rolling out and what needs a look

<img src="docs/images/console-home-v3.png" alt="Console home with decision counts, running rollouts and recent activity" width="900">

### A rollout: how far it has gone, and the checks before each step

<img src="docs/images/console-rollout-v3.png" alt="A rollout on a quarter of agents with its health checks" width="900">

<sub>Example data. Today the real checks cover blocked calls and slower checks. "Wrongly blocked" and "errors" have no data source yet, so they wait.</sub>

### Every change, and how it went

<img src="docs/images/console-rollouts-list-v3.png" alt="Finished rollouts, ten done and two rolled back, each with its check readings" width="900">

<sub>The Checks column sizes one bar per check by how close it came to its limit. A change that went over shows red and reads "over the limit": the controller undid those two before they widened.</sub>

### Rules: every rule is versioned

<img src="docs/images/console-rules-v3.png" alt="List of rules with their live versions and how often they fired" width="900">

### Insights: which change caused the problem

<img src="docs/images/console-insights-v3.png" alt="An incident with its most likely cause ranked at 74 percent" width="900">

## What makes this different

|  | Enforces policies on agent tool calls | Rolls a policy change out in steps with auto-rollback | MCP native | Open source |
|---|:---:|:---:|:---:|:---:|
| **Tollgate** | yes | yes | yes | Apache-2.0 |
| LaunchDarkly, Statsig, Flagsmith | no | yes | no | mixed |
| Microsoft Agent 365 | yes | no | partial | no |
| Kong AI Gateway, Portkey, LiteLLM | yes | no | yes | mixed |
| NeMo Guardrails, Lakera | partial, content only | no | no | mixed |

This table is a summary, not a benchmark. See [docs/why.md](docs/why.md) for sources and a longer comparison.

## Architecture

<img src="docs/diagrams/1-architecture.png" alt="Architecture: people, control plane, gateway next to the agents, and optional scale mode" width="900">

The control plane decides what the rules are. The gateway enforces them next to your agents, and keeps working from
its own copy if the control plane is down.

### One tool call

<img src="docs/diagrams/2-one-tool-call.png" alt="The checks a tool call passes through" width="900">

### Changing a rule safely

<img src="docs/diagrams/3-safe-rollout.png" alt="Rollout steps with automatic rollback and pause" width="900">

[Read the walkthrough](docs/architecture.md).

## Try it

You need Docker and `make`. On Windows use WSL.

```
make up             # start everything
make demo           # load example rules and start the gateway
make demo-rollback  # a bad rule change is caught and undone before it blocks anyone
```

The rollback demo tightens a refund limit from 5000 to 50, lets twelve scripted agents keep working while the new rule
is only watched, catches it on the first step, rolls it back, and lists which calls it would have broken.

A sample run against the current code is captured in [`bench/results/demo-rollback.txt`](bench/results/demo-rollback.txt).

The longer tour is in [`docs/demo.md`](docs/demo.md). Stop everything and delete the data with `make down`.

How long it takes: on the development machine, cold with no images, `make up` took 435 s, `make demo` 47 s and the
rest 22 s, for 504 s in all against a 5 minute goal. Published images would remove most of it. Details in
[`bench/results/quickstart-cold-20261202.json`](bench/results/quickstart-cold-20261202.json).

The secrets in `.env` are random and only for your machine. The setup is for trying Tollgate on one computer, not a
production deployment.

## With Microsoft tools

<img src="docs/images/login-v2.png" alt="Sign-in page with Continue with Microsoft" width="900">

- [An agent built with Microsoft Agent Framework](examples/agent-framework), calling tools through the gateway over
  MCP with a free local model. A captured run against the Docker stack is in
  [`bench/results/agent-framework.txt`](bench/results/agent-framework.txt): a $9000 refund is blocked as PERMISSION_DENIED.
- [Microsoft Entra ID sign-in](docs/entra-id.md) for the console (OAuth 2.0 authorization code with PKCE in the
  browser) and the API (JWT validation in C#/.NET), with Viewer, Editor, Approver and Admin roles.
- [Terraform for Azure Container Apps and PostgreSQL](deploy/terraform), validated. No resources are applied.

## Status and limits

Tollgate runs locally with Docker. It is not hosted and has no production users.

- The Azure Terraform is validated, not applied. The Helm chart is render-checked, not installed on a cluster.
- Entra ID sign-in is implemented with tokens verified in the test suite, not against a real tenant.
- The injection classifier is trained on synthetic data, and cause ranking is measured on simulated incidents.
  See [docs/classifier.md](docs/classifier.md) and [docs/change-insights.md](docs/change-insights.md).
- When only a few agents are affected, the rollout judge often cannot decide and pauses. See [docs/judge.md](docs/judge.md).

## Measured

One run on one Windows machine, with every service on it: 10,000 SDK clients, each verifying the signature, all picked
up a newly published rule bundle within 226 ms, with no lost updates. It is not a benchmark of a real deployment.
Details are in [`bench/results/`](bench/results/). 100,000 connections is a design goal, not a result.

## Layout

| Path | What |
|---|---|
| `services/` | `policy-api` (C#); `compiler`, `relay`, `gateway`, `evaluator`, `toolbox` (Go); stubs for the rest |
| `sdks/go/` | Go SDK. `sdks/dotnet` reads feature flags from signed bundles. `sdks/python` is a stub |
| `cli/` | The `tg` command |
| `proto/` | `tollgate.v1` gRPC definitions (stubs until the services move to gRPC) |
| `web/` | The console and website (Vite, React). Demo pages use example data; the console can use the real API |
| `deploy/` | Docker Compose, Dockerfiles. Helm chart, Argo CD files and Azure Terraform |
| `examples/` | Example rules, a scripted agent, and a Microsoft Agent Framework agent |
| `e2e/` | The whole stack as real processes, plus the many-client propagation test |
| `bench/results/` | Measurements, each with the machine and the limits of the run |
| `docs/` | [Why this exists](docs/why.md), [Microsoft tools](docs/microsoft.md), [resume bullets](docs/resume-bullets.md), [concepts](docs/concepts.md), [policy reference](docs/policy-reference.md), [gateway](docs/gateway.md), [Go SDK](docs/sdk-go.md), [.NET SDK](docs/sdk-dotnet.md), [flags over HTTP](docs/ofrep.md), the [sixty second advert](docs/promo.md), the [narrated walkthrough](docs/video-script.md), and one decision record per design choice in [`adr/`](docs/adr/) |

## Develop

```
make doctor   # check your tools
make up       # the database tests need the compose Postgres
make lint
make test     # unit, component and conformance tests
make e2e-lite # the whole stack as real processes
cd web && npm i && npm run dev
```

Needs Docker, Go 1.26 or newer, the .NET 10 SDK, Python 3.11 or newer with `pip install -r requirements-dev.txt`,
Node 20 or newer, `buf` and `make`.

## License

Apache-2.0 for the core. The files in `web/src/components/reactbits/` are React Bits components and keep their own
license headers. They are not part of the Apache core.
