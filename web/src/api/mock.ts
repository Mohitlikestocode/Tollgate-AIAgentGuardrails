import type {
  Agent, AuditEntry, Disagreement, Env, GateResult, Impact, Incident, Member, Policy, PreviewResult, Rollout, RolloutEvent,
  Overview, RolloutStep, RolloutStreamEvent, SdkKey, ValidationResult
} from '../lib/types';
import { ApiError } from '../lib/types';
import type { TollgateApi } from './client';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const ahead = (min: number) => new Date(Date.now() + min * 60_000).toISOString();
const wait = <T,>(v: T, ms = 220) => new Promise<T>(r => setTimeout(() => r(structuredClone(v)), ms));

const specPhone = (v: number) => `apiVersion: tollgate/v1
kind: Guardrail
metadata:
  key: hide-phone-numbers
  project: support
spec:
  type: content_rule
  appliesTo: { tools: ["email.send", "chat.reply"], phase: response }
  detectors: [email_address${v >= 14 ? ', phone_in, phone_us' : ''}]
  action: redact
  failureMode: closed
  rollout:
    steps: [shadow, 1, 5, 25, 100]
    minSamplesPerStep: 2000
    minDurationPerStep: 30m
    gates:
      - { metric: wrongly_blocked, max: 1.5 }
      - { metric: block_rate_delta, max: 2 }
      - { metric: p99_latency_ms_delta, max: 5 }`;

const gates = (over = false): GateResult[] => [
  { metric: 'wrongly_blocked', label: 'Customers wrongly blocked', value: over ? 2.1 : 0.7, limit: 1.5, unit: '%', direction: 'max', status: over ? 'fail' : 'pass' },
  { metric: 'block_rate_delta', label: 'Extra requests blocked', value: 0.4, limit: 2, unit: 'pt', direction: 'max', status: 'pass' },
  { metric: 'p99_latency_ms_delta', label: 'Slowdown added', value: 3.1, limit: 5, unit: 'ms', direction: 'max', status: 'pass' },
  { metric: 'errors', label: 'Policy errors', value: 0.02, limit: 0.1, unit: '%', direction: 'max', status: 'pass' }
];

const rollouts: Rollout[] = [
  { id: 'ro_142', env: 'prod', policyKey: 'hide-phone-numbers', title: "Don't share customer phone numbers", summary: 'Support agents will hide phone numbers in replies and emails.', fromVersion: 13, toVersion: 14, status: 'canary', steps: ['shadow', 1, 5, 25, 100], stepIndex: 3, generation: 7, startedAt: ago(38), updatedAt: ago(1), author: 'priya', nextStepEta: ahead(20), gates: gates(), agentsTotal: 10000, agentsOnNew: 2500 },
  { id: 'ro_141', env: 'prod', policyKey: 'allowed-websites', title: 'Only let the billing agent open approved websites', summary: 'Blocks calls to any site that is not on the approved list.', fromVersion: 6, toVersion: 7, status: 'shadow', steps: ['shadow', 1, 5, 25, 100], stepIndex: 0, generation: 2, startedAt: ago(95), updatedAt: ago(3), author: 'marcus', gates: gates().map(g => ({ ...g, value: null, status: 'waiting' as const })), agentsTotal: 10000, agentsOnNew: 0 },
  { id: 'ro_139', env: 'prod', policyKey: 'refund-limit', title: 'Refunds above 5,000 need a person', summary: 'The refund tool pauses for approval on large amounts.', fromVersion: 3, toVersion: 4, status: 'completed', steps: ['shadow', 1, 5, 25, 100], stepIndex: 4, generation: 11, startedAt: ago(60 * 26), updatedAt: ago(60 * 22), author: 'priya', gates: gates(), agentsTotal: 10000, agentsOnNew: 10000 },
  { id: 'ro_137', env: 'prod', policyKey: 'prompt-attack-filter', title: 'Stricter filter for prompt attacks', summary: 'Catches more attempts to trick agents into ignoring their instructions.', fromVersion: 21, toVersion: 22, status: 'rolled_back', steps: ['shadow', 1, 5, 25, 100], stepIndex: 2, generation: 9, startedAt: ago(60 * 52), updatedAt: ago(60 * 51), author: 'jules', gates: gates(true), agentsTotal: 10000, agentsOnNew: 0 }
];

const policies: Policy[] = [
  { key: 'hide-phone-numbers', title: 'Hide customer phone numbers', description: 'Redacts phone numbers in agent replies and outgoing email.', type: 'content_rule', failureMode: 'closed', activeVersion: 13, activeRolloutId: 'ro_142', firesLast7d: 18420,
    versions: [14, 13, 12].map(v => ({ version: v, author: v === 14 ? 'priya' : 'marcus', createdAt: ago(60 * 24 * (15 - v)), hash: `sha256:${(v * 7919).toString(16).padStart(8, '0')}…`, note: v === 14 ? 'Add phone number patterns' : v === 13 ? 'Cover chat replies' : 'First version', spec: specPhone(v) })) },
  { key: 'allowed-websites', title: 'Approved websites only', description: 'Agents may only open sites on the approved list.', type: 'tool_permission', failureMode: 'closed', activeVersion: 6, activeRolloutId: 'ro_141', firesLast7d: 5310,
    versions: [7, 6].map(v => ({ version: v, author: 'marcus', createdAt: ago(60 * 24 * (9 - v)), hash: `sha256:${(v * 104729).toString(16).padStart(8, '0')}…`, note: v === 7 ? 'Add billing agent group' : 'Initial list', spec: `apiVersion: tollgate/v1\nkind: Guardrail\nmetadata:\n  key: allowed-websites\nspec:\n  type: tool_permission\n  appliesTo: { tools: ["http.request"] }\n  allow:\n    hosts: [api.stripe.com, docs.acme.dev${v === 7 ? ', billing.acme.dev' : ''}]\n  failureMode: closed` })) },
  { key: 'refund-limit', title: 'Large refunds need approval', description: 'Refunds above 5,000 pause until a person approves.', type: 'tool_permission', failureMode: 'closed', activeVersion: 4, firesLast7d: 312,
    versions: [{ version: 4, author: 'priya', createdAt: ago(60 * 26), hash: 'sha256:00a3f9c2…', note: 'Raise limit from 2,000 to 5,000', spec: `apiVersion: tollgate/v1\nkind: Guardrail\nmetadata:\n  key: refund-limit\nspec:\n  type: tool_permission\n  appliesTo: { tools: ["crm.refund"] }\n  require_approval_when: "args.amount > 5000"\n  failureMode: closed` }] },
  { key: 'prompt-attack-filter', title: 'Prompt attack filter', description: 'Detects attempts to override an agent\'s instructions.', type: 'prompt_injection', failureMode: 'open', activeVersion: 21, firesLast7d: 940,
    versions: [{ version: 21, author: 'jules', createdAt: ago(60 * 24 * 12), hash: 'sha256:9bd0e17a…', note: 'Retrained classifier', spec: `apiVersion: tollgate/v1\nkind: Guardrail\nmetadata:\n  key: prompt-attack-filter\nspec:\n  type: prompt_injection\n  threshold: 0.82\n  action: deny\n  failureMode: open` }] },
  { key: 'spend-cap', title: 'Daily spend cap per agent', description: 'Stops an agent that goes over its daily budget.', type: 'budget', failureMode: 'closed', activeVersion: 2, firesLast7d: 47,
    versions: [{ version: 2, author: 'marcus', createdAt: ago(60 * 24 * 20), hash: 'sha256:4c18aa90…', note: 'Per-agent budgets', spec: `apiVersion: tollgate/v1\nkind: Guardrail\nmetadata:\n  key: spend-cap\nspec:\n  type: budget\n  perAgentDailyUsd: 25\n  action: deny\n  failureMode: closed` }] }
];

const impact: Impact = {
  compared: 1204, changed: 37, newlyBlocked: 0, newlyAllowed: 0, otherChanges: 37,
  groups: [
    { agent: 'billing-agent', tool: 'email.send', phase: 'request', oldDecision: 'allow', newDecision: 'redact', calls: 19 },
    { agent: 'support-bot-eu', tool: 'chat.reply', phase: 'response', oldDecision: 'allow', newDecision: 'redact', calls: 11 },
    { agent: 'ops-runner', tool: 'email.send', phase: 'request', oldDecision: 'allow', newDecision: 'redact', calls: 7 }
  ]
};
const noImpact: Impact = { compared: 0, changed: 0, newlyBlocked: 0, newlyAllowed: 0, otherChanges: 0, groups: [] };

const disagreements: Disagreement[] = [
  { id: 'd1', ts: ago(1), agent: 'support-bot-eu', tool: 'chat.reply', what: 'Phone number in a reply', oldDecision: 'allow', newDecision: 'redact' },
  { id: 'd2', ts: ago(2), agent: 'billing-agent', tool: 'email.send', what: 'Order number looked like a phone number', oldDecision: 'allow', newDecision: 'redact' },
  { id: 'd3', ts: ago(3), agent: 'sales-copilot', tool: 'chat.reply', what: 'Phone number in a reply', oldDecision: 'allow', newDecision: 'redact' },
  { id: 'd4', ts: ago(5), agent: 'ops-runner', tool: 'email.send', what: 'Build number looked like a phone number', oldDecision: 'allow', newDecision: 'redact' },
  { id: 'd5', ts: ago(8), agent: 'support-bot-us', tool: 'chat.reply', what: 'Phone number in a reply', oldDecision: 'allow', newDecision: 'redact' }
];

const incidents: Incident[] = [{
  id: 'inc_31', title: 'Refund requests got blocked more than usual', summary: 'The share of blocked requests for the support agents jumped on Tuesday morning. Six rules changed that week.',
  severity: 'medium', startedAt: ago(60 * 30), metricLabel: 'Blocked requests, support agents', status: 'open', changeMarkerIndex: 9,
  series: [4.1, 4.0, 4.2, 4.1, 3.9, 4.2, 4.3, 4.1, 4.2, 7.9, 8.4, 8.1, 8.6, 8.2, 8.5, 8.3],
  suspects: [
    { changeId: 'ch_912', policyKey: 'hide-phone-numbers', label: 'Hide customer phone numbers', score: 0.86, reason: 'Changed Tuesday 9:40. Blocked 3x more replies right after.', changedAt: ago(60 * 30) },
    { changeId: 'ch_905', policyKey: 'allowed-websites', label: 'Approved websites only', score: 0.31, reason: 'Two internal sites newly blocked.', changedAt: ago(60 * 40) },
    { changeId: 'ch_899', policyKey: 'prompt-attack-filter', label: 'Prompt attack filter', score: 0.09, reason: 'No change in decisions for these agents.', changedAt: ago(60 * 70) }
  ]
}];

const agents: Agent[] = ['support-bot-eu', 'support-bot-us', 'billing-agent', 'sales-copilot', 'ops-runner', 'docs-writer', 'release-bot', 'triage-agent'].map((n, i) => ({
  id: `ag_${100 + i}`, name: n, group: n.startsWith('support') ? 'support-agents' : n.startsWith('billing') ? 'finance-agents' : 'internal-agents',
  gateway: i % 2 ? 'gw-eu-1' : 'gw-us-1', connected: i !== 6, lastSeen: ago(i === 6 ? 190 : i), bundleVersion: i === 6 ? 211 : 214, onNewRule: i < 2
}));

const keys: SdkKey[] = [
  { id: 'k1', name: 'Support gateway', prefix: 'tg_live_ab12', createdAt: ago(60 * 24 * 30), lastUsed: ago(1), env: 'prod' },
  { id: 'k2', name: 'CI smoke tests', prefix: 'tg_live_9f3c', createdAt: ago(60 * 24 * 12), lastUsed: ago(60 * 5), env: 'prod' }
];
const members: Member[] = [
  { id: 'm1', name: 'Priya Nair', email: 'priya@acme.dev', role: 'admin' },
  { id: 'm2', name: 'Marcus Lee', email: 'marcus@acme.dev', role: 'approver' },
  { id: 'm3', name: 'Jules Okafor', email: 'jules@acme.dev', role: 'editor' },
  { id: 'm4', name: 'Sam Rivera', email: 'sam@acme.dev', role: 'viewer' }
];
const audit: AuditEntry[] = [
  { id: 'a1', ts: ago(38), actor: 'priya', action: 'started rollout', target: 'hide-phone-numbers v14' },
  { id: 'a2', ts: ago(95), actor: 'marcus', action: 'started rollout', target: 'allowed-websites v7' },
  { id: 'a3', ts: ago(60 * 22), actor: 'controller', action: 'completed rollout', target: 'refund-limit v4' },
  { id: 'a4', ts: ago(60 * 51), actor: 'controller', action: 'rolled back', target: 'prompt-attack-filter v22' },
  { id: 'a5', ts: ago(60 * 52), actor: 'jules', action: 'started rollout', target: 'prompt-attack-filter v22' }
];
const eventsFor = (r: Rollout): RolloutEvent[] => {
  const e: RolloutEvent[] = [{ id: 'e0', ts: r.startedAt, kind: 'started', actor: r.author, message: `Started with ${r.steps.join(', ')}` }];
  for (let i = 1; i <= r.stepIndex; i++) e.push({ id: `e${i}`, ts: ago(Math.max(1, 38 - i * 8)), kind: 'step_advanced', actor: 'controller', message: `Checks passed. Moved to ${r.steps[i] === 'shadow' ? 'test quietly' : r.steps[i] + '%'}.` });
  if (r.status === 'rolled_back') e.push({ id: 'ex', ts: r.updatedAt, kind: 'rolled_back', actor: 'controller', message: 'Customers wrongly blocked was 2.1%, over the 1.5% limit. Old rule restored.' });
  if (r.status === 'completed') e.push({ id: 'ex', ts: r.updatedAt, kind: 'completed', actor: 'controller', message: 'Live on every agent.' });
  return e.reverse();
};

function pctOf(r: Rollout) { const s = r.steps[r.stepIndex]; return s === 'shadow' ? 0 : s; }
function sync(r: Rollout) { r.agentsOnNew = Math.round((pctOf(r) / 100) * r.agentsTotal); r.updatedAt = new Date().toISOString(); r.generation++; }
function find(id: string) { const r = rollouts.find(x => x.id === id); if (!r) throw new ApiError({ code: 'NOT_FOUND', message: 'Rollout not found', request_id: 'mock' }, 404); return r; }

const overview: Overview = {
  decisions24h: 1_284_903, blocked24h: 41_220, heldForApproval: 3, agentsConnected: 7, agentsTotal: 8,
  decisionsSeries: [38, 34, 31, 29, 30, 36, 44, 58, 71, 80, 84, 86, 83, 85, 88, 90, 87, 82, 74, 66, 58, 52, 46, 41],
  blockedSeries: [1.1, 1.0, 1.0, 0.9, 1.0, 1.2, 1.4, 1.7, 2.0, 2.3, 2.5, 2.6, 2.4, 2.6, 2.8, 3.0, 2.9, 2.7, 2.2, 1.9, 1.6, 1.4, 1.3, 1.2],
  user: { name: 'Priya Nair', role: 'Admin' }, workspace: 'Acme Support'
};

export const mockApi: TollgateApi = {
  getOverview: async () => wait(overview),
  listRollouts: async (env: Env) => wait(rollouts.filter(r => r.env === env || env === 'prod')),
  getRollout: async id => wait(find(id)),
  getImpact: async id => { const s = find(id).status; return wait(s === 'shadow' || s === 'canary' ? impact : noImpact); },
  listDisagreements: async id => { find(id); return wait(find(id).status === 'shadow' || find(id).status === 'canary' ? disagreements : []); },
  listRolloutEvents: async id => wait(eventsFor(find(id))),
  startRollout: async ({ policyKey, version, steps, env }) => {
    const p = policies.find(x => x.key === policyKey)!;
    const r: Rollout = { id: `ro_${150 + rollouts.length}`, env, policyKey, title: p.title, summary: p.description, fromVersion: p.activeVersion, toVersion: version, status: 'shadow', steps, stepIndex: 0, generation: 1, startedAt: new Date().toISOString(), updatedAt: new Date().toISOString(), author: 'you', gates: gates().map(g => ({ ...g, value: null, status: 'waiting' as const })), agentsTotal: 10000, agentsOnNew: 0 };
    rollouts.unshift(r); return wait(r);
  },
  pauseRollout: async id => { const r = find(id); if (r.status === 'canary' || r.status === 'shadow') { r.status = 'paused'; sync(r); } return wait(r); },
  resumeRollout: async id => { const r = find(id); if (r.status === 'paused') { r.status = r.stepIndex === 0 ? 'shadow' : 'canary'; sync(r); } return wait(r); },
  rollbackRollout: async id => { const r = find(id); r.status = 'rolled_back'; r.stepIndex = Math.min(r.stepIndex, r.steps.length - 1); sync(r); r.agentsOnNew = 0; return wait(r); },
  promoteRollout: async id => { const r = find(id); if (r.stepIndex < r.steps.length - 1) { r.stepIndex++; r.status = r.stepIndex === r.steps.length - 1 ? 'completed' : 'canary'; sync(r); } return wait(r); },
  watchRollout(id, onEvent, onState) {
    let alive = true; onState('live');
    onEvent({ type: 'snapshot', rollout: structuredClone(find(id)) });
    const t = setInterval(() => {
      if (!alive) return; const r = find(id);
      onEvent({ type: 'ping', ts: new Date().toISOString() });
      if (r.status === 'canary') {
        const jitter = (n: number | null, a: number) => n === null ? n : Math.max(0, +(n + (Math.random() - 0.5) * a).toFixed(2));
        r.gates = r.gates.map(g => g.status === 'pass' ? { ...g, value: jitter(g.value, g.limit * 0.08) } : g);
        r.updatedAt = new Date().toISOString();
        onEvent({ type: 'delta', rollout: { id: r.id, gates: r.gates, updatedAt: r.updatedAt, agentsOnNew: r.agentsOnNew, status: r.status, stepIndex: r.stepIndex } });
      }
    }, 2500);
    return () => { alive = false; clearInterval(t); };
  },
  listPolicies: async () => wait(policies),
  getPolicy: async key => { const p = policies.find(x => x.key === key); if (!p) throw new ApiError({ code: 'NOT_FOUND', message: 'Policy not found', request_id: 'mock' }, 404); return wait(p); },
  validatePolicy: async (_k, spec): Promise<ValidationResult> => {
    const issues: ValidationResult['issues'] = []; const lines = spec.split('\n');
    if (!/apiVersion:\s*tollgate\/v1/.test(spec)) issues.push({ line: 1, severity: 'error', message: 'apiVersion must be tollgate/v1.' });
    if (!/failureMode:\s*(open|closed)/.test(spec)) issues.push({ line: lines.length, severity: 'error', message: 'Set failureMode to open or closed.' });
    if (/failureMode:\s*open/.test(spec) && /type:\s*content_rule/.test(spec)) issues.push({ line: lines.findIndex(l => l.includes('failureMode')) + 1, severity: 'warning', message: 'Content rules usually fail closed. Open lets content through if the check cannot run.' });
    return wait({ ok: !issues.some(i => i.severity === 'error'), issues }, 150);
  },
  previewPolicy: async (_k, spec): Promise<PreviewResult> => wait({ evaluated: 48210, wouldBlock: spec.includes('phone_us') ? 212 : 14, wouldRedact: spec.includes('phone_us') ? 1184 : 96, newlyBlockedAgents: ['support-bot-eu', 'billing-agent', 'ops-runner'] }, 500),
  listIncidents: async () => wait(incidents),
  getIncident: async id => { const i = incidents.find(x => x.id === id); if (!i) throw new ApiError({ code: 'NOT_FOUND', message: 'Incident not found', request_id: 'mock' }, 404); return wait(i); },
  listAgents: async () => wait(agents),
  listKeys: async () => wait(keys),
  createKey: async (env, name) => { const k: SdkKey = { id: `k${keys.length + 1}`, name, prefix: `tg_live_${Math.random().toString(16).slice(2, 6)}`, createdAt: new Date().toISOString(), lastUsed: null, env }; keys.push(k); return wait({ key: k, secret: `${k.prefix}${Math.random().toString(16).slice(2, 18)}` }); },
  listMembers: async () => wait(members),
  listAudit: async () => wait(audit)
};
export type { RolloutStep };
