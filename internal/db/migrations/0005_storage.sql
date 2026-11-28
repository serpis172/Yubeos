-- Disk Manager metadata (Phase 5): aliases and tags live in the database, never on the device.
CREATE TABLE disk_meta(
  disk_id TEXT PRIMARY KEY,
  alias TEXT NOT NULL DEFAULT '' CHECK(length(alias) <= 40),
  tags TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(tags)),
  updated_at INTEGER NOT NULL
);
