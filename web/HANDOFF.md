# Handoff: frontend to backend

Goal: switch `VITE_API_MODE=live` and have every console page work, with no page edits. The contract is `src/api/client.ts` (`TollgateApi`). Types are in `src/lib/types.ts`. Fixtures that show the exact shapes are in `src/api/mock.ts`.

## Conventions
- Base path `/v1`. JSON. `Authorization: Bearer <token>` (token read from `localStorage['tollgate.token']`).
- List responses: `{ "items": [...] }`. Cursor pagination can be added later with `next_cursor`.
- Errors: HTTP status plus `{ "code": "string", "message": "plain sentence for a person", "request_id": "..." }`. The UI shows `message` as is.
- Every write sends an `Idempotency-Key` header. The server must replay the first result on a repeat.
- Timestamps are ISO 8601 UTC.
- Environment is a query parameter: `?env=dev|staging|prod`.

## Endpoints the UI calls
| UI method | HTTP | Notes |
|---|---|---|
| listRollouts(env) | GET `/v1/rollouts?env=` | `Rollout[]` |
| getRollout(id) | GET `/v1/rollouts/{id}` | `Rollout` with gates, steps, stepIndex, status |
| listDisagreements(id) | GET `/v1/rollouts/{id}/disagreements` | shadow or canary cases where new and old decisions differ |
| listRolloutEvents(id) | GET `/v1/rollouts/{id}/events` | history timeline |
| startRollout | POST `/v1/rollouts` | `{policyKey, version, steps, env}`; starts in `shadow` |
| pause, resume, rollback, promote | POST `/v1/rollouts/{id}:pause` (`:resume`, `:rollback`, `:promote`) | return updated `Rollout` |
| watchRollout | GET `/v1/rollouts/{id}/watch` (SSE) | events below |
| listPolicies(env) / getPolicy(key) | GET `/v1/policies`, `/v1/policies/{key}` | `getPolicy` includes `versions[]` newest first |
| validatePolicy | POST `/v1/policies/{key}:validate` | `{spec}` returns `{valid, issues:[{line,severity,message}]}` |
| previewPolicy | POST `/v1/policies/{key}:preview` | `{spec}` runs against recent traffic, returns counts |
| listIncidents, getIncident | GET `/v1/incidents`, `/v1/incidents/{id}` | incident has `series[]`, `changeMarkerIndex`, ranked `suspects[]` |
| listAgents | GET `/v1/agents?env=` | |
| listKeys, createKey | GET, POST `/v1/keys` | `createKey` returns `secret` once |
| listMembers | GET `/v1/members` | |
| listAudit | GET `/v1/audit` | append-only |
| getOverview(env) | GET `/v1/overview?env=` | Home page numbers: decisions and blocked in 24 h, held for approval, agents connected, hourly series, `user`, `workspace` |
| (new) early access | POST `/v1/early-access` | `{email}`; wire to `EarlyAccess onSubscribe` in the landing page |

## Auth
`/login` is a screen only. Wire three paths: OIDC with Microsoft Entra ID, OIDC with GitHub, and an emailed sign-in link. On success store the bearer token in `localStorage['tollgate.token']` (or switch to an httpOnly cookie and drop the header in `live.ts`), then go to `/app/home`. Roles are viewer, editor, approver, admin. Hide or disable buttons the role cannot use; the server must still enforce it.

## Rollout stream (SSE)
Events: `snapshot` (full `Rollout`, first message and after `reset`), `delta` (partial: gate values, agentsOnNew, stepIndex, status), `ping` (every ~2.5 s), `reset` (client must refetch). `useRolloutStream` marks the stream stale after 60 s without any event, and reconnects with backoff.

## Rules the UI relies on
1. A gate with no data has `value: null` and must never count as passed.
2. Only the controller advances a rollout. `promote` is a human override and must be audited.
3. `rollback` is idempotent and returns the previous signed version to every gateway.
4. Cohort bucketing: `hash(policy_key + agent_id) mod 10000`. The 10,000 buckets are the dots in the cohort field.
5. Never put secrets in logs or URLs. Key secrets are returned once.

## Suggested order
1. Auth and `/v1/policies` (read) so the Rules page lists real data.
2. Rollout create/get/list and the controller state machine.
3. SSE watch, then pause/resume/rollback/promote.
4. Disagreements and events.
5. Incidents and Change Insights ranking.
6. Agents, keys, members, audit.
Then set `open.app: true` in `src/config.ts`.

## Not done on purpose
No invented metrics or customer logos. "100,000 connections" is a design goal; publish benchmarks before claiming it. The GitHub URL is a placeholder.
