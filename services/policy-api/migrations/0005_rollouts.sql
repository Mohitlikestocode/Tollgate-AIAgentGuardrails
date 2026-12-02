-- Rollouts: one version of one rule moving through shadow, percent steps and completion (ADR 0014).

CREATE TABLE rollouts (
    id                   uuid PRIMARY KEY,
    tenant_id            uuid NOT NULL REFERENCES tenants(id),
    environment_id       uuid NOT NULL,
    guardrail_id         uuid NOT NULL,
    -- The version enforced when the rollout started, or null if the rule was never enforced here.
    from_version         integer CHECK (from_version > 0),
    to_version           integer NOT NULL CHECK (to_version > 0),
    -- 'shadow' or a whole percent, in order, ending in 100.
    steps                text[] NOT NULL CHECK (cardinality(steps) BETWEEN 1 AND 12),
    step_index           integer NOT NULL DEFAULT 0 CHECK (step_index >= 0),
    status               text NOT NULL CHECK (status IN ('shadow', 'canary', 'paused', 'completed', 'rolled_back')),
    -- Raised by one on every change of state, so a repeated command cannot skip a step.
    generation           integer NOT NULL DEFAULT 1,
    min_samples          integer NOT NULL CHECK (min_samples > 0),
    min_duration_seconds integer NOT NULL CHECK (min_duration_seconds >= 0),
    -- The gates of the candidate version, copied at the start so the rules of the game do not change mid-rollout.
    gates                jsonb NOT NULL,
    author               text NOT NULL,
    -- When the current step began. Statistics only look at decisions after this time.
    step_started_at      timestamptz NOT NULL DEFAULT now(),
    started_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    finished_at          timestamptz,
    finish_reason        text,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, environment_id) REFERENCES environments (tenant_id, id),
    FOREIGN KEY (tenant_id, guardrail_id) REFERENCES guardrails (tenant_id, id)
);

-- At most one active rollout per rule per environment.
CREATE UNIQUE INDEX rollouts_one_active ON rollouts (environment_id, guardrail_id)
    WHERE status IN ('shadow', 'canary', 'paused');
CREATE INDEX rollouts_by_env ON rollouts (tenant_id, environment_id, started_at DESC);

-- What happened, in order. Append only.
CREATE TABLE rollout_events (
    id         bigserial PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants(id),
    rollout_id uuid NOT NULL,
    time       timestamptz NOT NULL DEFAULT now(),
    kind       text NOT NULL CHECK (kind IN ('started', 'step_advanced', 'gate_failed', 'paused', 'resumed', 'rolled_back', 'completed', 'promoted')),
    actor      text NOT NULL,
    message    text NOT NULL,
    detail     jsonb NOT NULL DEFAULT '{}'::jsonb,
    FOREIGN KEY (tenant_id, rollout_id) REFERENCES rollouts (tenant_id, id)
);
CREATE INDEX rollout_events_by_rollout ON rollout_events (rollout_id, id);

-- The latest answer of the judge for each gate at each step. Append only.
CREATE TABLE gate_results (
    id               bigserial PRIMARY KEY,
    tenant_id        uuid NOT NULL REFERENCES tenants(id),
    rollout_id       uuid NOT NULL,
    step_index       integer NOT NULL,
    evaluated_at     timestamptz NOT NULL DEFAULT now(),
    metric           text NOT NULL,
    status           text NOT NULL CHECK (status IN ('pass', 'fail', 'waiting')),
    -- The estimated difference, or null when there is not enough data.
    value            double precision,
    "limit"          double precision NOT NULL,
    direction        text NOT NULL CHECK (direction IN ('max', 'min')),
    canary_samples   integer NOT NULL,
    baseline_samples integer NOT NULL,
    detail           jsonb NOT NULL DEFAULT '{}'::jsonb,
    FOREIGN KEY (tenant_id, rollout_id) REFERENCES rollouts (tenant_id, id)
);
CREATE INDEX gate_results_by_rollout ON gate_results (rollout_id, id DESC);

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['rollout_events', 'gate_results']
    LOOP
        EXECUTE format('CREATE TRIGGER %I BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION refuse_change()', t || '_no_change', t);
        EXECUTE format('CREATE TRIGGER %I BEFORE TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION refuse_change()', t || '_no_truncate', t);
    END LOOP;
    FOREACH t IN ARRAY ARRAY['rollouts', 'rollout_events', 'gate_results']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format($p$CREATE POLICY tenant_isolation ON %I
            USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
            WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)$p$, t);
    END LOOP;
END $$;

-- The judge compares candidate and baseline decisions that belong to the same call (same trace id).
CREATE INDEX decisions_by_trace ON decisions (tenant_id, environment_id, trace_id, time);
CREATE INDEX decisions_by_rule ON decisions (tenant_id, environment_id, rule, version, time);
