package health

import "testing"

func TestNewDeviceRule(t *testing.T) {
	obs := Observation{Kind: "device", Subject: "user:alice", Label: "alice", NewDevices: 1}
	got := Evaluate([]Observation{obs})
	if len(got) != 1 || got[0].Rule != RuleAuthNewDevice || got[0].Severity != Warning {
		t.Fatalf("one new device = %+v, want one warning for %s", got, RuleAuthNewDevice)
	}
	if got[0].Subject != "user:alice" || got[0].Title == "" || got[0].Detail == "" {
		t.Errorf("finding does not name the account: %+v", got[0])
	}
	// A device observation always carries at least one device; a zero count must stay silent.
	if f := Evaluate([]Observation{{Kind: "device", Subject: "user:alice"}}); len(f) != 0 {
		t.Fatalf("zero new devices alerted: %+v", f)
	}
}

func TestLockoutRule(t *testing.T) {
	one := Evaluate([]Observation{{Kind: "lockout", Subject: "user:bob", Label: "bob", Lockouts: 1}})
	if len(one) != 0 {
		t.Fatalf("a single lockout alerted: %+v", one)
	}
	got := Evaluate([]Observation{{Kind: "lockout", Subject: "user:bob", Label: "bob", Lockouts: LockoutWarning}})
	if len(got) != 1 || got[0].Rule != RuleAuthLockout || got[0].Severity != Warning {
		t.Fatalf("repeated lockouts = %+v, want one warning", got)
	}
	if got[0].Subject != "user:bob" {
		t.Errorf("subject = %q, want the locked account", got[0].Subject)
	}
}

func TestAddonRestartRule(t *testing.T) {
	below := Evaluate([]Observation{{Kind: "addon", Subject: "addon:jellyfin", Label: "jellyfin", Restarts: AddonRestartWarning - 1}})
	if len(below) != 0 {
		t.Fatalf("%d restarts alerted: %+v", AddonRestartWarning-1, below)
	}
	loop := Evaluate([]Observation{{Kind: "addon", Subject: "addon:jellyfin", Label: "jellyfin", Restarts: AddonRestartWarning}})
	if len(loop) != 1 || loop[0].Rule != RuleAddonRestart || loop[0].Severity != Warning {
		t.Fatalf("restart loop = %+v, want one warning", loop)
	}
	// A crash is an alert on its own, even before the restart threshold is reached.
	crash := Evaluate([]Observation{{Kind: "addon", Subject: "addon:jellyfin", Label: "jellyfin", Crashed: true}})
	if len(crash) != 1 || crash[0].Rule != RuleAddonRestart {
		t.Fatalf("crashed add-on = %+v, want one finding", crash)
	}
}
