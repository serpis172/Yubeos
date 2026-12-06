// Package journal reads recent log lines of the Yubeos units. In production the lines come from yubeos-priv
// (`journalctl -u <unit>` needs a privileged reader); --demo answers canned lines so the viewer works without systemd.
package journal

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Units are the units the viewer may read. The list is closed on purpose: this is not a `journalctl` for the whole
// machine.
var Units = []string{"yubeosd", "yubeos-priv", "yubeos-userd"}

// Line bounds.
const (
	DefaultLines = 200
	MaxLines     = 2000
)

// ErrInvalid is returned for a unit outside the list or a line count out of range.
var ErrInvalid = errors.New("journal: invalid request")

// ValidUnit reports whether unit is one Yubeos owns.
func ValidUnit(unit string) bool {
	for _, u := range Units {
		if u == unit {
			return true
		}
	}
	return false
}

// Normalize validates a request and fills in the default line count.
func Normalize(unit string, lines int) (string, int, error) {
	unit = strings.TrimSpace(unit)
	if !ValidUnit(unit) {
		return "", 0, fmt.Errorf("%w: unit must be one of %s", ErrInvalid, strings.Join(Units, ", "))
	}
	if lines <= 0 {
		lines = DefaultLines
	}
	if lines > MaxLines {
		lines = MaxLines
	}
	return unit, lines, nil
}

// Reader is what the API needs; privd never talks to the API directly.
type Reader interface {
	Read(ctx context.Context, unit string, lines int) ([]string, error)
}

// Priv calls the helper's logs.journal method.
type Priv struct{ Caller priv.Caller }

func (p Priv) Read(ctx context.Context, unit string, lines int) ([]string, error) {
	unit, lines, err := Normalize(unit, lines)
	if err != nil {
		return nil, err
	}
	var out struct {
		Lines []string `json:"lines"`
	}
	if err := p.Caller.Call(ctx, "logs.journal", priv.Meta{}, map[string]any{"unit": unit, "lines": lines}, &out); err != nil {
		return nil, err
	}
	return out.Lines, nil
}

// Demo returns a short synthetic log so the page can be exercised in --demo and in tests.
type Demo struct{}

func (Demo) Read(ctx context.Context, unit string, lines int) ([]string, error) {
	unit, lines, err := Normalize(unit, lines)
	if err != nil {
		return nil, err
	}
	out := []string{
		"2026-12-06T12:00:00+0000 yubeosd[1]: demo mode: mock hardware, no authentication",
		"2026-12-06T12:00:01+0000 yubeosd[1]: migration applied version=13 name=0013_alerts",
		"2026-12-06T12:00:01+0000 yubeosd[1]: alerts updated opened=2 resolved=0 notified=0",
		"2026-12-06T12:00:02+0000 " + unit + "[1]: listening on the helper socket",
	}
	if len(out) > lines {
		out = out[len(out)-lines:]
	}
	return out, nil
}
