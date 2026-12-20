-- Manager-originated issues and per-community opt-in for their notifications.
ALTER TABLE issues ADD COLUMN source TEXT NOT NULL DEFAULT 'resident' CHECK (source IN ('resident', 'manager'));
ALTER TABLE memberships ADD COLUMN follow_manager INTEGER NOT NULL DEFAULT 0 CHECK (follow_manager IN (0, 1));
ALTER TABLE memberships ADD COLUMN email_manager INTEGER NOT NULL DEFAULT 0 CHECK (email_manager IN (0, 1));

-- A non-login system author preserves the existing non-null issue author foreign key without
-- attributing a manager's message to a real resident or administrator.
CREATE TABLE manager_issue_authors (
    tenant_id INTEGER PRIMARY KEY REFERENCES tenants (id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL UNIQUE REFERENCES users (id)
);
