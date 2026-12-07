-- Dataset snapshot policies (docs/ROADMAP.md Item 6). One row per dataset: how many automatic snapshots to keep per
-- frequency. The runner in yubeosd creates `yubeos-auto-<freq>-<stamp>` and prunes the older ones; manual snapshots are
-- never touched by a policy.
CREATE TABLE snapshot_policies (
  dataset    TEXT    PRIMARY KEY,
  hourly     INTEGER NOT NULL DEFAULT 0 CHECK (hourly BETWEEN 0 AND 168),
  daily      INTEGER NOT NULL DEFAULT 0 CHECK (daily BETWEEN 0 AND 168),
  weekly     INTEGER NOT NULL DEFAULT 0 CHECK (weekly BETWEEN 0 AND 168),
  updated_at INTEGER NOT NULL
);
