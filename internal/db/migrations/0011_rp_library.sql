-- Personal reading list of Repo-Papers (docs/modules/repo-papers.md §7): links, repositories and papers saved by one
-- account, with a note and tags. Items are private to their owner; username is the Yubeos account.
CREATE TABLE rp_library(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  username TEXT NOT NULL,
  title TEXT NOT NULL,
  url TEXT NOT NULL,
  note TEXT NOT NULL DEFAULT '',
  tags TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT 'link' CHECK (kind IN ('link','repo','paper')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL);

CREATE INDEX idx_rp_library_user ON rp_library(username);
