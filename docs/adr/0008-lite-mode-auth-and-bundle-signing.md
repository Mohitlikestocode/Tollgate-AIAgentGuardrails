# 0008. Lite mode auth and bundle signing

- Status: accepted
- Date: 2026-12-02

## Context

Phase 1 needs a way to call the API, and clients must trust the bundles they receive. Login with Entra and GitHub arrives in Phase 2.

## Decision

Auth in Lite mode:

- Admin and CLI calls use a bearer token set by `TG_ADMIN_TOKEN`. The UI keeps its token in `localStorage['tollgate.token']`, as the handoff says.
- Relays, gateways and SDKs use keys from the `sdk_keys` table. Keys are long random strings, stored as SHA-256 hashes, and only the prefix is shown after creation.
- All permission checks go through one `IAuthorizer` with the roles viewer, editor, approver and admin, so OIDC can replace the token without touching handlers.
- One default tenant is seeded.

Bundle signing:

- Bundles are signed with ECDSA P-256, as SPEC section 5 says. This also works with Azure Key Vault.
- Only the Go `compiler` signs and verifies. `policy-api` calls it and never builds the signed bytes itself. The call is HTTP for now (ADR 0010) and moves to gRPC later.

Scope note: signing is Phase 2 work in SPEC section 19. It is built early because the relay and SDK need a fixed wire format in Phase 1. Every signed bundle names its tenant, environment and key id, the signature covers a fixed prefix (`tollgate-bundle-v1`) so the key cannot be reused for anything else, and clients must check tenant, environment and a version newer than the one they hold.

The admin token must be at least 32 characters. The server refuses to start without one. The compiler needs its own bearer token of the same length (ADR 0011), and every bundle carries the id of the key that signed it. Key rotation is TODO(phase-2).

## Trade-offs

- A static admin token is simple and fine for a local quickstart, but it is not for production. The docs must say so.
- One signer means one place for canonicalization bugs, which is the point.

## What would change this decision

A need for customer-managed signing keys earlier than Phase 6, or a signer that must run outside Go.
