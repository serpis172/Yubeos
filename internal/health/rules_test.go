package health

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRuleSettingsChangeThresholdsAndDisable(t *testing.T) {
	obs := []Observation{
		{Kind: "pool", Subject: "tank", Health: "ONLINE", CapacityPct: 80, Errors: "No known data errors"},
		{Kind: "dataset", Subject: "tank/media", CapacityPct: 80},
	}
	if got := EvaluateWith(obs, map[string]RuleSetting{}); len(got) != 0 {
		t.Fatalf("defaults at 80%%: %+v", got)
	}
	lower := map[string]RuleSetting{
		RulePoolCapacity:    {Rule: RulePoolCapacity, Enabled: true, WarnThreshold: 70, CritThreshold: 90},
		RuleDatasetCapacity: {Rule: RuleDatasetCapacity, Enabled: false},
	}
	got := EvaluateWith(obs, lower)
	if len(got) != 1 || got[0].Rule != RulePoolCapacity || got[0].Severity != Warning {
		t.Fatalf("lowered pool threshold = %+v", got)
	}
	// A disabled rule produces no finding.
	disabled := map[string]RuleSetting{RuleDiskSMART: {Rule: RuleDiskSMART, Enabled: false}}
	failedDisk := []Observation{{Kind: "disk", Subject: "ata-X", SMARTFailed: true}}
	if got := EvaluateWith(failedDisk, disabled); len(got) != 0 {
		t.Fatalf("disabled SMART rule = %+v", got)
	}
	if got := EvaluateWith(failedDisk, nil); len(got) != 1 || got[0].Rule != RuleDiskSMART {
		t.Fatalf("enabled SMART rule = %+v", got)
	}
}

func TestRuleSettingsValidate(t *testing.T) {
	cases := []struct {
		name string
		in   RuleSetting
		ok   bool
	}{
		{"valid thresholds", RuleSetting{Rule: RulePoolCapacity, Enabled: true, WarnThreshold: 70, CritThreshold: 85}, true},
		{"defaults", RuleSetting{Rule: RulePoolCapacity, Enabled: true}, true},
		{"unknown rule", RuleSetting{Rule: "nope", Enabled: true}, false},
		{"only warn", RuleSetting{Rule: RulePoolCapacity, Enabled: true, WarnThreshold: 70}, false},
		{"warn >= crit", RuleSetting{Rule: RulePoolCapacity, Enabled: true, WarnThreshold: 90, CritThreshold: 90}, false},
		{"crit over 100%", RuleSetting{Rule: RulePoolCapacity, Enabled: true, WarnThreshold: 95, CritThreshold: 120}, false},
		{"threshold on fixed rule", RuleSetting{Rule: RuleDiskSMART, Enabled: true, WarnThreshold: 1, CritThreshold: 2}, false},
		{"fixed rule settings", RuleSetting{Rule: RuleDiskSMART, Enabled: false}, true},
		{"negative silence", RuleSetting{Rule: RuleDiskSMART, Enabled: true, SilencedUntil: -1}, false},
	}
	for _, tc := range cases {
		_, err := NormalizeRuleSetting(tc.in)
		if tc.ok && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !tc.ok && !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", tc.name, err)
		}
	}
}

func TestServiceRulesPersistAndSilenceDelivery(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	rules := &MemRules{}
	svc := &Service{Store: &MemStore{}, RuleStore: rules, Now: fakeClock(now), Log: quiet()}
	ctx := context.Background()

	items, err := svc.RuleInfos(ctx)
	if err != nil || len(items) != len(RuleIDs()) {
		t.Fatalf("rules = %d, %v", len(items), err)
	}
	if !items[0].Enabled || items[0].DefaultWarn != 0 {
		t.Fatalf("default rule = %+v", items[0])
	}
	if _, err := svc.SetRule(ctx, RuleSetting{Rule: RulePoolCapacity, Enabled: true, WarnThreshold: 80, CritThreshold: 90}); err != nil {
		t.Fatalf("set rule: %v", err)
	}
	silenced, err := svc.SetRule(ctx, RuleSetting{Rule: RuleDiskSMART, Enabled: true, SilencedUntil: now.Add(time.Hour).UnixMilli()})
	if err != nil || silenced.SilencedUntil == 0 {
		t.Fatalf("silence rule = %+v, %v", silenced, err)
	}
	// The silenced rule still opens an alert in the inbox.
	res, err := svc.Sync(ctx, []Observation{{Kind: "disk", Subject: "ata-X", SMARTFailed: true}})
	if err != nil || res.Opened != 1 {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	// After the silence passes, the next alert is delivered to the channel (here: no channel configured, so it is
	// simply opened; the silence gate is covered by TestRuleSilenceSkipsDelivery).
	after := now.Add(2 * time.Hour)
	svc.Now = fakeClock(after)
	if _, err := svc.SetRule(ctx, RuleSetting{Rule: RuleDiskSMART, Enabled: true, SilencedUntil: now.Add(time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	// A disabled rule is skipped by the evaluator and its active alert resolves on the next sync.
	if _, err := svc.SetRule(ctx, RuleSetting{Rule: RuleDiskSMART, Enabled: false}); err != nil {
		t.Fatal(err)
	}
	res, err = svc.Sync(ctx, []Observation{{Kind: "disk", Subject: "ata-Y", SMARTFailed: true}})
	if err != nil || res.Opened != 0 {
		t.Fatalf("disabled rule sync = %+v, %v", res, err)
	}
}

func TestRuleSilenceSkipsDelivery(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	var posted int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		posted++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	settings := &memSettings{cfg: NotificationSettings{WebhookURL: srv.URL}}
	rules := &MemRules{Rows: map[string]RuleSetting{
		RuleDiskSMART: {Rule: RuleDiskSMART, Enabled: true, SilencedUntil: now.Add(time.Hour).UnixMilli()},
	}}
	svc := &Service{Store: &MemStore{}, Settings: settings, RuleStore: rules, HTTP: srv.Client(),
		Backoff: []time.Duration{}, Now: fakeClock(now), Log: quiet()}
	res, err := svc.Sync(context.Background(), []Observation{{Kind: "disk", Subject: "ata-X", SMARTFailed: true}})
	if err != nil || res.Opened != 1 || res.Notified != 0 || posted != 0 {
		t.Fatalf("silenced sync = %+v, delivered=%d, %v", res, posted, err)
	}
}
