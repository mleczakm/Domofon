-- Files live in the database: one place to back up and restore, written together with their rows.
-- Older attachments keep their storage_key and are still read from the files folder.
ALTER TABLE attachments ADD COLUMN data BLOB;
CREATE TABLE tenant_covers (
    tenant_id INTEGER NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    size      TEXT    NOT NULL CHECK (size IN ('large', 'small')),
    data      BLOB    NOT NULL,
    PRIMARY KEY (tenant_id, size)
);
