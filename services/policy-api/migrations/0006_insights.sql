-- Change Insights: changes that did not come from a Tollgate rollout, and the incidents Tollgate found (ADR 0017).

-- A change made elsewhere (a deploy, a config edit, a Terraform apply, a model release) that someone reported with
-- POST /v1/changes. Rollouts are read from the rollouts table and are not copied here.
CREATE TABLE change_events (
    id          uuid PRIMARY KEY,
    tenant_id   uuid NOT NULL REFERENCES tenants(id),
    environment text NOT NULL CHECK (environment IN ('dev', 'staging', 'prod')),
    kind        text NOT NULL CHECK (kind IN ('model_version', 'deploy', 'config', 'terraform')),
    label       text NOT NULL CHECK (char_length(label) BETWEEN 1 AND 200),
    changed_at  timestamptz NOT NULL,
    -- Which calls the change can touch: {"agents": ["support-"], "rules": ["refund-limit"]}. Empty means all of them.
    scope       jsonb NOT NULL DEFAULT '{}'::jsonb,
    source      text NOT NULL DEFAULT '' CHECK (char_length(source) <= 100),
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id)
);
CREATE INDEX change_events_by_env_time ON change_events (tenant_id, environment, changed_at DESC);

CREATE TABLE incidents (
    id                  uuid PRIMARY KEY,
    tenant_id           uuid NOT NULL REFERENCES tenants(id),
    environment         text NOT NULL CHECK (environment IN ('dev', 'staging', 'prod')),
    metric              text NOT NULL CHECK (metric IN ('block_rate')),
    title               text NOT NULL,
    summary             text NOT NULL,
    severity            text NOT NULL CHECK (severity IN ('low', 'medium', 'high')),
    status              text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'resolved')),
    started_at          timestamptz NOT NULL,
    detected_at         timestamptz NOT NULL DEFAULT now(),
    resolved_at         timestamptz,
    -- Block rate in percent, one point for each 5 minutes, oldest first.
    series              jsonb NOT NULL,
    change_marker_index integer NOT NULL DEFAULT 0,
    suspects            jsonb NOT NULL,
    -- 'model' when the trained ranker ordered the suspects, 'rule' when only the simple fallback was available.
    ranked_by           text NOT NULL CHECK (ranked_by IN ('model', 'rule')),
    evidence            jsonb NOT NULL DEFAULT '[]'::jsonb,
    UNIQUE (tenant_id, id)
);
CREATE INDEX incidents_by_env ON incidents (tenant_id, environment, started_at DESC);
-- At most one open incident for each environment and metric.
CREATE UNIQUE INDEX incidents_one_open ON incidents (tenant_id, environment, metric) WHERE status = 'open';

-- Reported changes cannot be edited or removed, like the audit log.
CREATE TRIGGER change_events_no_change BEFORE UPDATE OR DELETE ON change_events FOR EACH ROW EXECUTE FUNCTION refuse_change();
CREATE TRIGGER change_events_no_truncate BEFORE TRUNCATE ON change_events FOR EACH STATEMENT EXECUTE FUNCTION refuse_change();

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['change_events', 'incidents']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format($p$CREATE POLICY tenant_isolation ON %I
            USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
            WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)$p$, t);
    END LOOP;
END $$;
