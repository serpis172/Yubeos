package health

import "testing"

func TestParseSystem(t *testing.T) {
	mem := "MemTotal:       16384000 kB\nMemFree:         1000000 kB\nMemAvailable:    4096000 kB\n"
	o, ok := parseSystem("2.0 1.5 1.0 1/100 1234\n", mem, 2)
	if !ok {
		t.Fatal("parseSystem refused a valid /proc pair")
	}
	if o.LoadPerCore != 1.0 {
		t.Errorf("load per core = %v, want 1.0", o.LoadPerCore)
	}
	if o.MemoryPct != 75 {
		t.Errorf("memory = %d%%, want 75", o.MemoryPct)
	}
	if o.Kind != "system" || o.Subject != "system" {
		t.Errorf("unexpected observation %+v", o)
	}
	if _, ok := parseSystem("", mem, 2); ok {
		t.Error("an empty loadavg must not produce an observation")
	}
	if _, ok := parseSystem("1.0 1.0 1.0", "No MemTotal here", 2); ok {
		t.Error("a meminfo without MemTotal must not produce an observation")
	}
}

func TestSystemRules(t *testing.T) {
	cases := []struct {
		name  string
		obs   Observation
		rule  string
		count int
	}{
		{"busy", Observation{Kind: "system", Subject: "system", LoadPerCore: 4.5}, RuleSystemLoad, 1},
		{"warm", Observation{Kind: "system", Subject: "system", LoadPerCore: 2.5}, RuleSystemLoad, 1},
		{"calm", Observation{Kind: "system", Subject: "system", LoadPerCore: 1}, RuleSystemLoad, 0},
		{"memory", Observation{Kind: "system", Subject: "system", MemoryPct: 91}, RuleSystemMemory, 1},
		{"memory ok", Observation{Kind: "system", Subject: "system", MemoryPct: 50}, RuleSystemMemory, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := 0
			for _, f := range Evaluate([]Observation{c.obs}) {
				if f.Rule == c.rule {
					n++
				}
			}
			if n != c.count {
				t.Errorf("%d findings for %s, want %d", n, c.rule, c.count)
			}
		})
	}
}

func TestBackupStaleRule(t *testing.T) {
	// A fresh archive and an installation without one both stay silent; only an old one is an alert.
	if f := Evaluate([]Observation{{Kind: "backup", Subject: "backup", BackupAgeHours: 3}}); len(f) != 0 {
		t.Fatalf("a fresh backup alerted: %+v", f)
	}
	warn := Evaluate([]Observation{{Kind: "backup", Subject: "backup", BackupAgeHours: BackupStaleWarningHours}})
	if len(warn) != 1 || warn[0].Severity != Warning || warn[0].Rule != RuleBackupStale {
		t.Fatalf("old backup = %+v, want one warning", warn)
	}
	crit := Evaluate([]Observation{{Kind: "backup", Subject: "backup", BackupAgeHours: BackupStaleCriticalHours}})
	if len(crit) != 1 || crit[0].Severity != Critical {
		t.Fatalf("very old backup = %+v, want one critical", crit)
	}
}
