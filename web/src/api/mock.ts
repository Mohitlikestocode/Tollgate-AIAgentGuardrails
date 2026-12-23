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

/* `seed` spreads the readings so two rollouts never show the identical four numbers. Same limits, different traffic. */
const gates = (over = false, seed = 0): GateResult[] => {
  const n = (base: number, spread: number) => +(base + ((Math.sin(seed * 12.9898) * 43758.5453) % 1 + 1) % 1 * spread).toFixed(2);
  return [
    { metric: 'wrongly_blocked', label: 'Customers wrongly blocked', value: over ? 2.1 : n(0.32, 0.85), limit: 1.5, unit: '%', direction: 'max', status: over ? 'fail' : 'pass' },
    { metric: 'block_rate_delta', label: 'Extra requests blocked', value: n(0.15, 1.1), limit: 2, unit: 'pt', direction: 'max', status: 'pass' },
    { metric: 'p99_latency_ms_delta', label: 'Slowdown added', value: n(0.8, 3.1), limit: 5, unit: 'ms', direction: 'max', status: 'pass' },
    { metric: 'errors', label: 'Policy errors', value: n(0.005, 0.05), limit: 0.1, unit: '%', direction: 'max', status: 'pass' }
  ];
};

const STEPS: RolloutStep[] = ['shadow', 1, 5, 25, 100];
const waiting = () => gates().map(g => ({ ...g, value: null, status: 'waiting' as const }));
/** Finished rollouts all look the same apart from these five fields, so they are built from a short tuple. */
type Done = [id: string, key: string, title: string, summary: string, from: number, author: string, hoursAgo: number, outcome: 'completed' | 'rolled_back'];
const DONE: Done[] = [
  ['ro_139', 'refund-limit', 'Refunds above 5,000 need a person', 'The refund tool pauses for approval on large amounts.', 3, 'priya', 26, 'completed'],
  ['ro_138', 'pii-in-results', 'Strip personal data from search results', 'Removes addresses and card numbers before the agent reads a record.', 8, 'marcus', 40, 'completed'],
  ['ro_137', 'prompt-attack-filter', 'Stricter filter for prompt attacks', 'Catches more attempts to trick agents into ignoring their instructions.', 21, 'jules', 52, 'rolled_back'],
  ['ro_136', 'spend-cap', 'Lower the daily budget to 25 dollars', 'Stops an agent that goes over its daily budget.', 1, 'marcus', 71, 'completed'],
  ['ro_135', 'no-secrets-from-web', 'Never send secrets to a web page', 'Blocks a tool call that would put an API key into an outbound request.', 4, 'priya', 96, 'completed'],
  ['ro_134', 'escalate-angry', 'Hand angry conversations to a person', 'The agent stops and asks for a human when a customer is upset.', 2, 'jules', 120, 'completed'],
  ['ro_133', 'allowed-websites', 'Add the docs site to the approved list', 'Agents may only open sites on the approved list.', 5, 'marcus', 148, 'completed'],
  ['ro_132', 'delete-needs-approval', 'Deleting a record always needs approval', 'No agent can delete a customer record on its own.', 1, 'priya', 170, 'completed'],
  ['ro_131', 'hide-phone-numbers', 'Cover phone numbers in chat replies too', 'Redacts phone numbers in agent replies and outgoing email.', 12, 'marcus', 196, 'completed'],
  ['ro_130', 'tool-rate-limit', 'Cap each agent at 60 tool calls a minute', 'Slows an agent that is calling a tool in a loop.', 2, 'jules', 220, 'rolled_back'],
  ['ro_129', 'attachment-scan', 'Check attachments before sending', 'Scans a file for personal data before it leaves on an email.', 1, 'priya', 268, 'completed'],
  ['ro_128', 'business-hours', 'Only message customers in business hours', 'Outbound messages wait until the customer local morning.', 3, 'marcus', 312, 'completed']
];

const rollouts: Rollout[] = [
  { id: 'ro_142', env: 'prod', policyKey: 'hide-phone-numbers', title: "Don't share customer phone numbers", summary: 'Support agents will hide phone numbers in replies and emails.', fromVersion: 13, toVersion: 14, status: 'canary', steps: STEPS, stepIndex: 3, generation: 7, startedAt: ago(38), updatedAt: ago(1), author: 'priya', nextStepEta: ahead(20), gates: gates(false, 142), agentsTotal: 10000, agentsOnNew: 2500 },
  { id: 'ro_141', env: 'prod', policyKey: 'allowed-websites', title: 'Only let the billing agent open approved websites', summary: 'Blocks calls to any site that is not on the approved list.', fromVersion: 6, toVersion: 7, status: 'shadow', steps: STEPS, stepIndex: 0, generation: 2, startedAt: ago(95), updatedAt: ago(3), author: 'marcus', gates: waiting(), agentsTotal: 10000, agentsOnNew: 0 },
  { id: 'ro_140', env: 'prod', policyKey: 'pii-in-results', title: 'Also hide card numbers in search results', summary: 'Removes addresses and card numbers before the agent reads a record.', fromVersion: 9, toVersion: 10, status: 'canary', steps: STEPS, stepIndex: 1, generation: 4, startedAt: ago(14), updatedAt: ago(1), author: 'jules', nextStepEta: ahead(41), gates: gates(false, 140), agentsTotal: 10000, agentsOnNew: 100 },
  { id: 'ro_143', env: 'prod', policyKey: 'tool-rate-limit', title: 'Raise the call limit for the triage agent', summary: 'Slows an agent that is calling a tool in a loop.', fromVersion: 2, toVersion: 3, status: 'paused', steps: STEPS, stepIndex: 2, generation: 6, startedAt: ago(210), updatedAt: ago(52), author: 'marcus', gates: gates(false, 143), agentsTotal: 10000, agentsOnNew: 500 },
  ...DONE.map(([id, policyKey, title, summary, from, author, h, outcome]): Rollout => ({
    id, env: 'prod', policyKey, title, summary, fromVersion: from, toVersion: from + 1, status: outcome, steps: STEPS,
    stepIndex: outcome === 'completed' ? 4 : 2, generation: outcome === 'completed' ? 11 : 9,
    startedAt: ago(60 * h), updatedAt: ago(60 * (h - (outcome === 'completed' ? 4 : 1))), author,
    gates: gates(outcome === 'rolled_back', Number(id.slice(3))), agentsTotal: 10000, agentsOnNew: outcome === 'completed' ? 10000 : 0
  }))
];

/** The rest of the catalogue. Same shape for each, so a tuple keeps it readable: the spec body is the only part that varies. */
type More = [key: string, title: string, description: string, type: Policy['type'], failureMode: Policy['failureMode'], version: number, fires: number, author: string, note: string, specBody: string];
const MORE: More[] = [
  ['pii-in-results', 'Personal data in search results', 'Removes addresses and card numbers before the agent reads a record.', 'content_rule', 'closed', 9, 26_900, 'marcus', 'Add card number patterns',
    '  appliesTo: { tools: ["db.query", "crm.lookup"], phase: response }\n  detectors: [street_address, card_number, national_id]\n  action: redact'],
  ['no-secrets-from-web', 'Never send secrets to a web page', 'Blocks a tool call that would put an API key into an outbound request.', 'content_rule', 'closed', 5, 1_870, 'priya', 'Catch bearer tokens too',
    '  appliesTo: { tools: ["http.request", "web.fetch"], phase: request }\n  detectors: [api_key, bearer_token, private_key]\n  action: deny'],
  ['delete-needs-approval', 'Deleting a record needs approval', 'No agent can delete a customer record on its own.', 'tool_permission', 'closed', 2, 88, 'priya', 'Cover bulk deletes',
    '  appliesTo: { tools: ["records.delete", "crm.purge"] }\n  require_approval_when: "true"'],
  ['tool-rate-limit', 'Calls per minute per agent', 'Slows an agent that is calling a tool in a loop.', 'budget', 'closed', 2, 2_140, 'jules', 'Separate limit for triage',
    '  perAgentCallsPerMinute: 60\n  action: deny'],
  ['escalate-angry', 'Hand angry conversations to a person', 'The agent stops and asks for a human when a customer is upset.', 'content_rule', 'open', 3, 614, 'jules', 'Fewer false positives',
    '  appliesTo: { tools: ["chat.reply"], phase: request }\n  detectors: [strong_frustration]\n  action: escalate'],
  ['attachment-scan', 'Check attachments before sending', 'Scans a file for personal data before it leaves on an email.', 'content_rule', 'closed', 2, 409, 'priya', 'Read PDFs as well',
    '  appliesTo: { tools: ["email.send"], phase: request }\n  detectors: [attachment_pii]\n  action: deny'],
  ['business-hours', 'Only message customers in business hours', 'Outbound messages wait until the customer local morning.', 'tool_permission', 'open', 4, 1_233, 'marcus', 'Use the customer time zone',
    '  appliesTo: { tools: ["email.send", "sms.send"] }\n  deny_when: "local_hour(customer) < 8 or local_hour(customer) > 20"'],
  ['no-competitor-talk', 'Do not discuss competitor pricing', 'Sales agents decline to compare prices with other vendors.', 'content_rule', 'open', 6, 302, 'jules', 'Add two more vendor names',
    '  appliesTo: { tools: ["chat.reply"], phase: response }\n  detectors: [competitor_pricing]\n  action: redact'],
  ['export-size-cap', 'Cap how much an agent can export', 'An export above 5,000 rows waits for a person.', 'budget', 'closed', 1, 61, 'marcus', 'First version',
    '  maxRowsPerExport: 5000\n  action: escalate']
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
    versions: [{ version: 2, author: 'marcus', createdAt: ago(60 * 24 * 20), hash: 'sha256:4c18aa90…', note: 'Per-agent budgets', spec: `apiVersion: tollgate/v1\nkind: Guardrail\nmetadata:\n  key: spend-cap\nspec:\n  type: budget\n  perAgentDailyUsd: 25\n  action: deny\n  failureMode: closed` }] },
  ...MORE.map(([key, title, description, type, failureMode, v, fires, author, note, body]): Policy => ({
    key, title, description, type, failureMode, activeVersion: v, firesLast7d: fires,
    ...(key === 'pii-in-results' ? { activeRolloutId: 'ro_140' } : key === 'tool-rate-limit' ? { activeRolloutId: 'ro_143' } : {}),
    versions: [v, v - 1].filter(n => n > 0).map(n => ({
      version: n, author, createdAt: ago(60 * 24 * (3 + (v - n) * 9)), hash: `sha256:${(n * 2654435761 % 0xffffffff).toString(16).slice(0, 8)}…`,
      note: n === v ? note : 'Earlier version',
      spec: `apiVersion: tollgate/v1\nkind: Guardrail\nmetadata:\n  key: ${key}\n  project: support\nspec:\n  type: ${type}\n${body}\n  failureMode: ${failureMode}\n  rollout:\n    steps: [shadow, 1, 5, 25, 100]\n    minSamplesPerStep: 2000\n    gates:\n      - { metric: wrongly_blocked, max: 1.5 }`
    }))
  }))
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
}, {
  id: 'inc_30', title: 'The quote builder started waiting for approval on everything', summary: 'Nearly every quote above a few hundred dollars went to a person instead of going out. Two rules changed the evening before.',
  severity: 'high', startedAt: ago(60 * 20), metricLabel: 'Held for approval, sales agents', status: 'open', changeMarkerIndex: 6,
  series: [0.9, 1.1, 0.8, 1.0, 0.9, 1.2, 11.4, 24.8, 31.2, 29.7, 33.1, 30.4, 32.8, 31.9, 33.6, 32.2],
  suspects: [
    { changeId: 'ch_921', policyKey: 'export-size-cap', label: 'Cap how much an agent can export', score: 0.74, reason: 'The row cap was read as a dollar cap by the quote tool.', changedAt: ago(60 * 21) },
    { changeId: 'ch_918', policyKey: 'delete-needs-approval', label: 'Deleting a record needs approval', score: 0.22, reason: 'Changed the same evening, but no quote tool uses it.', changedAt: ago(60 * 22) },
    { changeId: 'ch_916', policyKey: 'business-hours', label: 'Only message customers in business hours', score: 0.06, reason: 'The spike does not follow a time of day.', changedAt: ago(60 * 30) }
  ]
}, {
  id: 'inc_28', title: 'Support replies got slower for about an hour', summary: 'Checks took longer than usual for the EU gateway. It cleared on its own once the classifier finished reloading.',
  severity: 'low', startedAt: ago(60 * 76), metricLabel: 'p99 check time, gw-eu-1', status: 'resolved', changeMarkerIndex: 5,
  series: [3.1, 3.0, 3.2, 3.1, 3.3, 9.8, 14.2, 13.6, 12.9, 8.1, 4.2, 3.4, 3.2, 3.1, 3.0, 3.1],
  suspects: [
    { changeId: 'ch_884', policyKey: 'prompt-attack-filter', label: 'Prompt attack filter', score: 0.68, reason: 'A new classifier version loaded at the same minute.', changedAt: ago(60 * 76) },
    { changeId: 'ch_880', policyKey: 'pii-in-results', label: 'Personal data in search results', score: 0.14, reason: 'More patterns to match, but the cost is small.', changedAt: ago(60 * 90) }
  ]
}, {
  id: 'inc_26', title: 'Two internal sites were blocked for the ops agents', summary: 'The ops runner could not reach the internal wiki after the approved list was tightened. Fixed by adding both hosts back.',
  severity: 'medium', startedAt: ago(60 * 148), metricLabel: 'Blocked web requests, internal agents', status: 'resolved', changeMarkerIndex: 7,
  series: [0.2, 0.3, 0.2, 0.2, 0.4, 0.3, 0.2, 6.9, 7.4, 7.1, 6.6, 2.1, 0.4, 0.3, 0.2, 0.2],
  suspects: [
    { changeId: 'ch_842', policyKey: 'allowed-websites', label: 'Approved websites only', score: 0.93, reason: 'Two hosts left the allow list in this version.', changedAt: ago(60 * 148) },
    { changeId: 'ch_839', policyKey: 'no-secrets-from-web', label: 'Never send secrets to a web page', score: 0.11, reason: 'Blocks on content, not on the host.', changedAt: ago(60 * 160) }
  ]
}];

const GROUP: Record<string, string> = { support: 'support-agents', billing: 'finance-agents', invoice: 'finance-agents', refund: 'finance-agents', sales: 'sales-agents', lead: 'sales-agents', quote: 'sales-agents' };
const AGENT_NAMES = [
  'support-bot-eu', 'support-bot-us', 'support-bot-apac', 'support-triage', 'support-escalation',
  'billing-agent', 'invoice-reader', 'refund-handler', 'finance-reconciler',
  'sales-copilot', 'lead-qualifier', 'quote-builder',
  'ops-runner', 'docs-writer', 'release-bot', 'triage-agent', 'oncall-summarizer', 'ticket-router',
  'data-exporter', 'report-builder', 'schema-watcher', 'log-digester', 'alert-triage', 'backfill-runner'
];
const OFFLINE = new Set(['release-bot', 'backfill-runner']);
const STALE = new Set(['schema-watcher']);
const agents: Agent[] = AGENT_NAMES.map((n, i) => ({
  id: `ag_${100 + i}`, name: n,
  group: GROUP[n.split('-')[0]!] ?? 'internal-agents',
  gateway: ['gw-us-1', 'gw-eu-1', 'gw-apac-1'][i % 3]!,
  connected: !OFFLINE.has(n),
  lastSeen: ago(OFFLINE.has(n) ? 190 + i * 7 : i % 9),
  bundleVersion: OFFLINE.has(n) ? 211 : STALE.has(n) ? 213 : 214,
  onNewRule: i < 6
}));

const keys: SdkKey[] = [
  { id: 'k1', name: 'Support gateway', prefix: 'tg_live_ab12', createdAt: ago(60 * 24 * 30), lastUsed: ago(1), env: 'prod' },
  { id: 'k2', name: 'CI smoke tests', prefix: 'tg_live_9f3c', createdAt: ago(60 * 24 * 12), lastUsed: ago(60 * 5), env: 'prod' },
  { id: 'k3', name: 'EU gateway', prefix: 'tg_live_77de', createdAt: ago(60 * 24 * 26), lastUsed: ago(2), env: 'prod' },
  { id: 'k4', name: 'APAC gateway', prefix: 'tg_live_2b41', createdAt: ago(60 * 24 * 9), lastUsed: ago(4), env: 'prod' },
  { id: 'k5', name: 'Staging sandbox', prefix: 'tg_live_c08a', createdAt: ago(60 * 24 * 40), lastUsed: ago(60 * 51), env: 'staging' }
];
const members: Member[] = [
  { id: 'm1', name: 'Priya Nair', email: 'priya@acme.dev', role: 'admin' },
  { id: 'm2', name: 'Marcus Lee', email: 'marcus@acme.dev', role: 'approver' },
  { id: 'm3', name: 'Jules Okafor', email: 'jules@acme.dev', role: 'editor' },
  { id: 'm4', name: 'Sam Rivera', email: 'sam@acme.dev', role: 'viewer' }
];
/* The log is built from the rollouts, so every entry points at a change that is really in the list. A handful of
   edits and sign-ins are mixed in, because that is what an append-only log of a working team looks like. */
const EXTRA: [minutesAgo: number, actor: string, action: string, target: string][] = [
  [8, 'priya', 'paused rollout', 'tool-rate-limit v3'],
  [64, 'marcus', 'edited rule', 'pii-in-results v10'],
  [120, 'jules', 'created rule version', 'escalate-angry v3'],
  [186, 'sam', 'signed in', 'console'],
  [240, 'priya', 'added member', 'sam@acme.dev as viewer'],
  [60 * 7, 'marcus', 'created SDK key', 'CI smoke tests'],
  [60 * 13, 'jules', 'edited rule', 'no-competitor-talk v6'],
  [60 * 29, 'controller', 'held for approval', 'crm.refund, 9,400 by refund-handler'],
  [60 * 33, 'priya', 'approved', 'crm.refund, 9,400 by refund-handler'],
  [60 * 45, 'marcus', 'revoked SDK key', 'old laptop'],
  [60 * 58, 'jules', 'changed role', 'marcus@acme.dev to approver'],
  [60 * 88, 'priya', 'edited rule', 'attachment-scan v2']
];
const audit: AuditEntry[] = [
  ...rollouts.flatMap((r, i): AuditEntry[] => {
    const tgt = `${r.policyKey} v${r.toVersion}`;
    const out: AuditEntry[] = [{ id: `a${i}s`, ts: r.startedAt, actor: r.author, action: 'started rollout', target: tgt }];
    if (r.status === 'completed') out.push({ id: `a${i}c`, ts: r.updatedAt, actor: 'controller', action: 'completed rollout', target: tgt });
    if (r.status === 'rolled_back') out.push({ id: `a${i}r`, ts: r.updatedAt, actor: 'controller', action: 'rolled back', target: tgt });
    if (r.status === 'paused') out.push({ id: `a${i}p`, ts: r.updatedAt, actor: r.author, action: 'paused rollout', target: tgt });
    return out;
  }),
  ...EXTRA.map(([m, actor, action, target], i): AuditEntry => ({ id: `x${i}`, ts: ago(m), actor, action, target }))
].sort((a, b) => b.ts.localeCompare(a.ts));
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
  decisions24h: 1_284_903, blocked24h: 41_220, heldForApproval: 3, agentsConnected: agents.filter(a => a.connected).length, agentsTotal: agents.length,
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
