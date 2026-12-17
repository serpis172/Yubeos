package health

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Per-rule settings (docs/ROADMAP.md A-09): an administrator can disable a rule, override its two thresholds or
// silence its notifications for a period. A zero threshold means "use the built-in default"; a missing row means
// enabled with defaults. The thresholds are per-install, so the values stored with a rule are the ones the evaluator
// uses from then on.

// RuleSetting is the saved configuration of one rule.
type RuleSetting struct {
	Rule          string  `json:"rule"`
	Enabled       bool    `json:"enabled"`
	WarnThreshold float64 `json:"warnThreshold"`
	CritThreshold float64 `json:"critThreshold"`
	// SilencedUntil is Unix milliseconds; 0 means not silenced. A silenced rule still raises alerts in the inbox but
	// does not send notifications for them until the time passes.
	SilencedUntil int64 `json:"silencedUntil,omitempty"`
}

// RuleInfo is what the API returns: the setting plus the built-in defaults (0 for rules without thresholds).
type RuleInfo struct {
	RuleSetting
	DefaultWarn float64 `json:"defaultWarn,omitempty"`
	DefaultCrit float64 `json:"defaultCrit,omitempty"`
}

// ruleOrder is the stable order the API and the UI show the rules in.
var ruleOrder = []string{
	RulePoolHealth, RulePoolCapacity, RulePoolErrors, RulePoolScan, RuleDatasetCapacity,
	RuleDiskSMART, RuleDiskTemperature, RuleAuthBruteForce, RuleAuthNewDevice, RuleAuthLockout,
	RuleAddonRestart, RuleSystemLoad, RuleSystemMemory, RuleBackupStale,
}

// RuleIDs returns every known rule in display order.
func RuleIDs() []string { return append([]string(nil), ruleOrder...) }

// KnownRule reports whether rule is one of the alert rules.
func KnownRule(rule string) bool {
	for _, r := range ruleOrder {
		if r == rule {
			return true
		}
	}
	return false
}

// ruleDefaults returns the built-in thresholds of a rule. hasThreshold is false for rules whose severity is fixed
// (a degraded pool is a warning, a failed SMART test is critical, ...).
func ruleDefaults(rule string) (warn, crit float64, hasThreshold bool) {
	switch rule {
	case RulePoolCapacity, RuleDatasetCapacity:
		return CapacityWarningPct, CapacityCriticalPct, true
	case RuleDiskTemperature:
		return TempWarningC, TempCriticalC, true
	case RuleAuthBruteForce:
		return BruteForceWarning, BruteForceCritical, true
	case RuleSystemLoad:
		return LoadWarningPerCore, LoadCriticalPerCore, true
	case RuleSystemMemory:
		return MemoryWarningPct, MemoryCriticalPct, true
	case RuleBackupStale:
		return BackupStaleWarningHours, BackupStaleCriticalHours, true
	default:
		return 0, 0, false
	}
}

// ruleMax bounds the critical threshold so a typo cannot disable a rule by asking for 1e9 %.
func ruleMax(rule string) float64 {
	switch rule {
	case RulePoolCapacity, RuleDatasetCapacity, RuleSystemMemory:
		return 100
	case RuleDiskTemperature:
		return 150
	case RuleAuthBruteForce:
		return 100000
	case RuleSystemLoad:
		return 1000
	case RuleBackupStale:
		return 24 * 365
	default:
		return 0
	}
}

// NormalizeRuleSetting validates and trims one rule setting. Both thresholds must be zero (use defaults) or both
// positive with warning < critical.
func NormalizeRuleSetting(in RuleSetting) (RuleSetting, error) {
	if !KnownRule(in.Rule) {
		return in, fmt.Errorf("%w: unknown alert rule %q", ErrInvalid, in.Rule)
	}
	if in.WarnThreshold < 0 || in.CritThreshold < 0 {
		return in, fmt.Errorf("%w: thresholds cannot be negative", ErrInvalid)
	}
	if in.SilencedUntil < 0 {
		return in, fmt.Errorf("%w: silencedUntil cannot be negative", ErrInvalid)
	}
	if _, _, has := ruleDefaults(in.Rule); !has {
		if in.WarnThreshold != 0 || in.CritThreshold != 0 {
			return in, fmt.Errorf("%w: rule %s has no thresholds", ErrInvalid, in.Rule)
		}
	} else {
		if (in.WarnThreshold == 0) != (in.CritThreshold == 0) {
			return in, fmt.Errorf("%w: set both thresholds or neither", ErrInvalid)
		}
		if in.WarnThreshold > 0 {
			if in.WarnThreshold >= in.CritThreshold {
				return in, fmt.Errorf("%w: the warning threshold must be lower than the critical one", ErrInvalid)
			}
			if max := ruleMax(in.Rule); in.CritThreshold > max {
				return in, fmt.Errorf("%w: the critical threshold must be at most %g", ErrInvalid, max)
			}
		}
	}
	return in, nil
}

// ruleThresholds returns the effective warning and critical values for rule.
func ruleThresholds(settings map[string]RuleSetting, rule string) (warn, crit float64) {
	warn, crit, _ = ruleDefaults(rule)
	if st, ok := settings[rule]; ok && st.WarnThreshold > 0 {
		return st.WarnThreshold, st.CritThreshold
	}
	return warn, crit
}

func ruleEnabled(settings map[string]RuleSetting, rule string) bool {
	st, ok := settings[rule]
	return !ok || st.Enabled
}

// RuleSettingsStore persists the per-rule settings.
type RuleSettingsStore interface {
	Rules(ctx context.Context) (map[string]RuleSetting, error)
	SetRule(ctx context.Context, in RuleSetting, now time.Time) (RuleSetting, error)
}

// SQLRules stores the settings in alert_rule_settings (migration 0017).
type SQLRules struct{ SQL *sql.DB }

func (s SQLRules) Rules(ctx context.Context) (map[string]RuleSetting, error) {
	rows, err := s.SQL.QueryContext(ctx,
		`SELECT rule, enabled, warn_threshold, crit_threshold, COALESCE(silenced_until, 0) FROM alert_rule_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]RuleSetting{}
	for rows.Next() {
		var st RuleSetting
		var enabled int
		if err := rows.Scan(&st.Rule, &enabled, &st.WarnThreshold, &st.CritThreshold, &st.SilencedUntil); err != nil {
			return nil, err
		}
		st.Enabled = enabled != 0
		out[st.Rule] = st
	}
	return out, rows.Err()
}

func (s SQLRules) SetRule(ctx context.Context, in RuleSetting, now time.Time) (RuleSetting, error) {
	norm, err := NormalizeRuleSetting(in)
	if err != nil {
		return RuleSetting{}, err
	}
	enabled := 0
	if norm.Enabled {
		enabled = 1
	}
	var silenced any
	if norm.SilencedUntil > 0 {
		silenced = norm.SilencedUntil
	}
	_, err = s.SQL.ExecContext(ctx,
		`INSERT INTO alert_rule_settings(rule, enabled, warn_threshold, crit_threshold, silenced_until, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?)
		 ON CONFLICT(rule) DO UPDATE SET enabled = excluded.enabled, warn_threshold = excluded.warn_threshold,
		 crit_threshold = excluded.crit_threshold, silenced_until = excluded.silenced_until, updated_at = excluded.updated_at`,
		norm.Rule, enabled, norm.WarnThreshold, norm.CritThreshold, silenced, now.UnixMilli())
	if err != nil {
		return RuleSetting{}, err
	}
	return norm, nil
}

// MemRules is the in-memory store for unit tests.
type MemRules struct {
	Rows map[string]RuleSetting
}

func (m *MemRules) Rules(context.Context) (map[string]RuleSetting, error) {
	out := make(map[string]RuleSetting, len(m.Rows))
	for k, v := range m.Rows {
		out[k] = v
	}
	return out, nil
}

func (m *MemRules) SetRule(_ context.Context, in RuleSetting, _ time.Time) (RuleSetting, error) {
	norm, err := NormalizeRuleSetting(in)
	if err != nil {
		return RuleSetting{}, err
	}
	if m.Rows == nil {
		m.Rows = map[string]RuleSetting{}
	}
	m.Rows[norm.Rule] = norm
	return norm, nil
}

// ruleSettings returns the saved settings (empty when no store is wired).
func (s *Service) ruleSettings(ctx context.Context) (map[string]RuleSetting, error) {
	if s.RuleStore == nil {
		return map[string]RuleSetting{}, nil
	}
	rows, err := s.RuleStore.Rules(ctx)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = map[string]RuleSetting{}
	}
	return rows, nil
}

// RuleInfos returns every rule merged with its saved setting and built-in defaults.
func (s *Service) RuleInfos(ctx context.Context) ([]RuleInfo, error) {
	saved, err := s.ruleSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RuleInfo, 0, len(ruleOrder))
	for _, rule := range ruleOrder {
		st, ok := saved[rule]
		if !ok {
			st = RuleSetting{Rule: rule, Enabled: true}
		}
		st.Rule = rule
		defWarn, defCrit, _ := ruleDefaults(rule)
		out = append(out, RuleInfo{RuleSetting: st, DefaultWarn: defWarn, DefaultCrit: defCrit})
	}
	return out, nil
}

// SetRule validates and stores one rule setting and returns the merged view.
func (s *Service) SetRule(ctx context.Context, in RuleSetting) (RuleInfo, error) {
	norm, err := NormalizeRuleSetting(in)
	if err != nil {
		return RuleInfo{}, err
	}
	if s.RuleStore == nil {
		return RuleInfo{}, errors.New("health: alert rules are not available")
	}
	saved, err := s.RuleStore.SetRule(ctx, norm, s.now())
	if err != nil {
		return RuleInfo{}, err
	}
	defWarn, defCrit, _ := ruleDefaults(saved.Rule)
	return RuleInfo{RuleSetting: saved, DefaultWarn: defWarn, DefaultCrit: defCrit}, nil
}

// Evaluate applies every rule with the built-in thresholds.
func Evaluate(obs []Observation) []Finding { return EvaluateWith(obs, nil) }

// EvaluateWith applies every rule to the snapshot using the per-rule settings (missing entries use the defaults) and
// returns the findings, sorted so two runs are comparable. A disabled rule produces no findings, so an alert it
// opened is resolved by the next sync.
func EvaluateWith(obs []Observation, settings map[string]RuleSetting) []Finding {
	if len(settings) == 0 {
		return evaluateDefaults(obs)
	}
	var out []Finding
	for _, o := range obs {
		if o.Subject == "" {
			continue
		}
		label := o.Label
		if label == "" {
			label = o.Subject
		}
		switch o.Kind {
		case "pool":
			if ruleEnabled(settings, RulePoolHealth) {
				if sev, ok := poolSeverity(o.Health); ok {
					d := fmt.Sprintf("zpool reports the pool %q as %s.", o.Subject, strings.ToUpper(o.Health))
					if o.Scan != "" {
						d += " " + o.Scan
					}
					out = append(out, Finding{Rule: RulePoolHealth, Subject: o.Subject, Severity: sev,
						Title: fmt.Sprintf("Pool %s is %s", label, strings.ToUpper(o.Health)), Detail: d})
				}
			}
			if ruleEnabled(settings, RulePoolCapacity) {
				warn, crit := ruleThresholds(settings, RulePoolCapacity)
				switch {
				case float64(o.CapacityPct) >= crit:
					out = append(out, Finding{Rule: RulePoolCapacity, Subject: o.Subject, Severity: Critical,
						Title:  fmt.Sprintf("Pool %s is %d%% full", label, o.CapacityPct),
						Detail: "Writing stops at 100%: free space, raise the quota of a dataset or add a vdev."})
				case float64(o.CapacityPct) >= warn:
					out = append(out, Finding{Rule: RulePoolCapacity, Subject: o.Subject, Severity: Warning,
						Title:  fmt.Sprintf("Pool %s is %d%% full", label, o.CapacityPct),
						Detail: "ZFS performance degrades as a pool fills; plan to free space or expand it."})
				}
			}
			if ruleEnabled(settings, RulePoolErrors) && hasDataErrors(o.Errors) {
				out = append(out, Finding{Rule: RulePoolErrors, Subject: o.Subject, Severity: Critical,
					Title:  fmt.Sprintf("Pool %s reports data errors", label),
					Detail: o.Errors + " Run a scrub and check the disks before trusting the pool."})
			}
			if ruleEnabled(settings, RulePoolScan) {
				if sev, ok := scanSeverity(o.Scan); ok {
					out = append(out, Finding{Rule: RulePoolScan, Subject: o.Subject, Severity: sev,
						Title:  fmt.Sprintf("Pool %s repaired data during its last scan", label),
						Detail: o.Scan + " A scan that repaired or counted errors means damage reached the pool; check the disks."})
				}
			}
		case "dataset":
			if ruleEnabled(settings, RuleDatasetCapacity) {
				warn, crit := ruleThresholds(settings, RuleDatasetCapacity)
				switch {
				case float64(o.CapacityPct) >= crit:
					out = append(out, Finding{Rule: RuleDatasetCapacity, Subject: o.Subject, Severity: Critical,
						Title:  fmt.Sprintf("Dataset %s is %d%% full", label, o.CapacityPct),
						Detail: "Writes fail once the quota or the free space is exhausted; raise the quota or free space."})
				case float64(o.CapacityPct) >= warn:
					out = append(out, Finding{Rule: RuleDatasetCapacity, Subject: o.Subject, Severity: Warning,
						Title:  fmt.Sprintf("Dataset %s is %d%% full", label, o.CapacityPct),
						Detail: "Plan to free space or raise the quota before it reaches 100%."})
				}
			}
		case "auth":
			if ruleEnabled(settings, RuleAuthBruteForce) {
				warn, crit := ruleThresholds(settings, RuleAuthBruteForce)
				switch {
				case float64(o.Failures) >= crit:
					out = append(out, Finding{Rule: RuleAuthBruteForce, Subject: o.Subject, Severity: Critical,
						Title: fmt.Sprintf("Repeated failed logins from %s", label),
						Detail: fmt.Sprintf("%d failed sign-ins in the last ten minutes: the address is banned (or about to be). "+
							"Check the router's port forwarding before assuming the password leak came from inside.", o.Failures)})
				case float64(o.Failures) >= warn:
					out = append(out, Finding{Rule: RuleAuthBruteForce, Subject: o.Subject, Severity: Warning,
						Title:  fmt.Sprintf("Failed logins from %s", label),
						Detail: fmt.Sprintf("%d failed sign-ins in the last ten minutes: someone is guessing, or a client keeps the old password.", o.Failures)})
				}
			}
		case "device":
			if ruleEnabled(settings, RuleAuthNewDevice) && o.NewDevices >= NewDeviceWarning {
				out = append(out, Finding{Rule: RuleAuthNewDevice, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("New trusted device for %s", label),
					Detail: fmt.Sprintf("%d new trusted device(s) were created for this account in the last day.", o.NewDevices)})
			}
		case "lockout":
			if ruleEnabled(settings, RuleAuthLockout) && o.Lockouts >= LockoutWarning {
				out = append(out, Finding{Rule: RuleAuthLockout, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("Repeated account lockouts for %s", label),
					Detail: fmt.Sprintf("%d account lockouts in the window: someone is guessing the password or the account is under attack.", o.Lockouts)})
			}
		case "addon":
			if ruleEnabled(settings, RuleAddonRestart) && (o.Restarts >= AddonRestartWarning || o.Crashed) {
				sev := Warning
				title := fmt.Sprintf("Add-on %s is restarting repeatedly", label)
				detail := fmt.Sprintf("%d restarts in the last hour.", o.Restarts)
				if o.Crashed {
					title = fmt.Sprintf("Add-on %s crashed", label)
					detail = "The add-on transitioned to a failed state."
				}
				out = append(out, Finding{Rule: RuleAddonRestart, Subject: o.Subject, Severity: sev, Title: title, Detail: detail})
			}
		case "system":
			if ruleEnabled(settings, RuleSystemLoad) {
				warn, crit := ruleThresholds(settings, RuleSystemLoad)
				switch {
				case o.LoadPerCore >= crit:
					out = append(out, Finding{Rule: RuleSystemLoad, Subject: o.Subject, Severity: Critical,
						Title:  fmt.Sprintf("Load average %.1f per core on %s", o.LoadPerCore, label),
						Detail: "Longer than a few minutes at this level means a process is stuck or the machine is swapping; check Settings → System → logs."})
				case o.LoadPerCore >= warn:
					out = append(out, Finding{Rule: RuleSystemLoad, Subject: o.Subject, Severity: Warning,
						Title:  fmt.Sprintf("Load average %.1f per core on %s", o.LoadPerCore, label),
						Detail: "The machine is busier than its cores can serve; a scheduled task may be running."})
				}
			}
			if ruleEnabled(settings, RuleSystemMemory) {
				warn, crit := ruleThresholds(settings, RuleSystemMemory)
				switch {
				case float64(o.MemoryPct) >= crit:
					out = append(out, Finding{Rule: RuleSystemMemory, Subject: o.Subject, Severity: Critical,
						Title:  fmt.Sprintf("Memory is %d%% used on %s", o.MemoryPct, label),
						Detail: "The kernel starts killing processes when memory runs out; find the large consumer or add RAM."})
				case float64(o.MemoryPct) >= warn:
					out = append(out, Finding{Rule: RuleSystemMemory, Subject: o.Subject, Severity: Warning,
						Title:  fmt.Sprintf("Memory is %d%% used on %s", o.MemoryPct, label),
						Detail: "A full page cache is normal, but this counts what the caches cannot release: check swap use."})
				}
			}
		case "backup":
			if ruleEnabled(settings, RuleBackupStale) {
				warn, crit := ruleThresholds(settings, RuleBackupStale)
				switch {
				case float64(o.BackupAgeHours) >= crit:
					out = append(out, Finding{Rule: RuleBackupStale, Subject: o.Subject, Severity: Critical,
						Title:  fmt.Sprintf("No backup for %d days", o.BackupAgeHours/24),
						Detail: "The scheduled backup is not running: check that yubeosd can write under <state-dir>/backups and that backup.scheduleHours is not 0."})
				case float64(o.BackupAgeHours) >= warn:
					out = append(out, Finding{Rule: RuleBackupStale, Subject: o.Subject, Severity: Warning,
						Title:  fmt.Sprintf("The last backup is %d hours old", o.BackupAgeHours),
						Detail: "Older than two scheduled runs: the next one may have failed."})
				}
			}
		case "disk":
			if ruleEnabled(settings, RuleDiskSMART) && o.SMARTFailed {
				out = append(out, Finding{Rule: RuleDiskSMART, Subject: o.Subject, Severity: Critical,
					Title:  fmt.Sprintf("Disk %s failed its SMART self-assessment", label),
					Detail: "Replace the disk and let the pool resilver; keep it in the pool until the replacement is ready."})
			}
			if ruleEnabled(settings, RuleDiskTemperature) && o.TemperatureC != nil {
				warn, crit := ruleThresholds(settings, RuleDiskTemperature)
				c := float64(*o.TemperatureC)
				switch {
				case c >= crit:
					out = append(out, Finding{Rule: RuleDiskTemperature, Subject: o.Subject, Severity: Critical,
						Title:  fmt.Sprintf("Disk %s is at %d°C", label, *o.TemperatureC),
						Detail: "Above the recommended operating range: check airflow and the fan curve before a thermal shutdown."})
				case c >= warn:
					out = append(out, Finding{Rule: RuleDiskTemperature, Subject: o.Subject, Severity: Warning,
						Title:  fmt.Sprintf("Disk %s is at %d°C", label, *o.TemperatureC),
						Detail: "Running warm: a sustained temperature shortens the life of the drive."})
				}
			}
		}
	}
	sortFindings(out)
	return out
}
