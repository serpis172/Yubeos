package privd

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strconv"
	"strings"

	"github.com/serpis172/Yubeos/internal/journal"
	"github.com/serpis172/Yubeos/internal/priv"
)

// runJournal is a variable so the handler can be tested without journalctl on the machine. The argv is fixed: the
// only things that vary are a unit from journal.Units and a bounded line count.
var runJournal = func(ctx context.Context, unit string, lines int) ([]byte, error) {
	return exec.CommandContext(ctx, "journalctl", "-u", unit, "-n", strconv.Itoa(lines), "--no-pager", "-o", "short-iso").Output()
}

// RegisterLogs adds logs.journal: the recent lines of one Yubeos unit (docs/ROADMAP.md Item 12). It is read-only, the
// unit comes from a closed set and the line count is capped before journalctl runs.
func RegisterLogs(s *Server) {
	s.Register(Method{Name: "logs.journal", Class: Read, Handle: func(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
		var in struct {
			Unit  string `json:"unit"`
			Lines int    `json:"lines"`
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, priv.Errorf(priv.CodeInvalidParams, "invalid params")
			}
		}
		unit, lines, err := journal.Normalize(in.Unit, in.Lines)
		if err != nil {
			return nil, priv.Errorf(priv.CodeInvalidParams, "%s", err.Error())
		}
		b, err := runJournal(ctx, unit, lines)
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				msg := strings.TrimSpace(string(exit.Stderr))
				if msg == "" {
					msg = exit.Error()
				}
				return nil, priv.Errorf(priv.CodeUnavailable, "journalctl failed: %s", msg)
			}
			return nil, priv.Errorf(priv.CodeUnavailable, "journalctl is not available: %v", err)
		}
		out := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		if len(out) == 1 && out[0] == "" {
			out = []string{}
		}
		return map[string]any{"unit": unit, "lines": out}, nil
	}})
}
