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
