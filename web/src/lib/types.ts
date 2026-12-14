/* Shared types. These mirror the REST/JSON surface in PLAN.md section 6 (camelCase JSON).
   The backend OpenAPI file should generate these later; until then this file is the contract. */

export type Env = 'dev' | 'staging' | 'prod';

export type Decision = 'allow' | 'deny' | 'redact' | 'escalate';
export type FailureMode = 'open' | 'closed';
export type GuardrailType = 'content_rule' | 'tool_permission' | 'prompt_injection' | 'budget';

export type RolloutStatus =
  | 'draft' | 'shadow' | 'canary' | 'paused' | 'completed' | 'rolled_back';

/** A step is "shadow" or a percentage of agents. */
export type RolloutStep = 'shadow' | 1 | 5 | 25 | 100;

export type GateStatus = 'pass' | 'fail' | 'waiting';
export interface GateResult {
  metric: string;          // e.g. block_rate_delta
  label: string;           // plain-language label shown in the UI
  value: number | null;    // null = not enough data yet ("waiting", never a pass)
  limit: number;           // threshold
  unit: string;            // '%', 'pt', 'ms'
  direction: 'max' | 'min';
  status: GateStatus;
}

export interface Rollout {
  id: string;
  env: Env;
  policyKey: string;
  title: string;           // plain-language change title
  summary: string;
  fromVersion: number;
  toVersion: number;
  status: RolloutStatus;
  steps: RolloutStep[];
  stepIndex: number;
  generation: number;      // increments on every transition (idempotency)
  startedAt: string;       // ISO
  updatedAt: string;
  author: string;
  nextStepEta?: string;    // ISO, only while canary
  gates: GateResult[];
  agentsTotal: number;
  agentsOnNew: number;
}

export interface Disagreement {
  id: string;
  ts: string;
  agent: string;
  tool: string;
  what: string;            // plain description
  oldDecision: Decision;
  newDecision: Decision;
}

export interface ImpactGroup {
  agent: string;
  tool: string;
  phase: 'request' | 'response';
  oldDecision: Decision;
  newDecision: Decision;
  calls: number;
}

export interface Impact {
  compared: number;        // calls both versions checked
  changed: number;
  newlyBlocked: number;
  newlyAllowed: number;
  otherChanges: number;
  groups: ImpactGroup[];
}

export interface RolloutEvent {
  id: string;
  ts: string;
  kind: 'started' | 'step_advanced' | 'gate_failed' | 'paused' | 'resumed' | 'rolled_back' | 'completed';
  actor: string;           // person or "controller"
  message: string;
}

export interface PolicyVersion {
  version: number;
  author: string;
  createdAt: string;
  hash: string;
  note: string;
  spec: string;            // YAML
}
export interface Policy {
  key: string;
  title: string;           // plain name
  description: string;
  type: GuardrailType;
  failureMode: FailureMode;
  activeVersion: number;
  versions: PolicyVersion[];
  activeRolloutId?: string;
  firesLast7d: number;
}
export interface ValidationIssue { line: number; severity: 'error' | 'warning'; message: string }
export interface ValidationResult { ok: boolean; issues: ValidationIssue[] }
export interface PreviewResult { evaluated: number; wouldBlock: number; wouldRedact: number; newlyBlockedAgents: string[] }

export interface Suspect {
  changeId: string;
  policyKey: string;
  label: string;
  score: number;           // 0..1 from the ranker
  reason: string;
  changedAt: string;
}
export interface Incident {
  id: string;
  title: string;
  summary: string;
  severity: 'low' | 'medium' | 'high';
  startedAt: string;
  metricLabel: string;
  series: number[];        // evenly spaced points for the sparkline
  changeMarkerIndex: number;
  suspects: Suspect[];
  status: 'open' | 'resolved';
  rankedBy?: 'model' | 'rule'; // live API only: whether the trained ranker or the simple fallback ordered the suspects
}

export interface Agent {
  id: string;
  name: string;
  group: string;
  gateway: string;
  connected: boolean;
  lastSeen: string;
  bundleVersion: number;
  onNewRule: boolean;
}
export interface SdkKey { id: string; name: string; prefix: string; createdAt: string; lastUsed: string | null; env: Env }
export interface Member { id: string; name: string; email: string; role: 'viewer' | 'editor' | 'approver' | 'admin' }
export interface AuditEntry { id: string; ts: string; actor: string; action: string; target: string }

/* Stream events (PLAN.md section 6). Frontend consumes rollout updates over SSE. */
export type RolloutStreamEvent =
  | { type: 'snapshot'; rollout: Rollout }
  | { type: 'delta'; rollout: Partial<Rollout> & { id: string } }
  | { type: 'ping'; ts: string }
  | { type: 'reset'; reason: string };

export type StreamState = 'connecting' | 'live' | 'reconnecting' | 'stale';

export interface ApiErrorBody { code: string; message: string; request_id: string }
export class ApiError extends Error {
  constructor(public body: ApiErrorBody, public status: number) { super(body.message); }
}

/** Numbers for the Home page. Backend: GET /v1/overview?env= */
export interface Overview {
  decisions24h: number;
  blocked24h: number;
  heldForApproval: number;
  agentsConnected: number;
  agentsTotal: number;
  decisionsSeries: number[];   // 24 hourly points
  blockedSeries: number[];
  user: { name: string; role: string };
  workspace: string;
}
