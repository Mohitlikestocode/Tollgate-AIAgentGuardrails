<h1 align="center">Tollgate</h1>

<p align="center"><b>Guardrails and safe releases for AI agents</b></p>

<p align="center">
See which agent calls a rule change would break, roll it out in stages, and undo it automatically.
</p>

<p align="center">
<code>Go</code> · <code>C# / .NET 10</code> · <code>Python</code> · <code>React + TypeScript</code> · <code>PostgreSQL</code> · <code>Kafka API</code> · <code>MCP</code> · <code>Microsoft Entra ID</code> · <code>Docker</code> · <code>Helm</code> · <code>Terraform</code>
</p>

<p align="center"><img src="docs/images/landing.jpg" alt="The Tollgate landing page" width="900"></p>

## The problem

AI agents now send emails, move money and query databases. Teams protect them with rules. But a rule change that is a
little too strict silently breaks agents, and one that is too loose lets damage through.

**Tollgate sits between your agents and their tools** (it speaks MCP, so an agent only changes one URL), and it treats a
rule change like a software release: watched first, rolled out in steps, and undone if it does harm.

## What you get

| | |
|---|---|
| **Guardrails** | Tool permissions (Cedar), budgets, redaction of personal data and secrets, prompt injection screening |
| **Safe releases** | Watch only, then staged rollout, statistical checks and automatic rollback |
| **Impact report** | Which calls a change would decide differently, before it blocks anyone |
| **Cause ranking** | When blocking jumps, ranks which recent change most likely caused it |
| **Identity** | Viewer, editor, approver and admin roles with Microsoft Entra ID (OpenID Connect) |

## A tour

The screenshots show the built-in demo, which runs on example data.

### Home: what is rolling out and what needs a look

<img src="docs/images/console-home-v2.png" alt="Console home with decision counts, running rollouts and recent activity" width="900">

### A rollout: how far it has gone, and the checks before each step

<img src="docs/images/console-rollout-v2.png" alt="A rollout on a quarter of agents with its health checks" width="900">

<sub>Example data. Today the real checks cover blocked calls and slower checks. "Wrongly blocked" and "errors" have no data source yet, so they wait.</sub>

### Rules: every rule is versioned

<img src="docs/images/console-rules-v2.png" alt="List of rules with their live versions and how often they fired" width="900">

### Insights: which change caused the problem

<img src="docs/images/console-insights-v2.png" alt="An incident with its most likely cause" width="900">

## Architecture

<img src="docs/diagrams/1-architecture.png" alt="Architecture: people, control plane, gateway next to the agents, and optional scale mode" width="900">

The control plane decides what the rules are. The gateway enforces them next to your agents, and keeps working from its
own copy if the control plane is down.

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

The demo tightens a refund limit from 5000 to 50, lets scripted agents keep working while the new rule is only watched,
waits for the rollback, and lists the calls it would have broken. See [docs/demo.md](docs/demo.md).

The longer tour:

```
make up      # Postgres, compiler, policy-api, relay and a fake company tool server. First run builds the images.
make demo    # applies four example rules, publishes them watched-only, makes an SDK key, starts the gateway
```

Run the example agent. It makes five tool calls through the gateway and prints what happened to each:

```
go run ./examples/agent
```

Nothing is blocked yet: every rule is only watched. Look at what the rules would have done:

```
. ./.env && export TG_URL=http://127.0.0.1:8080 TG_TOKEN=$TG_ADMIN_TOKEN
go run ./cli/cmd/tg tail -project support -env prod -once
```

Now turn enforcement on and run the agent again:

```
go run ./cli/cmd/tg publish -project support -env prod -enforce pii-outbound-email,pii-in-results,refund-limit,no-secrets-from-web
go run ./examples/agent
```

Stop everything and delete the data with `make down`.

How long it takes: on the development machine, from nothing (no images, no caches), `make up` took 435 seconds because it builds the
images from source, `make demo` took 47, and the agent and the rest took 22, 504 seconds in all. That is more than the 5 minute goal.
Published images would remove most of it. The numbers and the limits of that single run are in
[`bench/results/quickstart-cold-20261202.json`](bench/results/quickstart-cold-20261202.json).

The secrets in `.env` are random and only for your machine. The setup is for trying Tollgate on one computer. It is not a
production deployment.

## With Microsoft tools

<img src="docs/images/login-v2.png" alt="Sign-in page with Continue with Microsoft" width="900">


- [An agent built with Microsoft Agent Framework](examples/agent-framework) calling tools through the gateway, with a
  free local model.
- [Microsoft Entra ID sign-in](docs/entra-id.md) for the console (PKCE in the browser) and the API (JWT in C#/.NET), with Viewer, Editor, Approver and Admin roles.
- [Terraform for Azure Container Apps and PostgreSQL](deploy/terraform).

## Status and limits

Tollgate runs locally with Docker. It is not hosted and has no production users.

- The Azure Terraform is validated, not applied. The Helm chart is render-checked, not installed on a cluster.
- Entra ID sign-in is tested with test tokens, not against a real tenant.
- The injection classifier is trained on synthetic data, and cause ranking is measured on simulated incidents.
  See [docs/classifier.md](docs/classifier.md) and [docs/change-insights.md](docs/change-insights.md).
- When only a few agents are affected, the rollout judge often cannot decide and pauses. See [docs/judge.md](docs/judge.md).
- The console signs in with an admin token. There is no Microsoft sign-in button yet.

## Measured

One run on one Windows machine, with every service on it: 10,000 SDK clients, each verifying the signature, all held a
newly published rule bundle within 226 ms. It is not a benchmark of a real deployment. Details are in
[`bench/results/`](bench/results/).

## Layout

| Path | What |
|---|---|
| `services/` | `policy-api` (C#); `compiler`, `relay`, `gateway`, `evaluator`, `toolbox` (Go); stubs for the rest |
| `sdks/go/` | Go SDK. `sdks/dotnet` reads feature flags from signed bundles. `sdks/python` is a stub |
| `cli/` | The `tg` command |
| `proto/` | `tollgate.v1` gRPC definitions (stubs until the services move to gRPC) |
| `web/` | The console and website (Vite, React). Demo pages use example data; the console can use the real API |
| `deploy/` | Docker Compose, Dockerfiles. Helm chart, Argo CD files and Azure Terraform |
| `examples/` | Example rules and a scripted agent |
| `e2e/` | The whole stack as real processes, plus the many-client propagation test |
| `bench/results/` | Measurements, each with the machine and the limits of the run |
| `docs/` | [Concepts](docs/concepts.md), [policy reference](docs/policy-reference.md), [gateway](docs/gateway.md), [Go SDK](docs/sdk-go.md), [.NET SDK](docs/sdk-dotnet.md), [flags over HTTP](docs/ofrep.md), and one decision record per design choice in [`adr/`](docs/adr/) |

## Develop

```
make doctor   # check your tools
make up       # the database tests need the compose Postgres
make lint
make test     # unit, component and conformance tests
make e2e-lite # the whole stack as real processes
cd web && npm i && npm run dev
```

Needs Docker, Go 1.26 or newer, the .NET 10 SDK, Python 3.11 or newer with `pip install -r requirements-dev.txt`, Node 20 or newer,
`buf` and `make`.

## Measured so far

One run, on one Windows machine with the load generator, relay, policy-api, compiler and Postgres all on it: 10,000 real SDK
clients, each verifying the signature, all held a newly published bundle within 226 ms of the publish starting, with no lost
updates. That is a single run on localhost, not a benchmark of a real deployment. The file with the exact limits is
[`bench/results/`](bench/results/). 100,000 connections is a design goal, not a result.

## License

Apache-2.0 for the core. The files in `web/src/components/reactbits/` are React Bits components and keep their own license
headers. They are not part of the Apache core.
