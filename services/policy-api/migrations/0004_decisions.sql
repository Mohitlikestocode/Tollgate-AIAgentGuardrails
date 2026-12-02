-- The decision log: one row per check, whether it was enforced or only watched (shadow).
-- Rows hold facts about the call, never its arguments or results, so no personal data lands here.
-- Lite mode keeps decisions in Postgres. Scale mode moves them to ClickHouse behind the same interface (ADR 0004).
--
-- TODO(phase-3): monthly partitions and a retention job. For now everything lands in the default partition.
CREATE TABLE decisions (
    id             bigserial,
    time           timestamptz NOT NULL DEFAULT now(),
    tenant_id      uuid NOT NULL REFERENCES tenants(id),
    environment_id uuid NOT NULL,
    agent_id       text NOT NULL CHECK (char_length(agent_id) <= 200),
    tool           text NOT NULL CHECK (char_length(tool) <= 200),
    phase          text NOT NULL CHECK (phase IN ('request', 'response')),
    rule           text NOT NULL CHECK (char_length(rule) <= 500),
    version        integer NOT NULL CHECK (version >= 0),
    mode           text NOT NULL CHECK (mode IN ('enforce', 'shadow')),
    outcome        text NOT NULL CHECK (outcome IN ('allow', 'deny', 'redact', 'escalate')),
    reason         text NOT NULL DEFAULT '' CHECK (char_length(reason) <= 100),
    latency_us     bigint NOT NULL CHECK (latency_us >= 0),
    trace_id       text NOT NULL DEFAULT '' CHECK (char_length(trace_id) <= 64),
    PRIMARY KEY (id, time),
    FOREIGN KEY (tenant_id, environment_id) REFERENCES environments (tenant_id, id)
) PARTITION BY RANGE (time);

CREATE TABLE decisions_default PARTITION OF decisions DEFAULT;

CREATE INDEX decisions_by_env_time ON decisions (tenant_id, environment_id, time DESC);
CREATE INDEX decisions_by_env_id ON decisions (tenant_id, environment_id, id);

-- Append only, like the audit log.
CREATE TRIGGER decisions_no_change BEFORE UPDATE OR DELETE ON decisions
    FOR EACH ROW EXECUTE FUNCTION refuse_change();
CREATE TRIGGER decisions_no_truncate BEFORE TRUNCATE ON decisions
    FOR EACH STATEMENT EXECUTE FUNCTION refuse_change();

ALTER TABLE decisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE decisions FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON decisions
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

-- Gateways send decisions to the relay, which writes them as the tg_relay role. It can add rows and
-- nothing else here: it cannot read them back. The relay sets tenant and environment from the SDK key.
GRANT INSERT ON decisions TO tg_relay;
GRANT USAGE ON SEQUENCE decisions_id_seq TO tg_relay;
CREATE POLICY relay_insert_decisions ON decisions FOR INSERT TO tg_relay WITH CHECK (true);
