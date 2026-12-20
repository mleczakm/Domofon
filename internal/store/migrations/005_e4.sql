-- E4: digest, push, invitations, setup checks, demo, announcements. Additive only.

-- B16: daily digest instead of immediate e-mail, per community
ALTER TABLE memberships ADD COLUMN digest TEXT NOT NULL DEFAULT 'off' CHECK (digest IN ('off', 'daily'));
ALTER TABLE memberships ADD COLUMN digest_hour INTEGER NOT NULL DEFAULT 8 CHECK (digest_hour BETWEEN 6 AND 20);

CREATE TABLE digest_items (
    id         INTEGER PRIMARY KEY,
    tenant_id  INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    issue_id   INTEGER REFERENCES issues (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL,
    text       TEXT    NOT NULL,
    dedupe_key TEXT    NOT NULL DEFAULT '',
    created_at TEXT    NOT NULL,
    sent_at    TEXT
);
CREATE UNIQUE INDEX digest_items_dedupe ON digest_items (user_id, tenant_id, dedupe_key) WHERE dedupe_key != '';
CREATE INDEX digest_items_open ON digest_items (user_id, tenant_id) WHERE sent_at IS NULL;
