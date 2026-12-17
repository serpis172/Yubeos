-- Per-rule alert settings (docs/ROADMAP.md A-09): enable a rule, override its warning/critical threshold or silence
-- its notifications for a period. A missing row means enabled with the built-in defaults (threshold 0 = default).
CREATE TABLE alert_rule_settings (
  rule            TEXT    PRIMARY KEY,
  enabled         INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  warn_threshold  REAL    NOT NULL DEFAULT 0,
  crit_threshold  REAL    NOT NULL DEFAULT 0,
  silenced_until  INTEGER,
  updated_at      INTEGER NOT NULL
);
