-- +nofk
-- E1: delivery state of messages to the manager, outbox linked to entries, durable jobs,
-- notification de-duplication and an isolated queue for ambiguous inbound mail.
-- Runs with foreign keys off (tables are rebuilt); the runner checks foreign_key_check before commit.

CREATE TABLE entries_new (
    id           INTEGER PRIMARY KEY,
    tenant_id    INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    issue_id     INTEGER NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    kind         TEXT    NOT NULL CHECK (kind IN ('to_manager', 'manager_reply', 'comment', 'status')),
    author_id    INTEGER REFERENCES users (id) ON DELETE SET NULL,
    author_label TEXT    NOT NULL DEFAULT '',
    body         TEXT    NOT NULL,
    -- messages to the manager: scheduled -> queued -> (retrying) -> sent | failed | cancelled; other entries are 'done'
    state        TEXT    NOT NULL DEFAULT 'done' CHECK (state IN ('done', 'scheduled', 'queued', 'retrying', 'sent', 'failed', 'cancelled')),
    send_at      TEXT,
    -- set when the SMTP server accepted the message
    sent_at      TEXT,
    created_at   TEXT    NOT NULL,
    -- how we know about the delivery: '' (n/a), smtp, unknown (historic, no trace), simulated (no SMTP), manual
    delivery     TEXT    NOT NULL DEFAULT '' CHECK (delivery IN ('', 'smtp', 'unknown', 'simulated', 'manual')),
    failure_code TEXT    NOT NULL DEFAULT '',
    released_at  TEXT,
    -- counts frozen when the message is released to the queue (NULL while scheduled)
    snap_affected INTEGER,
    snap_support  INTEGER,
    snap_object   INTEGER,
    snap_conflict INTEGER
);
INSERT INTO entries_new (id, tenant_id, issue_id, kind, author_id, author_label, body, state, send_at, sent_at, created_at)
    SELECT id, tenant_id, issue_id, kind, author_id, author_label, body, state, send_at, sent_at, created_at FROM entries;
DROP TABLE entries;
ALTER TABLE entries_new RENAME TO entries;
CREATE INDEX entries_issue ON entries (issue_id, id);
CREATE INDEX entries_due ON entries (state, send_at);

CREATE TABLE outbox_new (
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
    -- pending: waits for (re)try; sending: claimed by a sender; sent: accepted by SMTP; failed: given up;
    -- unsure: the connection broke after the data was handed over, so delivery must be verified by a person;
    -- cancelled: withdrawn before sending; simulated: no SMTP configured, nothing left the server
    status          TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sending', 'sent', 'failed', 'unsure', 'cancelled', 'simulated')),
    attempts        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TEXT    NOT NULL,
    last_error      TEXT    NOT NULL DEFAULT '',
    created_at      TEXT    NOT NULL,
    sent_at         TEXT,
    entry_id        INTEGER REFERENCES entries (id) ON DELETE SET NULL,
    -- manager (correspondence), system (account mails), notice (notifications), digest
    kind            TEXT    NOT NULL DEFAULT 'notice',
    -- lower goes first: 10 account, 20 manager, 30 notice, 40 digest
    priority        INTEGER NOT NULL DEFAULT 30,
    -- mails of one thread keep their order
    thread_key      TEXT    NOT NULL DEFAULT '',
    dedupe_key      TEXT    NOT NULL DEFAULT '',
    claimed_at      TEXT,
    -- the mail is about a private issue: its subject and body stay hidden from administrators
    private         INTEGER NOT NULL DEFAULT 0
);
INSERT INTO outbox_new (id, tenant_id, to_addr, from_name, reply_to, subject, body, message_id, in_reply_to, references_hdr, status, attempts, next_attempt_at, last_error, created_at, sent_at)
    SELECT id, tenant_id, to_addr, from_name, reply_to, subject, body, message_id, in_reply_to, references_hdr, status, attempts, next_attempt_at, last_error, created_at, sent_at FROM outbox;
DROP TABLE outbox;
ALTER TABLE outbox_new RENAME TO outbox;
CREATE INDEX outbox_pending ON outbox (status, next_attempt_at);
CREATE INDEX outbox_entry ON outbox (entry_id);
CREATE UNIQUE INDEX outbox_dedupe ON outbox (dedupe_key) WHERE dedupe_key != '';

-- historic mapping: Message-ID <slug.number.mENTRY.token@domain> ties an outbox row to its entry
UPDATE outbox SET entry_id = (
        SELECT e.id FROM entries e
        JOIN issues i ON i.id = e.issue_id
        JOIN tenants t ON t.id = i.tenant_id
        WHERE e.kind = 'to_manager' AND t.id = outbox.tenant_id
          AND outbox.message_id LIKE '<' || t.slug || '.' || i.number || '.m' || e.id || '.%')
    WHERE message_id NOT LIKE '<n.%';
UPDATE outbox SET kind = 'manager', priority = 20, dedupe_key = 'entry:' || entry_id,
        thread_key = (SELECT 't' || e.tenant_id || ':i' || e.issue_id FROM entries e WHERE e.id = outbox.entry_id)
    WHERE entry_id IS NOT NULL;
UPDATE outbox SET private = 1
    WHERE entry_id IN (SELECT e.id FROM entries e JOIN issues i ON i.id = e.issue_id WHERE i.visibility = 'private');

-- sent entries: confirmed by the outbox, still queued, given up, or no trace at all (never re-sent)
UPDATE entries SET delivery = 'smtp'
    WHERE kind = 'to_manager' AND state = 'sent' AND EXISTS (SELECT 1 FROM outbox o WHERE o.entry_id = entries.id AND o.status = 'sent');
UPDATE entries SET state = 'queued', released_at = sent_at, sent_at = NULL
    WHERE kind = 'to_manager' AND state = 'sent' AND EXISTS (SELECT 1 FROM outbox o WHERE o.entry_id = entries.id AND o.status = 'pending' AND o.attempts = 0);
UPDATE entries SET state = 'retrying', released_at = sent_at, sent_at = NULL
    WHERE kind = 'to_manager' AND state = 'sent' AND EXISTS (SELECT 1 FROM outbox o WHERE o.entry_id = entries.id AND o.status = 'pending' AND o.attempts > 0);
UPDATE entries SET state = 'failed', failure_code = 'retries_exhausted', released_at = sent_at, sent_at = NULL
    WHERE kind = 'to_manager' AND state = 'sent' AND EXISTS (SELECT 1 FROM outbox o WHERE o.entry_id = entries.id AND o.status = 'failed');
UPDATE entries SET delivery = 'unknown'
    WHERE kind = 'to_manager' AND state = 'sent' AND delivery = '';
UPDATE entries SET released_at = COALESCE(released_at, sent_at) WHERE kind = 'to_manager' AND released_at IS NULL AND state IN ('sent', 'cancelled');

ALTER TABLE notifications ADD COLUMN dedupe_key TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX notifications_dedupe ON notifications (user_id, dedupe_key) WHERE dedupe_key != '';

-- inbound mail that cannot be shown to a community's admins: mentions a private issue (restricted)
-- or fits several communities (tenant_id NULL; candidates lists them for the superadmin)
ALTER TABLE inbound_mail ADD COLUMN restricted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE inbound_mail ADD COLUMN candidates TEXT NOT NULL DEFAULT '';

-- durable follow-up work that must happen once a transaction has committed
CREATE TABLE jobs (
    id         INTEGER PRIMARY KEY,
    kind       TEXT    NOT NULL,
    tenant_id  INTEGER REFERENCES tenants (id) ON DELETE CASCADE,
    ref_id     INTEGER NOT NULL,
    status     TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'done', 'failed')),
    attempts   INTEGER NOT NULL DEFAULT 0,
    run_at     TEXT    NOT NULL,
    last_error TEXT    NOT NULL DEFAULT '',
    created_at TEXT    NOT NULL,
    done_at    TEXT,
    UNIQUE (kind, ref_id)
);
CREATE INDEX jobs_due ON jobs (status, run_at);
