-- The look of a community: a cover photo (its version names the stored files) and the palette found in it.
ALTER TABLE tenants ADD COLUMN cover_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tenants ADD COLUMN theme TEXT NOT NULL DEFAULT '';
