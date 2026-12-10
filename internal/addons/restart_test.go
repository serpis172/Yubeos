package addons

import (
	"context"
	"testing"
	"time"
)

func TestRecentRestartsCountsOnlyRestarts(t *testing.T) {
	m := &Manager{Dir: t.TempDir(), Demo: true}
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := m.Action(ctx, "jellyfin", ActionRestart); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Action(ctx, "jellyfin", ActionStart); err != nil {
		t.Fatal(err)
	}
	if err := m.Action(ctx, "photoprism", ActionRestart); err != nil {
		t.Fatal(err)
	}
	got := m.RecentRestarts(ctx, time.Hour)
	if len(got) != 2 {
		t.Fatalf("RecentRestarts = %+v, want two add-ons", got)
	}
	byID := map[string]int{}
	for _, r := range got {
		byID[r.ID] = r.Count
	}
	if byID["jellyfin"] != 2 || byID["photoprism"] != 1 {
		t.Errorf("counts = %v, want jellyfin 2 and photoprism 1", byID)
	}
}

func TestRecentRestartsIgnoresAnOldWindow(t *testing.T) {
	m := &Manager{Dir: t.TempDir(), Demo: true}
	ctx := context.Background()
	if err := m.Action(ctx, "jellyfin", ActionRestart); err != nil {
		t.Fatal(err)
	}
	// One restart is outside the asked window, one is older than the ring keeps at all.
	m.restartMu.Lock()
	m.restarts["jellyfin"] = []time.Time{time.Now().Add(-2 * time.Hour), time.Now().Add(-30 * time.Hour)}
	m.restartMu.Unlock()
	if got := m.RecentRestarts(ctx, time.Hour); len(got) != 0 {
		t.Fatalf("a restart outside the window was counted: %+v", got)
	}
	// Recording a new restart also drops the timestamp the ring no longer keeps, so it stays bounded.
	if err := m.Action(ctx, "jellyfin", ActionRestart); err != nil {
		t.Fatal(err)
	}
	m.restartMu.Lock()
	ting := append([]time.Time(nil), m.restarts["jellyfin"]...)
	m.restartMu.Unlock()
	if len(ting) != 2 {
		t.Fatalf("ring holds %d timestamps after pruning, want 2 (the 2 h old one and the new one)", len(ting))
	}
	for _, ts := range ting {
		if ts.Before(time.Now().Add(-restartWindow)) {
			t.Errorf("ring kept a timestamp older than the window: %s", ts)
		}
	}
}
