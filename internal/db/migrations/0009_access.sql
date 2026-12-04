-- Yubeos-native access model (docs/modules/access.md): groups of Yubeos users and inherited permission rules on file
-- roots and folders. A rule names the root by its configured absolute path, not by the per-caller rN id, so it
-- survives a configuration reorder; path '' means the whole root.
CREATE TABLE access_groups(
  name TEXT PRIMARY KEY,
  description TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL);

CREATE TABLE access_group_members(
  group_name TEXT NOT NULL REFERENCES access_groups(name) ON DELETE CASCADE,
  username TEXT NOT NULL,
  PRIMARY KEY (group_name, username));

CREATE TABLE access_rules(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  root TEXT NOT NULL,
  path TEXT NOT NULL DEFAULT '',
  subject_kind TEXT NOT NULL CHECK (subject_kind IN ('user','group')),
  subject TEXT NOT NULL,
  level TEXT NOT NULL CHECK (level IN ('view','read','write')),
  created_at INTEGER NOT NULL,
  UNIQUE (root, path, subject_kind, subject));

CREATE INDEX idx_access_rules_root ON access_rules(root);
CREATE INDEX idx_access_members_user ON access_group_members(username);
