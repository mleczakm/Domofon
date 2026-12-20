-- E5: backup records for the diagnostics (B22). Additive only.
CREATE TABLE backup_runs (
    id    INTEGER PRIMARY KEY,
    at    TEXT    NOT NULL,
    bytes INTEGER NOT NULL DEFAULT 0,
    files INTEGER NOT NULL DEFAULT 0
);

-- B24: the list of a community's issues by activity, and notifications of a person
CREATE INDEX IF NOT EXISTS issues_tenant_activity ON issues (tenant_id, last_activity_at DESC);
CREATE INDEX IF NOT EXISTS outbox_tenant_status ON outbox (tenant_id, status, next_attempt_at);
