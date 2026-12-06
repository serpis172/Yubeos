package audit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/clock"
	"github.com/serpis172/Yubeos/internal/db"
)

func newLog(t *testing.T) (*Log, *db.DB) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "y.db"), db.Migrations(), log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return New(d, clock.NewFake(time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)), log), d
}

func TestChainAppendAndVerify(t *testing.T) {
	l, _ := newLog(t)
	ctx := context.Background()
	for _, a := range []string{"auth.login.ok", "auth.login.fail", "auth.logout"} {
		if err := l.Append(ctx, Entry{Actor: "alice", Action: a, Result: OK, IP: "10.0.0.2", Params: map[string]any{"password": "hunter2", "note": "x"}}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := l.Verify(ctx)
	if err != nil || n != 3 {
		t.Fatalf("verify: n=%d err=%v", n, err)
	}
}

func TestVerifyDetectsTamperingAndDeletion(t *testing.T) {
	l, d := newLog(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		_ = l.Append(ctx, Entry{Actor: "a", Action: "x", Result: OK})
	}
	if _, err := d.Exec(`UPDATE audit_log SET actor='mallory' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Verify(ctx); !errors.Is(err, ErrChainBroken) {
		t.Fatalf("modified row not detected: %v", err)
	}
	// restore, then delete a middle row
	_, _ = d.Exec(`UPDATE audit_log SET actor='a' WHERE id=2`)
	if _, err := l.Verify(ctx); err != nil {
		t.Fatalf("restored chain should verify: %v", err)
	}
	if _, err := d.Exec(`DELETE FROM audit_log WHERE id=3`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Verify(ctx); !errors.Is(err, ErrChainBroken) {
		t.Fatalf("deleted row not detected: %v", err)
	}
}

func TestSecretsNeverStored(t *testing.T) {
	l, d := newLog(t)
	_ = l.Append(context.Background(), Entry{Action: "auth.password.change", Result: OK,
		Params: map[string]any{"newPassword": "S3cret!", "totpCode": "123456", "user": "bob"}})
	var p string
	if err := d.QueryRow(`SELECT params FROM audit_log`).Scan(&p); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"S3cret!", "123456"} {
		if contains(p, bad) {
			t.Fatalf("secret %q leaked into audit params: %s", bad, p)
		}
	}
	if !contains(p, "bob") {
		t.Fatalf("non-secret param lost: %s", p)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool { return indexOf(s, sub) >= 0 })()
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestListFiltersCursorAndTimeWindow(t *testing.T) {
	l, _ := newLog(t)
	ctx := context.Background()
	fc := clock.NewFake(time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC))
	l.clk = fc
	for _, a := range []string{"a.one", "a.two", "a.two", "a.three"} {
		if err := l.Append(ctx, Entry{Actor: "alice", Action: a, Result: OK}); err != nil {
			t.Fatal(err)
		}
		fc.Advance(time.Minute)
	}

	all, err := l.List(ctx, Filter{})
	if err != nil || len(all) != 4 {
		t.Fatalf("unfiltered list: n=%d err=%v", len(all), err)
	}
	twos, err := l.List(ctx, Filter{Action: "a.two"})
	if err != nil || len(twos) != 2 {
		t.Fatalf("action filter: n=%d err=%v", len(twos), err)
	}
	page, err := l.List(ctx, Filter{AfterID: twos[0].ID, Limit: 1})
	if err != nil || len(page) != 1 || page[0].ID != twos[1].ID {
		t.Fatalf("cursor page: %+v err=%v", page, err)
	}
	// Rows are written 10:00, 10:01, 10:02, 10:03; from 10:02 inclusive keeps the last two.
	cut := time.Date(2026, 12, 6, 10, 2, 0, 0, time.UTC).UnixMilli()
	recent, err := l.List(ctx, Filter{From: cut})
	if err != nil || len(recent) != 2 || recent[0].Action != "a.two" {
		t.Fatalf("from filter: %+v err=%v", recent, err)
	}
	if _, err := l.List(ctx, Filter{Limit: 10_000}); err != nil {
		t.Fatalf("oversized limit must be capped, not fail: %v", err)
	}

	checked, err := l.VerifyRange(ctx, twos[0].ID, twos[1].ID)
	if err != nil || checked != 2 {
		t.Fatalf("verify range: n=%d err=%v", checked, err)
	}
}

func TestVerifyRangeDetectsATamperedRow(t *testing.T) {
	l, d := newLog(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		_ = l.Append(ctx, Entry{Actor: "a", Action: "x", Result: OK})
	}
	if _, err := d.Exec(`UPDATE audit_log SET actor='mallory' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.VerifyRange(ctx, 2, 3); !errors.Is(err, ErrChainBroken) {
		t.Fatalf("an edited row inside the page must be reported: %v", err)
	}
	// A page that starts after the edit cannot see it: the check covers the returned rows, not the whole table
	// (`yubeosctl audit verify` does that, and `function TestVerifyDetectsTamperingAndDeletion` covers it).
	if _, err := l.VerifyRange(ctx, 3, 3); err != nil {
		t.Fatalf("a later page still links correctly: %v", err)
	}
}

func TestInvalidEntriesRejected(t *testing.T) {
	l, _ := newLog(t)
	if l.Append(context.Background(), Entry{Action: "", Result: OK}) == nil || l.Append(context.Background(), Entry{Action: "x", Result: "maybe"}) == nil {
		t.Fatal("invalid entries must be rejected")
	}
}
