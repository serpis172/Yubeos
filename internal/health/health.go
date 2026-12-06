// Package health turns the state Yubeos already collects into alerts (docs/ROADMAP.md Item 5): a rule evaluates a
// snapshot of pools and disks, one row per (rule, subject) follows open → acknowledged → resolved, and an optional
// webhook delivers the ones a poller opens. Delivery happens in yubeosd (it owns the network); the helper is not
// involved and nothing here executes a command.
package health

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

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
	RuleDiskSMART       = "disk.smart"
	RuleDiskTemperature = "disk.temperature"
)

// Thresholds. They are constants on purpose: an operator who needs different ones changes them in code, so the
// meaning of an alert cannot drift with a per-install setting nobody remembers.
const (
	CapacityWarningPct  = 90
	CapacityCriticalPct = 95
	TempWarningC        = 55
	TempCriticalC       = 65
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

func hasDataErrors(errors string) bool {
	e := strings.TrimSpace(errors)
	return e != "" && !strings.EqualFold(e, "No known data errors")
}

// Evaluate applies every rule to the snapshot and returns the findings, sorted so two runs are comparable.
func Evaluate(obs []Observation) []Finding {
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
