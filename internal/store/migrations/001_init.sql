-- Domofon: initial schema. Every row that belongs to a community carries tenant_id.

CREATE TABLE tenants (
    id                     INTEGER PRIMARY KEY,
    slug                   TEXT    NOT NULL UNIQUE,
    name                   TEXT    NOT NULL,
    address                TEXT    NOT NULL DEFAULT '',
    -- comma separated; the first address is the To: of every message to the manager
    manager_emails         TEXT    NOT NULL DEFAULT '',
    -- comma separated domains whose replies are accepted besides manager_emails
    allowed_sender_domains TEXT    NOT NULL DEFAULT '',
    -- default time a message goes to the manager, so neighbours can support or object:
    -- 'workday' = 8:00 on the next working day, or 'now', '2h', '12h', '24h', '48h'
    send_delay             TEXT    NOT NULL DEFAULT 'workday',
    created_at             TEXT    NOT NULL
);

CREATE TABLE units (
    tenant_id INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    number    TEXT    NOT NULL COLLATE NOCASE,
    PRIMARY KEY (tenant_id, number)
);

CREATE TABLE users (
    id                INTEGER PRIMARY KEY,
    email             TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    first_name        TEXT    NOT NULL,
    last_name         TEXT    NOT NULL,
    password_hash     TEXT    NOT NULL,
    email_verified_at TEXT,
    is_superadmin     INTEGER NOT NULL DEFAULT 0,
    created_at        TEXT    NOT NULL
);

CREATE TABLE memberships (
    id             INTEGER PRIMARY KEY,
    tenant_id      INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id        INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    unit           TEXT    NOT NULL,
    role           TEXT    NOT NULL CHECK (role IN ('owner', 'resident', 'both')),
    status         TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'blocked')),
    is_admin       INTEGER NOT NULL DEFAULT 0,
    reject_reason  TEXT    NOT NULL DEFAULT '',
    decided_by     INTEGER REFERENCES users (id) ON DELETE SET NULL,
    decided_at     TEXT,
    -- notification preferences, per community
    follow_new     INTEGER NOT NULL DEFAULT 0,
    email_reply    INTEGER NOT NULL DEFAULT 1,
    email_new      INTEGER NOT NULL DEFAULT 0,
    email_comment  INTEGER NOT NULL DEFAULT 0,
    email_status   INTEGER NOT NULL DEFAULT 0,
    -- messages to the manager: scheduled (anyone can support/object) and sent
    notify_scheduled INTEGER NOT NULL DEFAULT 1,
    email_scheduled  INTEGER NOT NULL DEFAULT 0,
    notify_sent      INTEGER NOT NULL DEFAULT 1,
    email_sent       INTEGER NOT NULL DEFAULT 0,
    created_at     TEXT    NOT NULL,
    UNIQUE (tenant_id, user_id)
);
CREATE INDEX memberships_user ON memberships (user_id);

CREATE TABLE email_tokens (
    token_hash TEXT PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    purpose    TEXT    NOT NULL CHECK (purpose IN ('verify', 'reset')),
    tenant_id  INTEGER REFERENCES tenants (id) ON DELETE CASCADE,
    expires_at TEXT    NOT NULL,
    used_at    TEXT
);

CREATE TABLE sessions (
    id_hash    TEXT PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TEXT    NOT NULL,
    expires_at TEXT    NOT NULL
);
CREATE INDEX sessions_user ON sessions (user_id);

CREATE TABLE issues (
    id               INTEGER PRIMARY KEY,
    tenant_id        INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    number           INTEGER NOT NULL,
    author_id        INTEGER NOT NULL REFERENCES users (id),
    title            TEXT    NOT NULL,
    category         TEXT    NOT NULL,
    visibility       TEXT    NOT NULL DEFAULT 'all' CHECK (visibility IN ('all', 'private')),
    status           TEXT    NOT NULL DEFAULT 'waiting' CHECK (status IN ('scheduled', 'waiting', 'answered', 'closed')),
    created_at       TEXT    NOT NULL,
    last_activity_at TEXT    NOT NULL,
    UNIQUE (tenant_id, number)
);

CREATE TABLE entries (
    id           INTEGER PRIMARY KEY,
    tenant_id    INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    issue_id     INTEGER NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    kind         TEXT    NOT NULL CHECK (kind IN ('to_manager', 'manager_reply', 'comment', 'status')),
    author_id    INTEGER REFERENCES users (id) ON DELETE SET NULL,
    author_label TEXT    NOT NULL DEFAULT '',
    body         TEXT    NOT NULL,
    -- messages to the manager wait until send_at; other entries are 'done'
    state        TEXT    NOT NULL DEFAULT 'done' CHECK (state IN ('done', 'scheduled', 'sent', 'cancelled')),
    send_at      TEXT,
    sent_at      TEXT,
    created_at   TEXT    NOT NULL
);
CREATE INDEX entries_issue ON entries (issue_id, id);
CREATE INDEX entries_due ON entries (state, send_at);

-- neighbours support or object to a scheduled message before it is sent
CREATE TABLE reactions (
    entry_id   INTEGER NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('support', 'object')),
    reason     TEXT    NOT NULL DEFAULT '',
    created_at TEXT    NOT NULL,
    PRIMARY KEY (entry_id, user_id)
);

CREATE TABLE supporters (
    issue_id   INTEGER NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TEXT    NOT NULL,
    PRIMARY KEY (issue_id, user_id)
);

-- active = 0 keeps an explicit "do not follow" so automatic follows do not come back
CREATE TABLE subscriptions (
    issue_id INTEGER NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    user_id  INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    active   INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY (issue_id, user_id)
);

CREATE TABLE notifications (
    id         INTEGER PRIMARY KEY,
    tenant_id  INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    issue_id   INTEGER REFERENCES issues (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL,
    text       TEXT    NOT NULL,
    created_at TEXT    NOT NULL,
    read_at    TEXT
);
CREATE INDEX notifications_user ON notifications (user_id, tenant_id, read_at);

CREATE TABLE outbox (
    id              INTEGER PRIMARY KEY,
    tenant_id       INTEGER REFERENCES tenants (id) ON DELETE SET NULL,
    to_addr         TEXT    NOT NULL,
    from_name       TEXT    NOT NULL,
    reply_to        TEXT    NOT NULL DEFAULT '',
    subject         TEXT    NOT NULL,
    body            TEXT    NOT NULL,
    message_id      TEXT    NOT NULL,
    in_reply_to     TEXT    NOT NULL DEFAULT '',
    references_hdr  TEXT    NOT NULL DEFAULT '',
    status          TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed')),
    attempts        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT    NOT NULL,
    last_error      TEXT    NOT NULL DEFAULT '',
    created_at      TEXT    NOT NULL,
    sent_at         TEXT
);
CREATE INDEX outbox_pending ON outbox (status, next_attempt_at);

CREATE TABLE inbound_mail (
    id          INTEGER PRIMARY KEY,
    message_id  TEXT    NOT NULL UNIQUE,
    envelope_to TEXT    NOT NULL DEFAULT '',
    from_addr   TEXT    NOT NULL,
    subject     TEXT    NOT NULL DEFAULT '',
    body        TEXT    NOT NULL DEFAULT '',
    raw         BLOB    NOT NULL,
    tenant_id   INTEGER REFERENCES tenants (id) ON DELETE SET NULL,
    issue_id    INTEGER REFERENCES issues (id) ON DELETE SET NULL,
    status      TEXT    NOT NULL CHECK (status IN ('matched', 'unmatched', 'ignored')),
    note        TEXT    NOT NULL DEFAULT '',
    received_at TEXT    NOT NULL
);
CREATE INDEX inbound_unmatched ON inbound_mail (status, tenant_id);
