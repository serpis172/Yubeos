// Package health turns the state Yubeos already collects into alerts (docs/ROADMAP.md Item 5): a rule evaluates a
// snapshot of pools and disks, one row per (rule, subject) follows open → acknowledged → resolved, and an optional
// webhook delivers the ones a poller opens. Delivery happens in yubeosd (it owns the network); the helper is not
// involved and nothing here executes a command.
package health

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// sortFindings orders findings by rule then subject, so two evaluations are comparable.
func sortFindings(out []Finding) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rule != out[j].Rule {
			return out[i].Rule < out[j].Rule
		}
		return out[i].Subject < out[j].Subject
	})
}

// Errors returned to the API layer.
var (
	ErrNotFound = errors.New("health: alert not found")
	ErrState    = errors.New("health: the alert is not open")
	ErrInvalid  = errors.New("health: invalid request")
)

// Severity orders an alert. A critical alert is delivered even when the channel only asks for critical ones.
type Severity string

const (
	Warning  Severity = "warning"
	Critical Severity = "critical"
)

func (s Severity) Valid() bool { return s == Warning || s == Critical }

// Rules. A rule is stable and stored with the row, so a rule can be renamed without rewriting history.
const (
	RulePoolHealth      = "pool.health"
	RulePoolCapacity    = "pool.capacity"
	RuleDatasetCapacity = "dataset.capacity"
	RulePoolErrors      = "pool.errors"
	RulePoolScan        = "pool.scan"
	RuleDiskSMART       = "disk.smart"
	RuleDiskTemperature = "disk.temperature"
	RuleAuthBruteForce  = "auth.bruteforce"
	RuleAuthNewDevice   = "auth.newdevice"
	RuleAuthLockout     = "auth.lockout"
	RuleAddonRestart    = "addon.restart"
	RuleSystemLoad      = "system.load"
	RuleSystemMemory    = "system.memory"
	RuleBackupStale     = "backup.stale"
)

// Thresholds. They are constants on purpose: an operator who needs different ones changes them in code, so the
// meaning of an alert cannot drift with a per-install setting nobody remembers.
const (
	CapacityWarningPct  = 90
	CapacityCriticalPct = 95
	TempWarningC        = 55
	TempCriticalC       = 65
	// Brute-force thresholds per address inside the collector's 10-minute window. Twenty is the IP ban threshold
	// (docs/AUTHENTICATION.md §8), so a critical alert and a ban are the same event.
	BruteForceWarning  = 10
	BruteForceCritical = 20
	// New-device, lockout and add-on restart thresholds for the new alert sources.
	NewDeviceWarning    = 1
	LockoutWarning      = 2
	AddonRestartWarning = 3
	// Load is per core, so a 32-core host is not paged because its load average is 30.
	LoadWarningPerCore  = 2.0
	LoadCriticalPerCore = 4.0
	MemoryWarningPct    = 90
	MemoryCriticalPct   = 95
	// A backup that is older than two scheduled runs is late; a week old means the schedule is broken.
	BackupStaleWarningHours  = 48
	BackupStaleCriticalHours = 168
)

// Observation is one subject as the collector saw it. Kind is "pool" or "disk"; Subject is the stable name the
// alert is keyed by (the pool name or the /dev/disk/by-id entry).
type Observation struct {
	Kind         string
	Subject      string
	Label        string
	Health       string
	CapacityPct  int
	Errors       string
	Scan         string
	SMARTFailed  bool
	TemperatureC *int
	// Failures is the failed-login count of an `auth` observation (the address is Subject, with the `ip:` prefix).
	Failures int
	// LoadPerCore and MemoryPct belong to a `system` observation.
	LoadPerCore float64
	MemoryPct   int
	// BackupAgeHours belongs to a `backup` observation: 0 means the newest archive is fresh.
	BackupAgeHours int
	// NewDevices belongs to a `device` observation: trusted devices created in the window.
	NewDevices int
	// Lockouts belongs to a `lockout` observation: account lockouts in the window.
	Lockouts int
	// Restarts belongs to an `addon` observation: restarts (or crashes) in the window.
	Restarts int
	// Crashed reports an add-on that transitioned to failed.
	Crashed bool
}

// Finding is an active problem. Evaluate is pure: same observations, same findings.
type Finding struct {
	Rule     string   `json:"rule"`
	Subject  string   `json:"subject"`
	Severity Severity `json:"severity"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail,omitempty"`
}

// healthRank orders pool states: anything but ONLINE deserves an alert, and an unavailable pool is worse than a
// degraded one.
func poolSeverity(state string) (Severity, bool) {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "ONLINE":
		return "", false
	case "DEGRADED", "SUSPENDED":
		return Warning, true
	case "FAULTED", "UNAVAIL", "REMOVED", "OFFLINE":
		return Critical, true
	default:
		return Warning, true // an unknown state is never silently treated as healthy
	}
}

var (
	// "scrub repaired 4K in 00:12:34 with 0 errors on Sun Dec 6" is what `zpool status` prints after a scan.
	// zpool prints "repaired 4K" but "repaired 0B": the trailing B is optional.
	scanRepaired = regexp.MustCompile(`(?:repaired|resilvered) ([0-9.]+[kmgtp]?b?)`)
	scanErrors   = regexp.MustCompile(`with ([0-9]+) (?:data )?errors`)
)

// scanSeverity reads the scan line of a pool. A finished scrub or resilver that repaired bytes, or that counted
// errors, means the pool found damage: that is critical even when its state is still ONLINE. A clean scan is silent,
// and a scan in progress is not an alert (it would page on every routine scrub).
func scanSeverity(scan string) (Severity, bool) {
	s := strings.ToLower(scan)
	if m := scanRepaired.FindStringSubmatch(s); m != nil {
		if f, err := strconv.ParseFloat(strings.TrimRight(m[1], "bkmgtp"), 64); err == nil && f > 0 {
			return Critical, true
		}
	}
	if m := scanErrors.FindStringSubmatch(s); m != nil && m[1] != "0" {
		return Critical, true
	}
	return "", false
}

func hasDataErrors(errors string) bool {
	e := strings.TrimSpace(errors)
	return e != "" && !strings.EqualFold(e, "No known data errors")
}

// evaluateDefaults applies every rule with the built-in thresholds. EvaluateWith adds the per-rule settings (A-09).
func evaluateDefaults(obs []Observation) []Finding {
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
			if sev, ok := poolSeverity(o.Health); ok {
				d := fmt.Sprintf("zpool reports the pool %q as %s.", o.Subject, strings.ToUpper(o.Health))
				if o.Scan != "" {
					d += " " + o.Scan
				}
				out = append(out, Finding{Rule: RulePoolHealth, Subject: o.Subject, Severity: sev,
					Title: fmt.Sprintf("Pool %s is %s", label, strings.ToUpper(o.Health)), Detail: d})
			}
			switch {
			case o.CapacityPct >= CapacityCriticalPct:
				out = append(out, Finding{Rule: RulePoolCapacity, Subject: o.Subject, Severity: Critical,
					Title:  fmt.Sprintf("Pool %s is %d%% full", label, o.CapacityPct),
					Detail: "Writing stops at 100%: free space, raise the quota of a dataset or add a vdev."})
			case o.CapacityPct >= CapacityWarningPct:
				out = append(out, Finding{Rule: RulePoolCapacity, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("Pool %s is %d%% full", label, o.CapacityPct),
					Detail: "ZFS performance degrades as a pool fills; plan to free space or expand it."})
			}
			if hasDataErrors(o.Errors) {
				out = append(out, Finding{Rule: RulePoolErrors, Subject: o.Subject, Severity: Critical,
					Title:  fmt.Sprintf("Pool %s reports data errors", label),
					Detail: o.Errors + " Run a scrub and check the disks before trusting the pool."})
			}
			if sev, ok := scanSeverity(o.Scan); ok {
				out = append(out, Finding{Rule: RulePoolScan, Subject: o.Subject, Severity: sev,
					Title:  fmt.Sprintf("Pool %s repaired data during its last scan", label),
					Detail: o.Scan + " A scan that repaired or counted errors means damage reached the pool; check the disks."})
			}
		case "dataset":
			switch {
			case o.CapacityPct >= CapacityCriticalPct:
				out = append(out, Finding{Rule: RuleDatasetCapacity, Subject: o.Subject, Severity: Critical,
					Title:  fmt.Sprintf("Dataset %s is %d%% full", label, o.CapacityPct),
					Detail: "Writes fail once the quota or the free space is exhausted; raise the quota or free space."})
			case o.CapacityPct >= CapacityWarningPct:
				out = append(out, Finding{Rule: RuleDatasetCapacity, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("Dataset %s is %d%% full", label, o.CapacityPct),
					Detail: "Plan to free space or raise the quota before it reaches 100%."})
			}
		case "auth":
			switch {
			case o.Failures >= BruteForceCritical:
				out = append(out, Finding{Rule: RuleAuthBruteForce, Subject: o.Subject, Severity: Critical,
					Title: fmt.Sprintf("Repeated failed logins from %s", label),
					Detail: fmt.Sprintf("%d failed sign-ins in the last ten minutes: the address is banned (or about to be). "+
						"Check the router's port forwarding before assuming the password leak came from inside.", o.Failures)})
			case o.Failures >= BruteForceWarning:
				out = append(out, Finding{Rule: RuleAuthBruteForce, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("Failed logins from %s", label),
					Detail: fmt.Sprintf("%d failed sign-ins in the last ten minutes: someone is guessing, or a client keeps the old password.", o.Failures)})
			}
		case "device":
			if o.NewDevices >= NewDeviceWarning {
				out = append(out, Finding{Rule: RuleAuthNewDevice, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("New trusted device for %s", label),
					Detail: fmt.Sprintf("%d new trusted device(s) were created for this account in the last day.", o.NewDevices)})
			}
		case "lockout":
			if o.Lockouts >= LockoutWarning {
				out = append(out, Finding{Rule: RuleAuthLockout, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("Repeated account lockouts for %s", label),
					Detail: fmt.Sprintf("%d account lockouts in the window: someone is guessing the password or the account is under attack.", o.Lockouts)})
			}
		case "addon":
			if o.Restarts >= AddonRestartWarning || o.Crashed {
				sev := Warning
				title := fmt.Sprintf("Add-on %s is restarting repeatedly", label)
				detail := fmt.Sprintf("%d restarts in the last hour.", o.Restarts)
				if o.Crashed {
					title = fmt.Sprintf("Add-on %s crashed", label)
					detail = "The add-on transitioned to a failed state."
				}
				out = append(out, Finding{Rule: RuleAddonRestart, Subject: o.Subject, Severity: sev,
					Title: title, Detail: detail})
			}
		case "system":
			switch {
			case o.LoadPerCore >= LoadCriticalPerCore:
				out = append(out, Finding{Rule: RuleSystemLoad, Subject: o.Subject, Severity: Critical,
					Title:  fmt.Sprintf("Load average %.1f per core on %s", o.LoadPerCore, label),
					Detail: "Longer than a few minutes at this level means a process is stuck or the machine is swapping; check Settings → System → logs."})
			case o.LoadPerCore >= LoadWarningPerCore:
				out = append(out, Finding{Rule: RuleSystemLoad, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("Load average %.1f per core on %s", o.LoadPerCore, label),
					Detail: "The machine is busier than its cores can serve; a scheduled task may be running."})
			}
			switch {
			case o.MemoryPct >= MemoryCriticalPct:
				out = append(out, Finding{Rule: RuleSystemMemory, Subject: o.Subject, Severity: Critical,
					Title:  fmt.Sprintf("Memory is %d%% used on %s", o.MemoryPct, label),
					Detail: "The kernel starts killing processes when memory runs out; find the large consumer or add RAM."})
			case o.MemoryPct >= MemoryWarningPct:
				out = append(out, Finding{Rule: RuleSystemMemory, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("Memory is %d%% used on %s", o.MemoryPct, label),
					Detail: "A full page cache is normal, but this counts what the caches cannot release: check swap use."})
			}
		case "backup":
			switch {
			case o.BackupAgeHours >= BackupStaleCriticalHours:
				out = append(out, Finding{Rule: RuleBackupStale, Subject: o.Subject, Severity: Critical,
					Title:  fmt.Sprintf("No backup for %d days", o.BackupAgeHours/24),
					Detail: "The scheduled backup is not running: check that yubeosd can write under <state-dir>/backups and that backup.scheduleHours is not 0."})
			case o.BackupAgeHours >= BackupStaleWarningHours:
				out = append(out, Finding{Rule: RuleBackupStale, Subject: o.Subject, Severity: Warning,
					Title:  fmt.Sprintf("The last backup is %d hours old", o.BackupAgeHours),
					Detail: "Older than two scheduled runs: the next one may have failed."})
			}
		case "disk":
			if o.SMARTFailed {
				out = append(out, Finding{Rule: RuleDiskSMART, Subject: o.Subject, Severity: Critical,
					Title:  fmt.Sprintf("Disk %s failed its SMART self-assessment", label),
					Detail: "Replace the disk and let the pool resilver; keep it in the pool until the replacement is ready."})
			}
			if o.TemperatureC != nil {
				switch c := *o.TemperatureC; {
				case c >= TempCriticalC:
					out = append(out, Finding{Rule: RuleDiskTemperature, Subject: o.Subject, Severity: Critical,
						Title:  fmt.Sprintf("Disk %s is at %d°C", label, c),
						Detail: "Above the recommended operating range: check airflow and the fan curve before a thermal shutdown."})
				case c >= TempWarningC:
					out = append(out, Finding{Rule: RuleDiskTemperature, Subject: o.Subject, Severity: Warning,
						Title:  fmt.Sprintf("Disk %s is at %d°C", label, c),
						Detail: "Running warm: a sustained temperature shortens the life of the drive."})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rule != out[j].Rule {
			return out[i].Rule < out[j].Rule
		}
		return out[i].Subject < out[j].Subject
	})
	return out
}
