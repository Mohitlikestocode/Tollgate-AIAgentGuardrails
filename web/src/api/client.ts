import type {
  Agent, AuditEntry, Disagreement, Env, Impact, Incident, Member, Policy, PreviewResult, Rollout, RolloutEvent,
  Overview, RolloutStep, RolloutStreamEvent, SdkKey, ValidationResult
} from '../lib/types';

/** Every backend call the UI makes. mock.ts implements it with fixtures, live.ts with fetch + SSE.
    To wire the backend: make live.ts satisfy this interface. No page imports anything else for data. */
export interface TollgateApi {
  // Home
  getOverview(env: Env): Promise<Overview>;

  // Rollouts
  listRollouts(env: Env): Promise<Rollout[]>;
  getRollout(id: string): Promise<Rollout>;
  listDisagreements(rolloutId: string): Promise<Disagreement[]>;
  getImpact(rolloutId: string): Promise<Impact>;
  listRolloutEvents(rolloutId: string): Promise<RolloutEvent[]>;
  startRollout(input: { policyKey: string; version: number; steps: RolloutStep[]; env: Env }): Promise<Rollout>;
  pauseRollout(id: string): Promise<Rollout>;
  resumeRollout(id: string): Promise<Rollout>;
  rollbackRollout(id: string): Promise<Rollout>;
  promoteRollout(id: string): Promise<Rollout>;
  /** Server-sent events for one rollout. Returns an unsubscribe function. */
  watchRollout(id: string, onEvent: (e: RolloutStreamEvent) => void, onState: (s: 'live' | 'reconnecting') => void): () => void;

  // Policies
  listPolicies(env: Env): Promise<Policy[]>;
  getPolicy(key: string): Promise<Policy>;
  validatePolicy(key: string, spec: string): Promise<ValidationResult>;
  previewPolicy(key: string, spec: string): Promise<PreviewResult>;

  // Insights
  listIncidents(env: Env): Promise<Incident[]>;
  getIncident(id: string): Promise<Incident>;

  // Fleet and settings
  listAgents(env: Env): Promise<Agent[]>;
  listKeys(env: Env): Promise<SdkKey[]>;
  createKey(env: Env, name: string): Promise<{ key: SdkKey; secret: string }>;
  listMembers(): Promise<Member[]>;
  listAudit(): Promise<AuditEntry[]>;
}
