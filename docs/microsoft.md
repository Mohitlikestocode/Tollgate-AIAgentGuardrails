# Tollgate and Microsoft

A one-page summary of the Microsoft pieces of this project, for anybody reading the repository because of the
Microsoft angle.

## The market gap

Microsoft Agent 365 became generally available on 1 May 2026 as the control plane for the agents built in Copilot
Studio and served through Microsoft 365. It does registry, discovery, observability and policy enforcement, and
extends Entra, Purview, Defender and Intune protections to agents. What it does not do is roll a policy change out
progressively. Change a rule and it is enforced on every agent immediately.

Tollgate shows what the layer on top would look like: a safe-release layer for agent guardrails, treating every
policy change as a software release with shadow mode, staged rollout, statistical gates and automatic rollback.

See [docs/why.md](why.md) for the fuller market context, including Kong AI Gateway, Portkey, LiteLLM and the
LaunchDarkly / Statsig side of the picture.

## What is built on Microsoft tools

### C# and .NET 10 control plane

- [`services/policy-api`](../services/policy-api) is the brain: policies, versions, rollouts, incidents, audit log,
  sign-in. Written in C# on .NET 10 with ASP.NET minimal APIs and `Npgsql` on PostgreSQL. It owns the rollout
  controller too, which is the piece that moves a canary forward or rolls it back automatically.
- The `.NET` SDK ([`sdks/dotnet`](../sdks/dotnet)) reads signed rule bundles directly and serves OpenFeature-style
  flags to a .NET app without an extra network call.

### Microsoft Entra ID sign-in

- Console sign-in uses OAuth 2.0 authorization code with PKCE in the browser
  ([`web/src/lib/msal.ts`](../web/src/lib/msal.ts) and [`web/src/pages/Login.tsx`](../web/src/pages/Login.tsx)).
- API sign-in uses JWT validation with `Microsoft.AspNetCore.Authentication.JwtBearer` and reads App Roles from the
  token ([`services/policy-api/src/Auth.cs`](../services/policy-api/src/Auth.cs)).
- Roles: `Tollgate.Viewer`, `Tollgate.Editor`, `Tollgate.Approver`, `Tollgate.Admin`. See [`docs/entra-id.md`](entra-id.md)
  for setup, and [`docs/adr/0020-sign-in-and-roles.md`](adr/0020-sign-in-and-roles.md) for the decision record.

### Microsoft Agent Framework example

[`examples/agent-framework`](../examples/agent-framework) is a small .NET support agent built with Microsoft Agent
Framework that calls its tools through the Tollgate gateway over MCP. The model runs locally in Ollama so it costs
nothing. Only one URL changes to put an agent behind Tollgate: point its MCP server URL at the gateway.

### Azure deployment

[`deploy/terraform`](../deploy/terraform) is a Terraform module for running the control plane on **Azure Container
Apps** with **Azure Database for PostgreSQL Flexible Server** and the signing key in **Azure Key Vault**. Everything
is validated with `terraform plan`. **Nothing is applied** because the project has no budget. The module is where the
hosted tenant would land on the day there is a budget.

## What this project does not touch on the Microsoft side

- Microsoft Fabric, Power Platform governance, Purview DLP and Defender signals. These are the things Agent 365 already
  does well. Tollgate's job is to add safe rollout of rule changes, not to replace them.
- The Microsoft 365 Copilot plugin surface. The example agent talks MCP; Copilot plugin or declarative agent would be a
  thin shim on top.
- Azure OpenAI Service routing. That is a model gateway's job (Kong AI Gateway, Portkey, LiteLLM). Tollgate rules sit
  above model choice, not below.

## Where to click to see each piece

| To see | Open |
|---|---|
| The C# control plane | [`services/policy-api/src`](../services/policy-api/src) |
| Entra ID sign-in on the API | [`services/policy-api/src/Auth.cs`](../services/policy-api/src/Auth.cs) |
| Entra ID sign-in on the console | [`web/src/lib/msal.ts`](../web/src/lib/msal.ts) |
| Microsoft Agent Framework example | [`examples/agent-framework/Program.cs`](../examples/agent-framework/Program.cs) |
| Terraform for Azure | [`deploy/terraform/modules/azure`](../deploy/terraform/modules/azure) |
| How roles map to policy-api endpoints | [`docs/adr/0020-sign-in-and-roles.md`](adr/0020-sign-in-and-roles.md) |
