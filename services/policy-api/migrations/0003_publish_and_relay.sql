-- Publishing and the relay's narrow cross-tenant access.

-- What an environment enforces. A rule with no enforced_version is only watched (shadow):
-- every new environment starts that way (SPEC section 8, "observe mode"), so installing
-- Tollgate never blocks anyone on day one. A rule is enforced only when someone says so, and
-- the version that is enforced never moves by itself. A newer version of an enforced rule
-- runs in shadow next to it until a person promotes it.
CREATE TABLE environment_guardrails (
    tenant_id        uuid NOT NULL REFERENCES tenants(id),
    environment_id   uuid NOT NULL,
    guardrail_id     uuid NOT NULL,
    enforced_version integer CHECK (enforced_version > 0),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (environment_id, guardrail_id),
    FOREIGN KEY (tenant_id, environment_id) REFERENCES environments (tenant_id, id),
    FOREIGN KEY (tenant_id, guardrail_id) REFERENCES guardrails (tenant_id, id)
);

ALTER TABLE environment_guardrails ENABLE ROW LEVEL SECURITY;
ALTER TABLE environment_guardrails FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON environment_guardrails
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);

-- Which signing key made a bundle, so a client knows which pinned key to check it with.
ALTER TABLE bundles ADD COLUMN key_id text NOT NULL DEFAULT '';

-- The relay has to find an SDK key before it knows the tenant, and it has to read the outbox
-- for every tenant. RLS would hide both, so the relay connects as a login role that belongs to
-- tg_relay. That role can read keys, read and mark outbox rows, and read bundles.
--
-- Be clear about what this is not: it is not a tenant wall. A relay that is compromised can read
-- every tenant's keys and, by setting app.tenant_id itself, every tenant's bundles. The wall is
-- that nothing else can: the app role is never a member of tg_relay, and policy-api refuses to
-- start if it is. See ADR 0011.
--
-- The role is created here if the migrating user may create roles. Otherwise the person who
-- runs the database creates it, and this migration says exactly how.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tg_relay') THEN
        BEGIN
            CREATE ROLE tg_relay NOLOGIN NOSUPERUSER NOBYPASSRLS;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE EXCEPTION 'The tg_relay role does not exist and this user cannot create it. As a database admin run: CREATE ROLE tg_relay NOLOGIN NOSUPERUSER NOBYPASSRLS; then restart. Give your relay login role membership with: GRANT tg_relay TO <relay_login>;';
        END;
    END IF;
END $$;

GRANT SELECT ON sdk_keys, bundles, environments TO tg_relay;
GRANT SELECT ON outbox TO tg_relay;
GRANT UPDATE (published_at) ON outbox TO tg_relay;

CREATE POLICY relay_read_keys ON sdk_keys FOR SELECT TO tg_relay USING (true);
-- At start the relay lists every environment (id and tenant) to load each one's newest bundle.
CREATE POLICY relay_read_environments ON environments FOR SELECT TO tg_relay USING (true);
CREATE POLICY relay_read_outbox ON outbox FOR SELECT TO tg_relay USING (true);
-- The relay may mark an event published, once. It may not unmark it or change anything else.
CREATE POLICY relay_mark_outbox ON outbox FOR UPDATE TO tg_relay
    USING (published_at IS NULL) WITH CHECK (published_at IS NOT NULL);
