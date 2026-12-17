package metrics

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestMockProviderIsDeterministic(t *testing.T) {
	a, b := NewMock(7), NewMock(7)
	if a.Name() != "mock" || a.Interval() != time.Second {
		t.Fatalf("mock identity = %s %v", a.Name(), a.Interval())
	}
	devs := a.Devices(context.Background())
	kinds := map[string]int{}
	for _, d := range devs {
		kinds[d.Kind]++
	}
	if kinds["cpu"] != 2 || kinds["net"] != 3 || kinds["gpu"] != 2 || kinds["disk"] != 4 {
		t.Fatalf("devices = %v", kinds)
	}
	s1, err := a.Sample(context.Background(), time.Unix(0, 0))
	if err != nil || len(s1) < 50 {
		t.Fatalf("sample1 len=%d err=%v", len(s1), err)
	}
	s2, _ := b.Sample(context.Background(), time.Unix(0, 0))
	if len(s1) != len(s2) || s1[0].V != s2[0].V || s1[0].Key != s2[0].Key {
		t.Fatalf("same seed gave different samples: %+v %+v", s1[0], s2[0])
	}
	s3, _ := a.Sample(context.Background(), time.Unix(1, 0))
	if s3[0].V == s2[0].V && len(s3) == len(s2) {
		// The round counter should move at least some values; guard against a frozen mock.
		same := true
		for i := range s2 {
			if s3[i].V != s2[i].V {
				same = false
				break
			}
		}
		if same {
			t.Fatal("the mock did not advance between rounds")
		}
	}
}

func TestStoreCatalogSnapshotHistoryKeys(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s := NewStore(clock)
	s.SetDevices("mock", []Device{
		{Kind: "net", ID: "eth0", Label: "eth0"},
		{Kind: "cpu", ID: "0", Label: "CPU"},
	})
	s.SetStatus(ProviderStatus{Name: "mock", OK: true})
	s.SetStatus(ProviderStatus{Name: "rapl", OK: false, Reason: "no helper"})
	meta := func(k string) Meta { return Meta{Key: k, Unit: "percent", Group: "cpu"} }
	s.Put(now, []Sample{
		{Meta: meta("cpu.0.util"), V: 10},
		{Meta: meta("cpu.core.0.util"), V: 20},
		{Meta: meta("mem.used"), V: 30},
	})
	series, devices, providers := s.Catalog()
	if len(series) != 3 || series[0].Key != "cpu.0.util" || series[0].Stale {
		t.Fatalf("catalog series = %+v", series)
	}
	if len(devices) != 2 || devices[0].Kind != "cpu" || devices[1].ID != "eth0" {
		t.Fatalf("catalog devices = %+v", devices)
	}
	if len(providers) != 2 || providers[0].Name != "mock" || providers[1].Reason != "no helper" {
		t.Fatalf("catalog providers = %+v", providers)
	}

	// Advance the clock past StaleAfter: values stay, the keys are reported stale.
	now = now.Add(StaleAfter + time.Second)
	at, values, stale := s.Snapshot()
	if at != now.UnixMilli() || values["cpu.0.util"] != 10 || len(stale) != 3 {
		t.Fatalf("snapshot = %d %v %v", at, values, stale)
	}
	if series, _, _ := s.Catalog(); !series[0].Stale {
		t.Fatal("catalog entry must be stale after StaleAfter")
	}

	// Raw history includes every point inside the window; binned history averages per step.
	s.Put(now.Add(-90*time.Second), []Sample{{Meta: meta("cpu.0.util"), V: 40}})
	s.Put(now.Add(-30*time.Second), []Sample{{Meta: meta("cpu.0.util"), V: 60}})
	raw := s.History([]string{"cpu.0.util", "missing"}, 5*time.Minute, 0)
	if p := raw["cpu.0.util"]; len(p.V) != 3 {
		t.Fatalf("raw history = %+v", p)
	}
	if _, ok := raw["missing"]; ok {
		t.Fatal("unknown series must be omitted")
	}
	binned := s.History([]string{"cpu.0.util"}, 5*time.Minute, time.Minute)
	if p := binned["cpu.0.util"]; len(p.V) == 0 || len(p.V) > 3 {
		t.Fatalf("binned history = %+v", p)
	}

	if got := s.Keys([]string{"cpu.*"}); len(got) != 2 || got[0] != "cpu.0.util" {
		t.Fatalf("Keys(cpu.*) = %v", got)
	}
	if got := s.Keys(nil); len(got) != 3 {
		t.Fatalf("Keys(nil) = %v", got)
	}
	for _, c := range []struct {
		patterns []string
		key      string
		want     bool
	}{
		{nil, "anything", true},
		{[]string{"*"}, "anything", true},
		{[]string{"cpu.*"}, "cpu.0.util", true},
		{[]string{"cpu.*"}, "cpu", false},
		{[]string{"mem.used"}, "mem.used", true},
		{[]string{"mem.used"}, "mem.total", false},
	} {
		if got := Match(c.patterns, c.key); got != c.want {
			t.Errorf("Match(%v, %q) = %v, want %v", c.patterns, c.key, got, c.want)
		}
	}
}

func TestStoreSubscriptionsAndDrops(t *testing.T) {
	s := NewStore(nil)
	sub := s.Subscribe()
	frame := Frame{T: 1, V: map[string]float64{"a": 1}}
	// Fill the subscriber queue and overflow it: slow consumers drop frames instead of blocking the collector.
	for i := 0; i < subscriberQ+2; i++ {
		s.Put(time.UnixMilli(int64(i)), []Sample{{Meta: Meta{Key: "a"}, V: float64(i)}})
	}
	if n := sub.Dropped(); n != 2 {
		t.Fatalf("dropped = %d, want 2", n)
	}
	if n := sub.Dropped(); n != 0 {
		t.Fatalf("dropped counter must reset, got %d", n)
	}
	select {
	case got := <-sub.C:
		if got.V["a"] != 0 || len(got.V) != 1 {
			t.Fatalf("first queued frame = %+v", got)
		}
	default:
		t.Fatal("subscriber received no frame")
	}
	sub.Close()
	// A closed subscription receives nothing more.
	s.Put(time.Unix(1000, 0), []Sample{{Meta: Meta{Key: "a"}, V: 1}})
	if n := sub.Dropped(); n != 0 {
		t.Fatalf("closed subscription still counted drops: %d", n)
	}
	_ = frame
}

type fakeProvider struct {
	name     string
	interval time.Duration
	samples  []Sample
	err      error
	devices  []Device
	started  bool
}

func (f *fakeProvider) Name() string                     { return f.name }
func (f *fakeProvider) Interval() time.Duration          { return f.interval }
func (f *fakeProvider) Devices(context.Context) []Device { return f.devices }
func (f *fakeProvider) Sample(context.Context, time.Time) ([]Sample, error) {
	return f.samples, f.err
}
func (f *fakeProvider) Start(context.Context) { f.started = true }

func TestCollectorTickRunAndStatus(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := NewStore(nil)
	p := &fakeProvider{name: "fake", interval: 10 * time.Millisecond,
		samples: []Sample{{Meta: Meta{Key: "fake.value"}, V: 3}}, devices: []Device{{Kind: "cpu", ID: "0", Label: "CPU"}}}
	c := NewCollector(s, quiet, p)
	ctx := context.Background()
	c.Tick(ctx, p)
	if _, values, _ := s.Snapshot(); values["fake.value"] != 3 {
		t.Fatalf("tick values = %v", values)
	}
	_, devices, providers := s.Catalog()
	if len(devices) != 0 || len(providers) != 1 || !providers[0].OK {
		t.Fatalf("catalog after tick = %v %v", devices, providers)
	}
	// A failing provider is marked unavailable with its reason; a second identical failure is not re-logged.
	p.err = errors.New("boom")
	c.Tick(ctx, p)
	if _, _, providers := s.Catalog(); providers[0].OK || providers[0].Reason != "boom" {
		t.Fatalf("failing provider status = %+v", providers)
	}
	c.Tick(ctx, p)
	p.err = nil
	c.Tick(ctx, p)
	if _, _, providers := s.Catalog(); !providers[0].OK {
		t.Fatalf("recovered provider status = %+v", providers)
	}

	// Run starts providers that need a background process, sets their devices and stops on cancel.
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(runCtx)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, devices, _ := s.Catalog()
		if len(devices) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("collector did not refresh devices")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !p.started {
		t.Fatal("Starter.Start was not called")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Collector.Run did not stop")
	}
}

func TestRollupRunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := NewStore(nil)
	r := NewRollup(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	r.db = nil // the loop is cancelled before the first tick: no query runs
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx, s)
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Rollup.Run did not stop after cancel")
	}
}
