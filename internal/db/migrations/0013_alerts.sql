-- Health alerts (docs/ROADMAP.md Item 5): one row per (rule, subject) that follows open → acknowledged → resolved.
-- The partial unique index is what makes a flapping disk update its row instead of producing a message per poll; a
-- resolved row stays behind as history and no longer blocks a new one for the same subject.
CREATE TABLE alerts (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  rule            TEXT    NOT NULL,
  subject         TEXT    NOT NULL,
  severity        TEXT    NOT NULL CHECK (severity IN ('warning', 'critical')),
  title           TEXT    NOT NULL,
  detail          TEXT    NOT NULL DEFAULT '',
  state           TEXT    NOT NULL CHECK (state IN ('open', 'acknowledged', 'resolved')),
  opened_at       INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL,
  acknowledged_at INTEGER,
  acknowledged_by TEXT,
  silenced_until  INTEGER,
  notified_at     INTEGER
);
CREATE UNIQUE INDEX idx_alerts_active ON alerts(rule, subject) WHERE state <> 'resolved';
CREATE INDEX idx_alerts_state ON alerts(state, updated_at);

-- Notification channels. One row: the webhook URL is a secret, so it is stored here (mode 0600 database) and never
-- returned by the API — the page only learns whether it is configured and for which host.
CREATE TABLE notification_settings (
  id           INTEGER PRIMARY KEY CHECK (id = 1),
  webhook_url  TEXT    NOT NULL DEFAULT '',
  min_severity TEXT    NOT NULL DEFAULT 'warning' CHECK (min_severity IN ('warning', 'critical')),
  updated_at   INTEGER NOT NULL DEFAULT 0
);
