# Resume bullets, Tollgate

Paste-ready bullets with the facts that are verifiable in the repository. Numbers come from `bench/results/`. Pick
three to five of these.

## Short list

- Built **Tollgate**, an open-source control plane (Apache-2.0) that enforces guardrails on AI agent tool calls and
  ships every rule change like a deploy: shadow mode on real traffic, staged rollout by agent cohort, statistical
  gates, automatic rollback.

- Designed and shipped a three-tier architecture: **C#/.NET 10** control plane (policy-api, rollout controller),
  **Go** data plane (gateway, relay, canary judge, compiler), **Python** model services (prompt-injection classifier,
  incident cause ranker). Deployed with **Docker Compose** and **Helm** on Kubernetes, **Argo CD** for GitOps.

- Wrote the safety-critical statistics: a **bootstrap confidence interval** on the ratio of blocked calls between the
  canary and baseline, with configurable per-rule gates on wrongly blocked share, blocked rate delta, and p99 latency
  delta. Proven on a scripted end-to-end run: a tighter refund rule that would have broken 60 of 96 agent calls was
  caught in shadow and rolled back without any human acting (`bench/results/demo-rollback.txt`).

- Integrated **Microsoft Entra ID** sign-in: OAuth 2.0 authorization code with **PKCE** in the browser (React +
  TypeScript console) and **JWT** validation on the API (`Microsoft.AspNetCore.Authentication.JwtBearer`), with role
  mapping to Viewer, Editor, Approver and Admin.

- Wrote a sample **Microsoft Agent Framework** support agent that calls its tools through the Tollgate gateway over
  **MCP**. One URL change puts an existing agent behind the control plane.

- Measured rule propagation on commodity hardware: 10,000 SDK clients, each **verifying the signed bundle**, all
  received a newly published rule within **226 ms**, no lost updates
  (`bench/results/`).

- Shipped a **Kafka API** event pipeline (Redpanda) for agent decisions, **ClickHouse** for history, **Valkey** as the
  per-agent key cache, and a **KEDA**-autoscaled relay designed for 100,000 open agent connections (design goal; the
  226 ms figure above is the measured result).

- Built the console in **React + TypeScript** with a production-quality IA (rollouts, rules, insights, incidents, audit
  log, settings, mock + live API modes) and a React Bits-based landing page.

- Wrote the **Terraform** for the hosted tenant on **Azure Container Apps** + **PostgreSQL Flexible Server** + **Key
  Vault**; module is `terraform plan`-validated.

- Trained a lightweight **prompt-injection classifier** in Python, exported to **ONNX**, served from Go through
  `onnxruntime` with a drift gate before each retrained version goes out.

- Operated the whole project in public on GitHub with **CI** on every push (dotnet, go, python, ruff, buf, web type
  check and tests), honest limits called out in the README, and one Architecture Decision Record per design decision.

## Numbers you can defend

| Number | Source | What it means |
|---|---|---|
| 10,000 clients, 226 ms | `bench/results/` | One run, Postgres and everything else on one Windows machine, SDK clients verifying the signed bundle |
| 60 of 96 calls caught in shadow | `bench/results/demo-rollback.txt` | The rollback demo, one run on one machine |
| 157 tests | `services/policy-api/tests` | All passing in CI |
| 45 commits | `git log --oneline` | All under your name only |
| 1 architecture decision record per design decision | `docs/adr` | |

Do not say 100,000 connections as a result; it is a design goal and the repo says so.

## Short bio line for the top of the resume

"Built an open-source control plane for AI agent guardrails (Tollgate): C#/.NET 10, Go, Python, React. Shadow mode on
real traffic, staged rollout, automatic rollback. Microsoft Entra ID sign-in and a Microsoft Agent Framework example."

## What to mention in an interview

- The one-line pitch: **LaunchDarkly for AI agent guardrails.**
- The split between control plane and data plane, and why it matters (the gateway keeps enforcing if the control plane
  is down).
- Why the judge uses a bootstrap confidence interval instead of a fixed threshold (small samples look noisy at 1 %).
- The honest limits in the README, especially that Terraform is validated-only and the classifier is on synthetic
  data.
- What is deferred and why: OpenTelemetry on every path, a hosted tenant, real incident data for the ranker.
