package privd

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

func TestLogsJournalUsesAClosedUnitListAndABoundedLineCount(t *testing.T) {
	orig := runJournal
	t.Cleanup(func() { runJournal = orig })
	var gotUnit string
	var gotLines int
	runJournal = func(_ context.Context, unit string, lines int) ([]byte, error) {
		gotUnit, gotLines = unit, lines
		return []byte("line one\nline two\n"), nil
	}
	s := NewServer(slog.New(slog.NewTextHandler(io.Discard, nil)), 0)
	RegisterLogs(s)
	caller := Direct{Server: s, UID: 0}

	var out struct {
		Unit  string   `json:"unit"`
		Lines []string `json:"lines"`
	}
	if err := caller.Call(context.Background(), "logs.journal", priv.Meta{}, map[string]any{"unit": "yubeosd", "lines": 50}, &out); err != nil {
		t.Fatal(err)
	}
	if gotUnit != "yubeosd" || gotLines != 50 || len(out.Lines) != 2 || out.Unit != "yubeosd" {
		t.Fatalf("unit=%q lines=%d out=%+v", gotUnit, gotLines, out)
	}

	// A unit outside the list is refused before anything runs.
	gotUnit = ""
	err := caller.Call(context.Background(), "logs.journal", priv.Meta{}, map[string]any{"unit": "sshd", "lines": 10}, &out)
	if err == nil || gotUnit != "" {
		t.Fatalf("arbitrary unit: err=%v ran=%q", err, gotUnit)
	}
	var pe *priv.Error
	if !asPrivError(err, &pe) || pe.Code != priv.CodeInvalidParams {
		t.Fatalf("error = %v", err)
	}

	// A huge line count is capped, not refused.
	runJournal = func(_ context.Context, unit string, lines int) ([]byte, error) {
		gotLines = lines
		return nil, nil
	}
	if err := caller.Call(context.Background(), "logs.journal", priv.Meta{}, map[string]any{"unit": "yubeosd", "lines": 99999}, &out); err != nil {
		t.Fatal(err)
	}
	if gotLines != 2000 {
		t.Fatalf("lines = %d, want the 2000 cap", gotLines)
	}
	if out.Lines == nil {
		t.Fatal("an empty journal must answer an empty list, not null")
	}
	if strings.Contains(string(mustJSON(t, out)), "null") {
		t.Fatalf("null line list: %s", mustJSON(t, out))
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
