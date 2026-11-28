-- Repo-Papers (Phase 8): snapshots for star deltas, the last good cache, topics and per-user state.
CREATE TABLE rp_snapshots(
  repo_id TEXT NOT NULL,
  taken_at INTEGER NOT NULL,
  stars INTEGER NOT NULL,
  forks INTEGER NOT NULL DEFAULT 0,
  pushed_at INTEGER,
  PRIMARY KEY(repo_id, taken_at));
CREATE INDEX idx_rp_snap_time ON rp_snapshots(taken_at);

CREATE TABLE rp_cache(
  cache_key TEXT PRIMARY KEY,
  data TEXT NOT NULL CHECK(json_valid(data)),
  fetched_at INTEGER NOT NULL);

CREATE TABLE rp_topics(
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  spec TEXT NOT NULL CHECK(json_valid(spec)),
  builtin INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL);

CREATE TABLE rp_user_state(
  username TEXT NOT NULL,
  item_id TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('saved','hidden','read')),
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(username, item_id));
