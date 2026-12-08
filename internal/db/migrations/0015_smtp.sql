-- SMTP delivery channel (docs/ROADMAP.md Item 5, docs/modules/health.md §4). One row, like notification_settings.
-- The password is a secret: it is written here (the database is 0600) and never returned by the API, audited or
-- logged. Recipients are stored as a JSON array so an address cannot be split by a comma in a display name.
CREATE TABLE smtp_settings (
  id           INTEGER PRIMARY KEY CHECK (id = 1),
  host         TEXT    NOT NULL DEFAULT '',
  port         INTEGER NOT NULL DEFAULT 587,
  from_addr    TEXT    NOT NULL DEFAULT '',
  to_addrs     TEXT    NOT NULL DEFAULT '[]',
  username     TEXT    NOT NULL DEFAULT '',
  password     TEXT    NOT NULL DEFAULT '',
  security     TEXT    NOT NULL DEFAULT 'starttls' CHECK (security IN ('starttls', 'tls', 'none')),
  min_severity TEXT    NOT NULL DEFAULT 'warning' CHECK (min_severity IN ('warning', 'critical')),
  updated_at   INTEGER NOT NULL DEFAULT 0
);
