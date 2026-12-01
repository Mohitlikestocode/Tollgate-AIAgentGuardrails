-- Replays the first result when a write is retried with the same Idempotency-Key (SPEC Part E).
-- A row is created first with no status ("in progress"), then filled in inside the same
-- transaction as the write, so a crash leaves nothing half done.
CREATE TABLE idempotency_keys (
    tenant_id     uuid NOT NULL REFERENCES tenants(id),
    key           text NOT NULL CHECK (char_length(key) BETWEEN 1 AND 255),
    -- Hash of method, path and body, so one key cannot be reused for a different request.
    request_hash  text NOT NULL,
    status_code   integer,
    -- Plain text, not jsonb, so a replay returns the exact bytes of the first answer.
    response_body text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, key)
);
CREATE INDEX idempotency_keys_age ON idempotency_keys (created_at);

ALTER TABLE idempotency_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE idempotency_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON idempotency_keys
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
