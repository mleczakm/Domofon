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

-- B17: Web Push devices of a person (the browser profile that agreed to notifications)
CREATE TABLE push_subscriptions (
    id          INTEGER PRIMARY KEY,
    user_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    endpoint    TEXT    NOT NULL UNIQUE,
    p256dh      TEXT    NOT NULL,
    auth        TEXT    NOT NULL,
    user_agent  TEXT    NOT NULL DEFAULT '',
    created_at  TEXT    NOT NULL,
    last_ok_at  TEXT,
    fail_count  INTEGER NOT NULL DEFAULT 0,
    disabled_at TEXT
);
CREATE INDEX push_user ON push_subscriptions (user_id);

-- B18: invitations (only a hash of the code is kept) and units with an optional description
CREATE TABLE invitations (
    id           INTEGER PRIMARY KEY,
    tenant_id    INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    code_hash    TEXT    NOT NULL UNIQUE,
    email        TEXT    NOT NULL DEFAULT '' COLLATE NOCASE,
    unit         TEXT    NOT NULL DEFAULT '' COLLATE NOCASE,
    note         TEXT    NOT NULL DEFAULT '',
    max_uses     INTEGER NOT NULL CHECK (max_uses BETWEEN 1 AND 500),
    uses         INTEGER NOT NULL DEFAULT 0,
    created_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at   TEXT    NOT NULL,
    expires_at   TEXT    NOT NULL,
    revoked_at   TEXT
);
CREATE INDEX invitations_tenant ON invitations (tenant_id, id);

ALTER TABLE memberships ADD COLUMN invitation_id INTEGER REFERENCES invitations (id) ON DELETE SET NULL;
ALTER TABLE units ADD COLUMN label TEXT NOT NULL DEFAULT '';

-- B19: demonstration community and the mail test of a community
ALTER TABLE tenants ADD COLUMN demo INTEGER NOT NULL DEFAULT 0;

CREATE TABLE mail_tests (
    tenant_id    INTEGER PRIMARY KEY REFERENCES tenants (id) ON DELETE CASCADE,
    to_addr      TEXT    NOT NULL,
    message_id   TEXT    NOT NULL UNIQUE,
    requested_at TEXT    NOT NULL,
    replied_at   TEXT
);

-- B20: announcements (no issue, no mail to the manager)
CREATE TABLE announcements (
    id           INTEGER PRIMARY KEY,
    tenant_id    INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    title        TEXT    NOT NULL,
    body         TEXT    NOT NULL,
    audience     TEXT    NOT NULL DEFAULT 'all' CHECK (audience IN ('all', 'owners', 'residents', 'units')),
    units_list   TEXT    NOT NULL DEFAULT '',
    pinned       INTEGER NOT NULL DEFAULT 0,
    deliver      TEXT    NOT NULL DEFAULT 'app' CHECK (deliver IN ('app', 'email')),
    state        TEXT    NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'scheduled', 'published', 'archived')),
    publish_at   TEXT,
    expires_at   TEXT,
    created_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at   TEXT    NOT NULL,
    published_at TEXT,
    edited_at    TEXT,
    archived_at  TEXT
);
CREATE INDEX announcements_tenant ON announcements (tenant_id, state, id);
