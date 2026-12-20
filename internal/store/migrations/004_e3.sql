-- +nofk
-- E3: issue lifecycle (in_progress, resolved, history of transitions), location of an issue.
-- Runs with foreign keys off because the issues table is rebuilt for its new status CHECK; the runner checks
-- foreign_key_check before commit. Nothing is deleted: every column is copied.

CREATE TABLE issues_new (
    id               INTEGER PRIMARY KEY,
    tenant_id        INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    number           INTEGER NOT NULL,
    author_id        INTEGER NOT NULL REFERENCES users (id),
    title            TEXT    NOT NULL,
    category         TEXT    NOT NULL,
    visibility       TEXT    NOT NULL DEFAULT 'all' CHECK (visibility IN ('all', 'private')),
    status           TEXT    NOT NULL DEFAULT 'waiting' CHECK (status IN ('scheduled', 'waiting', 'answered', 'in_progress', 'resolved', 'closed')),
    created_at       TEXT    NOT NULL,
    last_activity_at TEXT    NOT NULL,
    -- date (YYYY-MM-DD) by which the manager declared to act; '' when none
    declared_on      TEXT    NOT NULL DEFAULT '',
    resolution_note  TEXT    NOT NULL DEFAULT '',
    resolved_at      TEXT,
    reopened_count   INTEGER NOT NULL DEFAULT 0,
    -- where in the building ("klatka B, piwnica"); optional
    location         TEXT    NOT NULL DEFAULT '',
    UNIQUE (tenant_id, number)
);
INSERT INTO issues_new (id, tenant_id, number, author_id, title, category, visibility, status, created_at, last_activity_at)
    SELECT id, tenant_id, number, author_id, title, category, visibility, status, created_at, last_activity_at FROM issues;
DROP TABLE issues;
ALTER TABLE issues_new RENAME TO issues;

-- every change of status, with who and why
CREATE TABLE issue_transitions (
    id          INTEGER PRIMARY KEY,
    tenant_id   INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    issue_id    INTEGER NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    from_status TEXT    NOT NULL,
    to_status   TEXT    NOT NULL,
    actor_id    INTEGER REFERENCES users (id) ON DELETE SET NULL,
    actor_label TEXT    NOT NULL DEFAULT '',
    -- manual, author_confirmed, reply_after_resolved, message_after_resolved, reopened
    reason      TEXT    NOT NULL DEFAULT 'manual',
    note        TEXT    NOT NULL DEFAULT '',
    declared_on TEXT    NOT NULL DEFAULT '',
    entry_id    INTEGER REFERENCES entries (id) ON DELETE SET NULL,
    created_at  TEXT    NOT NULL
);
CREATE INDEX issue_transitions_issue ON issue_transitions (issue_id, id);

-- existing history: one line per issue so the story starts somewhere
INSERT INTO issue_transitions (tenant_id, issue_id, from_status, to_status, reason, created_at)
    SELECT tenant_id, id, '', status, 'manual', created_at FROM issues;

-- B13: files attached to a message. The bytes live on disk (FILES_DIR), the row says whose they are.
CREATE TABLE attachments (
    id          INTEGER PRIMARY KEY,
    tenant_id   INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    issue_id    INTEGER REFERENCES issues (id) ON DELETE CASCADE,
    entry_id    INTEGER REFERENCES entries (id) ON DELETE CASCADE,
    uploader_id INTEGER REFERENCES users (id) ON DELETE SET NULL,
    -- uploaded by a member, received from the manager
    origin      TEXT    NOT NULL DEFAULT 'upload' CHECK (origin IN ('upload', 'inbound')),
    -- pending: uploaded, not yet used in a message; attached: part of a message; skipped: received but not stored
    state       TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'attached', 'skipped')),
    skip_reason TEXT    NOT NULL DEFAULT '',
    name        TEXT    NOT NULL,
    mime        TEXT    NOT NULL DEFAULT '',
    size        INTEGER NOT NULL DEFAULT 0,
    sha256      TEXT    NOT NULL DEFAULT '',
    storage_key TEXT    NOT NULL DEFAULT '',
    created_at  TEXT    NOT NULL
);
CREATE INDEX attachments_entry ON attachments (entry_id);
CREATE INDEX attachments_pending ON attachments (state, created_at);

-- B14: how many working days of silence before a reminder; where an escalation goes
ALTER TABLE tenants ADD COLUMN reminder_days TEXT NOT NULL DEFAULT '3,7,14,30';
ALTER TABLE tenants ADD COLUMN escalation_email TEXT NOT NULL DEFAULT '';

-- one reminder per threshold per waiting period: the anchor is the message the manager has not answered
CREATE TABLE reminders (
    id         INTEGER PRIMARY KEY,
    tenant_id  INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    issue_id   INTEGER NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    anchor_id  INTEGER NOT NULL,
    threshold  INTEGER NOT NULL,
    outcome    TEXT    NOT NULL DEFAULT '',
    created_at TEXT    NOT NULL,
    UNIQUE (issue_id, anchor_id, threshold)
);

-- B15: unfinished text, per person and community, saved on the server
CREATE TABLE drafts (
    id         INTEGER PRIMARY KEY,
    tenant_id  INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    scope      TEXT    NOT NULL,
    data       TEXT    NOT NULL,
    version    INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT    NOT NULL,
    UNIQUE (tenant_id, user_id, scope)
);

-- B15: a form carries a token; the first POST with it wins and a repeat gets the same answer
CREATE TABLE submissions (
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token      TEXT    NOT NULL,
    kind       TEXT    NOT NULL,
    -- what was submitted, so that a token used again for different content is noticed
    fingerprint TEXT   NOT NULL DEFAULT '',
    issue_id   INTEGER,
    entry_id   INTEGER,
    created_at TEXT    NOT NULL,
    PRIMARY KEY (user_id, token)
);
