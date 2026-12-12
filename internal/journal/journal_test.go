package journal

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

// fakeCaller records the RPC and answers with canned lines, so the test never needs a helper socket.
type fakeCaller struct {
	called bool
	method string
	params map[string]any
	lines  []string
	err    error
}

func (f *fakeCaller) Call(_ context.Context, method string, _ priv.Meta, params, result any) error {
	f.called = true
	f.method = method
	f.params, _ = params.(map[string]any)
	if f.err != nil {
		return f.err
	}
	// Round-trip through JSON so the test also proves the response struct carries the documented tag.
	raw, err := json.Marshal(map[string]any{"lines": f.lines})
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func TestValidUnit(t *testing.T) {
	for _, unit := range Units {
		if !ValidUnit(unit) {
			t.Errorf("ValidUnit(%q) = false, want true", unit)
		}
	}
	for _, unit := range []string{"", "sshd", "yubeos", "YUBEOSD", "yubeosd ", "../yubeosd", "yubeosd.service"} {
		if ValidUnit(unit) {
			t.Errorf("ValidUnit(%q) = true, want false", unit)
		}
	}
}

func TestNormalize(t *testing.T) {
	tests := []struct {
		name      string
		unit      string
		lines     int
		wantUnit  string
		wantLines int
		wantErr   bool
	}{
		{name: "trimmed unit", unit: "  yubeosd\t", lines: 10, wantUnit: "yubeosd", wantLines: 10},
		{name: "zero means default", unit: "yubeos-priv", lines: 0, wantUnit: "yubeos-priv", wantLines: DefaultLines},
		{name: "negative means default", unit: "yubeos-userd", lines: -5, wantUnit: "yubeos-userd", wantLines: DefaultLines},
		{name: "cap", unit: "yubeosd", lines: MaxLines + 1, wantUnit: "yubeosd", wantLines: MaxLines},
		{name: "exactly the cap", unit: "yubeosd", lines: MaxLines, wantUnit: "yubeosd", wantLines: MaxLines},
		{name: "one line", unit: "yubeosd", lines: 1, wantUnit: "yubeosd", wantLines: 1},
		{name: "foreign unit", unit: "sshd", lines: 10, wantErr: true},
		{name: "empty unit", unit: "", lines: 10, wantErr: true},
		{name: "path", unit: "../../etc/passwd", lines: 10, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			unit, lines, err := Normalize(tt.unit, tt.lines)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("err = %v, want ErrInvalid", err)
				}
				if unit != "" || lines != 0 {
					t.Fatalf("Normalize returned (%q, %d) with an error, want zero values", unit, lines)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if unit != tt.wantUnit || lines != tt.wantLines {
				t.Fatalf("Normalize = (%q, %d), want (%q, %d)", unit, lines, tt.wantUnit, tt.wantLines)
			}
		})
	}
}

func TestNormalizeErrorNamesTheAllowedUnits(t *testing.T) {
	_, _, err := Normalize("sshd", 10)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, unit := range Units {
		if !strings.Contains(err.Error(), unit) {
			t.Errorf("error %q does not name %q", err, unit)
		}
	}
}

func TestDemoRead(t *testing.T) {
	demo := Demo{}
	lines, err := demo.Read(context.Background(), "yubeosd", 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(lines) == 0 {
		t.Fatal("demo returned no lines")
	}
	if !strings.Contains(lines[len(lines)-1], "yubeosd") {
		t.Errorf("last line %q does not name the unit", lines[len(lines)-1])
	}

	// The line count is a tail: asking for one line returns the newest one.
	one, err := demo.Read(context.Background(), "yubeosd", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(one) != 1 || one[0] != lines[len(lines)-1] {
		t.Fatalf("one line = %q, want the last of %q", one, lines)
	}

	if _, err := demo.Read(context.Background(), "sshd", 10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}

func TestPrivReadCallsTheHelper(t *testing.T) {
	caller := &fakeCaller{lines: []string{"one", "two"}}
	lines, err := (Priv{Caller: caller}).Read(context.Background(), " yubeos-priv ", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !caller.called {
		t.Fatal("helper not called")
	}
	if caller.method != "logs.journal" {
		t.Errorf("method = %q, want logs.journal", caller.method)
	}
	if got := caller.params["unit"]; got != "yubeos-priv" {
		t.Errorf("unit param = %v, want the trimmed unit", got)
	}
	if got := caller.params["lines"]; got != DefaultLines {
		t.Errorf("lines param = %v, want %d", got, DefaultLines)
	}
	if len(lines) != 2 || lines[1] != "two" {
		t.Fatalf("lines = %v, want the helper's answer", lines)
	}
}

func TestPrivReadRefusesBeforeCallingTheHelper(t *testing.T) {
	caller := &fakeCaller{lines: []string{"should not be read"}}
	if _, err := (Priv{Caller: caller}).Read(context.Background(), "sshd", 10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if caller.called {
		t.Fatal("the helper was called for a unit outside the closed list")
	}
}

func TestPrivReadPropagatesHelperErrors(t *testing.T) {
	boom := errors.New("helper is down")
	caller := &fakeCaller{err: boom}
	if _, err := (Priv{Caller: caller}).Read(context.Background(), "yubeosd", 10); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the helper error", err)
	}
}
