# Security

## Reporting a problem

Please report security problems privately by email to the maintainer address on the GitHub profile of the repository owner,
not in a public issue. Include what you found, how to reproduce it, and which commit you tested. Expect a first reply within
a week. This is a small project and that is a best effort, not a promise with a contract behind it.

## What the design already does

- Policy bundles are signed. SDKs pin the compiler's public key and drop any bundle that fails the signature, tenant,
  environment or version check. The last good bundle stays in place.
- The relay never lets a key read another tenant's data. Row level security is forced on every tenant table.
- Decisions and audit entries are append only (database triggers refuse update and delete).
- Services run as non-root, with a read-only root file system and no extra Linux capabilities in the Compose files.
- Service to service calls use bearer tokens that `make up` creates at random.

## What it does not do yet

- Microsoft Entra ID sign-in is implemented (OAuth 2.0 authorization code with PKCE in the browser, JWT validation in
  the API with role mapping to Viewer, Editor, Approver and Admin) and tested with tokens signed in the test suite.
  It has not been run against a real Entra tenant. The admin-token fallback is still accepted and should be turned
  off in any hosted deployment. See [`docs/entra-id.md`](docs/entra-id.md) and
  [`docs/adr/0020-sign-in-and-roles.md`](docs/adr/0020-sign-in-and-roles.md).
- The classifier and the ranker were trained on synthetic and simulated data. They are layers, not guarantees. See
  `docs/classifier.md` and `docs/change-insights.md`.
- The Helm chart has been render-checked but not installed on a cluster.
- No third-party security review has been done. The only review so far is by an internal AI reviewer persona, which is not one.
- Nothing here has been run on Azure or AKS.
