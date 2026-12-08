-- Per-source on/off switch for Repo-Papers (docs/modules/repo-papers.md §1). A missing row means "enabled", so an
-- installation that never opened the Sources panel keeps fetching every source.
CREATE TABLE rp_source_state (
  name       TEXT PRIMARY KEY,
  enabled    INTEGER NOT NULL DEFAULT 1,
  updated_at INTEGER NOT NULL DEFAULT 0
);
