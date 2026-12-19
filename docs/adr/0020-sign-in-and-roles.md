# 0020. Sign-in with OpenID Connect, four roles

## Context

The API had one admin token. Real use needs to know who changed a rule, and to stop most people from changing
production.

## Decision

policy-api also accepts tokens from an OpenID Connect provider (Microsoft Entra ID in mind), set with
`TG_OIDC_AUTHORITY` and `TG_OIDC_AUDIENCE`. It checks signature, issuer, audience and expiry. The `roles` claim carries
`Tollgate.Viewer`, `Editor`, `Approver` or `Admin`. Each route has a least role, and a write that is not listed needs
admin. Publishing to prod, starting a rollout in prod, and promoting or resuming one there need approver. Pause and
rollback only need editor, because stopping a change is the safe direction. The signed-in name goes into the audit log.

Roles live in the provider, not in our database. The admin token stays, for Lite mode and as a way back in.

## Trade-offs

- No member list in the console: people are managed in the provider.
- A role applies to every project.
- The same person may start a rollout and promote it. There is no second-person rule.
- The console still signs in with the admin token. TODO(phase-2b): sign-in button.
- Tested with locally signed tokens. Not yet tried against a real Entra tenant.

## What would change this decision

Per-project roles, or a provider that cannot put roles in the token.
