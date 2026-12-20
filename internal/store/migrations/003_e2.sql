-- E2: administrative change log (B10), attempt limits (B08), resubmitted memberships (B08).

CREATE TABLE admin_log (
    id             INTEGER PRIMARY KEY,
    tenant_id      INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    actor_id       INTEGER REFERENCES users (id) ON DELETE SET NULL,
    actor_name     TEXT    NOT NULL DEFAULT '',
    action         TEXT    NOT NULL,
    target_user_id INTEGER REFERENCES users (id) ON DELETE SET NULL,
    target_name    TEXT    NOT NULL DEFAULT '',
    -- short technical text such as "unit 12 -> 14"; never the content of a message or a private issue
    detail         TEXT    NOT NULL DEFAULT '',
    created_at     TEXT    NOT NULL
);
CREATE INDEX admin_log_tenant ON admin_log (tenant_id, id DESC);

ALTER TABLE memberships ADD COLUMN resubmitted_at TEXT;

-- one row per counted event (verification mail resent, message to the administrators)
CREATE TABLE throttle (
    id   INTEGER PRIMARY KEY,
    kind TEXT NOT NULL,
    key  TEXT NOT NULL,
    at   TEXT NOT NULL
);
CREATE INDEX throttle_key ON throttle (kind, key, at);
