import type { TollgateApi } from './client';
import type { ApiErrorBody, RolloutStreamEvent } from '../lib/types';
import { ApiError } from '../lib/types';
import { config } from '../config';

/* Live implementation. Routes follow PLAN.md section 6 (REST through ASP.NET Core JSON transcoding).
   Everything below is a thin wrapper, so changing a path never touches a page. See HANDOFF.md for the full table. */

const base = () => config.apiUrl.replace(/\/$/, '');
const token = () => localStorage.getItem('tollgate.token') ?? '';

async function http<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(`${base()}${path}`, {
    method,
    headers: {
      'content-type': 'application/json',
      authorization: `Bearer ${token()}`,
      // every write is idempotent on retry
      ...(method !== 'GET' ? { 'idempotency-key': crypto.randomUUID() } : {})
    },
    body: body === undefined ? undefined : JSON.stringify(body)
  });
  if (!res.ok) {
    let b: ApiErrorBody; try { b = await res.json(); } catch { b = { code: 'UNKNOWN', message: res.statusText, request_id: '' }; }
    throw new ApiError(b, res.status);
  }
  return res.status === 204 ? (undefined as T) : ((await res.json()) as T);
}
const q = (o: Record<string, string>) => '?' + new URLSearchParams(o).toString();

export const liveApi: TollgateApi = {
  listRollouts: env => http('GET', `/v1/rollouts${q({ env })}`).then((r: any) => r.items),
  getRollout: id => http('GET', `/v1/rollouts/${id}`),
  getImpact: id => http('GET', `/v1/rollouts/${id}/impact`),
  listDisagreements: id => http('GET', `/v1/rollouts/${id}/disagreements`).then((r: any) => r.items),
  listRolloutEvents: id => http('GET', `/v1/rollouts/${id}/events`).then((r: any) => r.items),
  startRollout: input => http('POST', '/v1/rollouts', input),
  pauseRollout: id => http('POST', `/v1/rollouts/${id}:pause`),
  resumeRollout: id => http('POST', `/v1/rollouts/${id}:resume`),
  rollbackRollout: id => http('POST', `/v1/rollouts/${id}:rollback`),
  promoteRollout: id => http('POST', `/v1/rollouts/${id}:promote`),

  watchRollout(id, onEvent, onState) {
    // SSE with Last-Event-ID handled by the browser. Backend contract: event names snapshot | delta | ping | reset.
    const es = new EventSource(`${base()}/v1/rollouts/${id}/watch?access_token=${encodeURIComponent(token())}`);
    es.onopen = () => onState('live');
    es.onerror = () => onState('reconnecting');
    for (const type of ['snapshot', 'delta', 'ping', 'reset'] as const)
      es.addEventListener(type, ev => onEvent({ type, ...JSON.parse((ev as MessageEvent).data) } as RolloutStreamEvent));
    return () => es.close();
  },

  listPolicies: env => http('GET', `/v1/policies${q({ env })}`).then((r: any) => r.items),
  getPolicy: key => http('GET', `/v1/policies/${key}`),
  validatePolicy: (key, spec) => http('POST', `/v1/policies/${key}:validate`, { spec }),
  previewPolicy: (key, spec) => http('POST', `/v1/policies/${key}:preview`, { spec }),

  getOverview: env => http('GET', `/v1/overview${q({ env })}`),
  listIncidents: env => http('GET', `/v1/incidents${q({ env })}`).then((r: any) => r.items),
  getIncident: id => http('GET', `/v1/incidents/${id}`),

  listAgents: env => http('GET', `/v1/agents${q({ env })}`).then((r: any) => r.items),
  listKeys: env => http('GET', `/v1/keys${q({ env })}`).then((r: any) => r.items),
  createKey: (env, name) => http('POST', '/v1/keys', { env, name }),
  listMembers: () => http('GET', '/v1/members').then((r: any) => r.items),
  listAudit: () => http('GET', '/v1/audit').then((r: any) => r.items)
};
