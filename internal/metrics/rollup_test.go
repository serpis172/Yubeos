package metrics

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
)

func TestRollupWritesMinutesAnswersLongRangesAndPrunes(t *testing.T) {
	ctx := context.Background()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "y.db"), db.Migrations(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	now := time.Date(2026, 11, 13, 12, 5, 30, 0, time.UTC)
	clock := func() time.Time { return now }
	st := NewStore(clock)
	// two full minutes of data: 12:03 (values 10,20,30) and 12:04 (value 40)
	base := time.Date(2026, 11, 13, 12, 3, 0, 0, time.UTC)
	for i, v := range []float64{10, 20, 30} {
		st.Put(base.Add(time.Duration(i*20)*time.Second), []Sample{{Meta: Meta{Key: "cpu.0.util", Unit: "percent", Group: "cpu"}, V: v}})
	}
	st.Put(base.Add(70*time.Second), []Sample{{Meta: Meta{Key: "cpu.0.util", Unit: "percent", Group: "cpu"}, V: 40}})

	r := NewRollup(d.DB, quiet, clock)
	now = time.Date(2026, 11, 13, 12, 4, 5, 0, time.UTC) // minute 12:03 is complete, 12:04 is not
	if err := r.Flush(ctx, st); err != nil {
		t.Fatal(err)
	}
	var mn, avg, mx float64
	var n int
	if err := d.DB.QueryRow(`SELECT min, avg, max, n FROM metrics_rollup WHERE series='cpu.0.util' AND ts=?`,
		base.UnixMilli()).Scan(&mn, &avg, &mx, &n); err != nil {
		t.Fatalf("minute row missing: %v", err)
	}
	if mn != 10 || avg != 20 || mx != 30 || n != 3 {
		t.Fatalf("min/avg/max/n = %v %v %v %d", mn, avg, mx, n)
	}
	var rows int
	_ = d.DB.QueryRow(`SELECT COUNT(*) FROM metrics_rollup`).Scan(&rows)
	if rows != 1 {
		t.Fatalf("the minute in progress must not be written: %d rows", rows)
	}

	now = time.Date(2026, 11, 13, 12, 6, 0, 0, time.UTC)
	if err := r.Flush(ctx, st); err != nil { // the previous minute is 12:05 (no samples): nothing new is written
		t.Fatal(err)
	}
	got, err := r.History(ctx, []string{"cpu.0.util", "mem.used"}, base.Add(-time.Hour), now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p := got["cpu.0.util"]; len(p.V) != 1 || p.V[0] != 20 || p.T[0] != base.UnixMilli() {
		t.Fatalf("history: %+v", got)
	}
	if _, ok := got["mem.used"]; ok {
		t.Fatal("unknown series must be omitted")
	}
	if empty, _ := r.History(ctx, nil, base, now, time.Minute); len(empty) != 0 {
		t.Fatal("no keys, no data")
	}

	// rows older than 30 days are pruned on the next flush
	old := now.Add(-31 * 24 * time.Hour).UnixMilli()
	if _, err := d.DB.Exec(`INSERT INTO metrics_rollup VALUES('old.series', ?, 1, 1, 1, 1)`, old); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err := r.Flush(ctx, st); err != nil {
		t.Fatal(err)
	}
	_ = d.DB.QueryRow(`SELECT COUNT(*) FROM metrics_rollup WHERE series='old.series'`).Scan(&rows)
	if rows != 0 {
		t.Fatal("old row survived pruning")
	}
}
