# Tollgate

**See exactly which agent calls a rule change would break, then roll it out with automatic undo.**

Safe rollouts for AI agent guardrails. A rule change is watched first, then enforced on purpose, and every decision is
written down. Tollgate sits between your agents and their tools (it speaks MCP), so one URL change guards an agent
with no code change.

**Status: Phase 2 of 7 (safe rollouts), core built.** What works today is listed below. What does not exist yet is listed under it.
Numbers appear only when they come from a file in [`bench/results/`](bench/results/).

## What works today

- Rules are versioned and immutable. `tg policy apply` checks and stores them. Changing a rule makes a new version.
- A new environment enforces nothing. Every rule is only watched, and `tg publish -enforce` turns a rule on.
- The gateway (an MCP proxy) checks every tool call, redacts or blocks personal data and secrets in the arguments and in
  the tool's answer, enforces tool permissions written in Cedar, and refuses calls that two parsers could read differently.
- Bundles are signed. The relay pushes the newest one to every gateway and SDK, which verify it before use and keep working
  from a disk copy if the relay goes away.
- Every check is written to a decision log that holds no call content. `tg tail` shows it live.
- While a new version is watched, `tg rollout impact` and the console list which calls it would decide differently. An automatic rollback records the totals.
- The judge was measured on made-up traffic, including where it cannot decide. See [docs/judge.md](docs/judge.md).
- A rule version can be rolled out in steps (`tg rollout start`). Agents are split into 10,000 fixed buckets, so 1% is
  the same agents each time. A separate statistical judge compares the new version with the old one at each step. A step
  that passes moves on by itself. A step that fails is rolled back by itself. A test in `e2e/` starts the whole stack
  and check that a too-strict rule is stopped at the 5% step with no person acting.
- Scale mode (`make up-scale`) adds a decision queue, a history store and a shared key cache. See [docs/scale.md](docs/scale.md).
- A prompt injection classifier (trained on synthetic data, so read the limits) blocks injected instructions in tool results, and new model versions roll out through Tollgate itself. See [docs/classifier.md](docs/classifier.md).
- Change Insights opens an incident when blocking jumps and ranks the recent changes by how likely each is the cause (measured on simulated incidents only). See [docs/change-insights.md](docs/change-insights.md).
- The console runs against the real API (`VITE_API_MODE=live`, sign in with the admin token).
- The API accepts Microsoft Entra ID (OpenID Connect) sign-in with viewer, editor, approver and admin roles. Tested with
  locally signed tokens, not yet against a real tenant. See [docs/entra-id.md](docs/entra-id.md).

## What does not exist yet

The hosted demo, a sign-in button in the console (it uses the admin token), the checks that need data Tollgate does not collect yet
(task success, wrongly blocked calls, errors: a gate on those stays "waiting" and never passes), replaying a rule on past
calls before a rollout (the list of changed calls comes from live traffic in the watched step, not from the past), detection of slow-call incidents, any test on real attack data or real incidents, a real cluster
install of the Helm chart, the Python SDK, tool call checks in the C# SDK (it reads flags only), and anything hosted.
See [`SPEC.md`](SPEC.md) for the plan.

## Try it

You need Docker and `make`. On Windows use Git Bash or WSL. With Go installed, the demo scripts use it; without it they
run the tools in containers. The commands in the longer tour below use Go.

The shortest version, a mistaken rule change that is caught and undone before it blocks anyone:

```
make up
make demo
make demo-rollback
```

It tightens a refund limit from 5000 to 50, lets scripted agents keep working while the new rule is only watched,
waits for the controller to roll the change back, and lists the calls it would have broken. See [docs/demo.md](docs/demo.md).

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

## How it works

Start with [the three diagrams](docs/architecture.md).

## With Microsoft tools

- [An agent built with Microsoft Agent Framework](examples/agent-framework) calling tools through the gateway, with a
  free local model.
- [Entra ID sign-in and roles](docs/entra-id.md) for the API, written in C#/.NET.
- [Terraform for Azure](deploy/terraform), validated only. Tollgate has not been run on Azure.

## Layout

| Path | What |
|---|---|
| `services/` | `policy-api` (C#); `compiler`, `relay`, `gateway`, `evaluator`, `toolbox` (Go); stubs for the rest |
| `sdks/go/` | Go SDK. `sdks/dotnet` reads feature flags from signed bundles. `sdks/python` is a stub |
| `cli/` | The `tg` command |
| `proto/` | `tollgate.v1` gRPC definitions (stubs until the services move to gRPC) |
| `web/` | The console and website (Vite, React). It runs on mock data today |
| `deploy/` | Docker Compose, Dockerfiles. Helm, Argo CD and Terraform arrive in Phase 3 |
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
