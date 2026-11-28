-- Local sharing (Phase 6): SMB and NFS exports rendered from this table.
CREATE TABLE shares(
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  protocol TEXT NOT NULL CHECK(protocol IN ('smb','nfs')),
  path TEXT NOT NULL,
  comment TEXT NOT NULL DEFAULT '',
  read_only INTEGER NOT NULL DEFAULT 1,
  guest_ok INTEGER NOT NULL DEFAULT 0,
  browseable INTEGER NOT NULL DEFAULT 1,
  time_machine INTEGER NOT NULL DEFAULT 0,
  recycle_bin INTEGER NOT NULL DEFAULT 1,
  valid_users TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(valid_users)),
  valid_groups TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(valid_groups)),
  hosts_allow TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(hosts_allow)),
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL);
