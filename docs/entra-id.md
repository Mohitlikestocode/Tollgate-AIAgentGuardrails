# Sign-in with Microsoft Entra ID

**Not yet tried against a real tenant.** The checks are tested with tokens signed in the test suite.

## Get a tenant

App registrations are free, but they need a tenant. A personal Microsoft account does not come with one you can use.
An [Azure free account](https://azure.microsoft.com/pricing/purchase-options/azure-account) creates one; sign-up
normally asks for a card to verify who you are. Do not create paid resources.

## Register the API

In [entra.microsoft.com](https://entra.microsoft.com):

1. **App registrations > New registration.** Name `tollgate-api`, single tenant.
2. **Manifest:** set `requestedAccessTokenVersion` to `2`.
3. **App roles:** create `Tollgate.Viewer`, `Tollgate.Editor`, `Tollgate.Approver` and `Tollgate.Admin`.
4. **Expose an API:** accept the application ID URI, add a scope named `access`, then add the Azure CLI
   (`04b07795-8ddb-461a-bbee-02f9e1bf7b46`) as an authorised client application.
5. **Enterprise applications > tollgate-api > Users and groups:** give yourself a role.

Or let Terraform do steps 1 to 3: see `deploy/terraform/modules/azure/identity.tf`.

## Point Tollgate at it

Add to `.env`, then run `make up` again:

```
TG_OIDC_AUTHORITY=https://login.microsoftonline.com/<tenant-id>/v2.0
TG_OIDC_AUDIENCE=<application-id>
```

## Use it

```sh
az login
export TG_TOKEN=$(az account get-access-token --resource <application-id> --query accessToken -o tsv)
go run ./cli/cmd/tg rollout list -env prod
```

## Sign in from the console

The browser sends the user to Entra ID and comes back with an access token for the API. It uses the authorization
code flow with PKCE, so no secret is ever embedded in the page. Register a second application for the SPA, pass it
the same roles, and build the site with:

```
VITE_OIDC_AUTHORITY=https://login.microsoftonline.com/<tenant-id>/v2.0
VITE_OIDC_CLIENT_ID=<spa-application-id>
VITE_OIDC_AUDIENCE=<api-application-id>
```

The redirect URI is the site's origin plus `/login`. The implementation is in
[`web/src/lib/msal.ts`](../web/src/lib/msal.ts) and the sign-in page is [`web/src/pages/Login.tsx`](../web/src/pages/Login.tsx).

## Who may do what

| Role | May |
|---|---|
| Viewer | See rules, rollouts, incidents |
| Editor | Change rules, start rollouts outside prod, pause and roll back anywhere |
| Approver | Also publish, start, promote and resume in prod |
| Admin | Also manage SDK keys |

See [ADR 0020](adr/0020-sign-in-and-roles.md).
