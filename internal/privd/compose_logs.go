package privd

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// maxLogLines bounds how much container output one request can pull out of Docker.
const maxLogLines = 500

type logsInput struct {
	ID    string `json:"id"`
	Lines int    `json:"lines"`
}

// RegisterComposeLogs adds the read-only compose.logs method: the last N lines of an add-on's containers, for the
// Add-ons page. It only reads; nothing is started, stopped or changed, and the directory is resolved exactly like
// compose.lifecycle so the helper never reads a compose file from outside the managed tree.
func RegisterComposeLogs(s *Server) {
	s.Register(Method{Name: "compose.logs", Class: Read, Handle: func(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
		in, derr := Decode[logsInput](raw)
		if derr != nil {
			return nil, derr
		}
		if !addonID.MatchString(in.ID) {
			return nil, priv.Errorf(priv.CodeInvalidParams, "invalid add-on id")
		}
		if in.Lines <= 0 {
			in.Lines = 200
		}
		if in.Lines > maxLogLines {
			in.Lines = maxLogLines
		}
		clean, pe := resolveAddonDir(addonsDir, in.ID, filepath.Join(addonsDir, in.ID))
		if pe != nil {
			return nil, pe
		}
		if fi, err := os.Stat(filepath.Join(clean, "compose.yaml")); err != nil || fi.IsDir() {
			return nil, priv.Errorf(priv.CodeNotFound, "add-on package not found")
		}
		base := []string{"compose", "-p", "yubeos-" + in.ID, "--project-directory", clean,
			"-f", filepath.Join(clean, "compose.yaml"), "-f", filepath.Join(clean, "compose.yubeos.yaml")}
		if _, err := os.Stat(filepath.Join(clean, ".env")); err == nil {
			base = append(base, "--env-file", filepath.Join(clean, ".env"))
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		out, err := exec.CommandContext(cctx, "docker", append(base, "logs", "--no-color", "--tail", strconv.Itoa(in.Lines))...).CombinedOutput()
		if err != nil {
			if cctx.Err() != nil {
				return nil, priv.Errorf(priv.CodeTimeout, "compose logs timed out")
			}
			return nil, priv.Errorf(priv.CodeUnavailable, "compose logs failed: %s", tail(string(out)))
		}
		text := strings.TrimRight(string(out), "\n")
		lines := []string{}
		if text != "" {
			lines = strings.Split(text, "\n")
		}
		// A chatty container can return megabytes in one line burst: keep the newest lines that fit.
		const budget = 256 << 10
		total := 0
		from := len(lines)
		for i := len(lines) - 1; i >= 0; i-- {
			total += len(lines[i]) + 1
			if total > budget {
				break
			}
			from = i
		}
		lines = lines[from:]
		return map[string]any{"lines": lines}, nil
	}})
}
