-- Tollgate core schema, Phase 1.
-- Forward only. Every table has tenant_id and row-level security (ADR 0007).
-- Tables for rollouts, incidents and members arrive in later phases. TODO(phase-2).
--
-- Cross-tenant readers: the relay must find an SDK key before it knows the tenant, and it
-- reads the outbox for every tenant. RLS hides those rows from a normal session, so they
-- need a narrow SECURITY DEFINER function or a dedicated role. TODO(phase-1): migration 0003,
-- before the relay is built. Also TODO(phase-2): a non-owner app role without TRUNCATE rights.

CREATE TABLE tenants (
    id         uuid PRIMARY KEY,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Seed the default tenant for Lite mode (single tenant). Done before RLS is switched on.
INSERT INTO tenants (id, name) VALUES ('00000000-0000-0000-0000-000000000001', 'default');

-- Child tables point at (tenant_id, id), not just id, so a row can never reference
-- a parent that belongs to another tenant.
CREATE TABLE projects (
    id         uuid PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants(id),
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, name)
);

CREATE TABLE environments (
    id          uuid PRIMARY KEY,
    tenant_id   uuid NOT NULL REFERENCES tenants(id),
    project_id  uuid NOT NULL,
    name        text NOT NULL CHECK (name IN ('dev', 'staging', 'prod')),
    -- Last bundle version handed out. Raised under a row lock, so versions never repeat.
    bundle_seq  bigint NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (project_id, name),
    FOREIGN KEY (tenant_id, project_id) REFERENCES projects (tenant_id, id)
);

-- Keys are stored as SHA-256 hashes. Only the prefix can be shown again.
CREATE TABLE sdk_keys (
    id             uuid PRIMARY KEY,
    tenant_id      uuid NOT NULL REFERENCES tenants(id),
    environment_id uuid NOT NULL,
    name           text NOT NULL,
    prefix         text NOT NULL,
    key_hash       bytea NOT NULL UNIQUE,
    created_at     timestamptz NOT NULL DEFAULT now(),
    revoked_at     timestamptz,
    FOREIGN KEY (tenant_id, environment_id) REFERENCES environments (tenant_id, id)
);

-- A rule key is unique across the tenant, because cohort assignment hashes the key alone.
CREATE TABLE guardrails (
    id         uuid PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants(id),
    project_id uuid NOT NULL,
    key        text NOT NULL,
    type       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, key),
    FOREIGN KEY (tenant_id, project_id) REFERENCES projects (tenant_id, id)
);

-- Versions are immutable. The triggers below refuse any update, delete or truncate.
CREATE TABLE guardrail_versions (
    id           uuid PRIMARY KEY,
    tenant_id    uuid NOT NULL REFERENCES tenants(id),
    guardrail_id uuid NOT NULL,
    version      integer NOT NULL CHECK (version > 0),
    spec_yaml    text NOT NULL,
    spec_json    jsonb NOT NULL,
    content_hash text NOT NULL,
    author       text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (guardrail_id, version),
    FOREIGN KEY (tenant_id, guardrail_id) REFERENCES guardrails (tenant_id, id)
);

CREATE FUNCTION refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% on % is not allowed: rows are append only', TG_OP, TG_TABLE_NAME;
END $$;

-- One signed bundle per environment per version. Version numbers only go up.
CREATE TABLE bundles (
    id             uuid PRIMARY KEY,
    tenant_id      uuid NOT NULL REFERENCES tenants(id),
    environment_id uuid NOT NULL,
    version        bigint NOT NULL CHECK (version > 0 AND version < 9007199254740992),
    hash           text NOT NULL,
    signature      text NOT NULL,
    body           bytea NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (environment_id, version),
    FOREIGN KEY (tenant_id, environment_id) REFERENCES environments (tenant_id, id)
);

-- Append only record of who did what.
CREATE TABLE audit_log (
    id         bigserial PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants(id),
    actor      text NOT NULL,
    action     text NOT NULL,
    target     text NOT NULL,
    detail     jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Events waiting to be published. Written in the same transaction as the change (outbox pattern).
CREATE TABLE outbox (
    id           bigserial PRIMARY KEY,
    tenant_id    uuid NOT NULL REFERENCES tenants(id),
    topic        text NOT NULL,
    payload      jsonb NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz
);
CREATE INDEX outbox_unpublished ON outbox (id) WHERE published_at IS NULL;

-- Wake listeners when an event is written. The relay reads the row by id.
CREATE FUNCTION outbox_notify() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('tollgate_outbox', NEW.id::text);
    RETURN NEW;
END $$;

CREATE TRIGGER outbox_after_insert
    AFTER INSERT ON outbox
    FOR EACH ROW EXECUTE FUNCTION outbox_notify();

-- Append-only tables: block UPDATE, DELETE and TRUNCATE.
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['guardrail_versions', 'bundles', 'audit_log']
    LOOP
        EXECUTE format('CREATE TRIGGER %I BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION refuse_change()', t || '_no_change', t);
        EXECUTE format('CREATE TRIGGER %I BEFORE TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION refuse_change()', t || '_no_truncate', t);
    END LOOP;
END $$;

-- Row-level security. The app sets `SET LOCAL app.tenant_id = '<uuid>'` per transaction.
-- FORCE makes the rule apply to the table owner too. Superusers still bypass it, so the
-- app must never connect as a superuser.
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['projects','environments','sdk_keys','guardrails','guardrail_versions','bundles','audit_log','outbox']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format($p$CREATE POLICY tenant_isolation ON %I
            USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
            WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)$p$, t);
    END LOOP;
END $$;

-- The tenants table itself: a session sees only its own tenant.
ALTER TABLE tenants ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenants FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON tenants
    USING (id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
