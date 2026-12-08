package privd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// addonsDir is the only directory the helper will run Docker Compose in: yubeosd writes the package files there,
// and the helper refuses any other path.
const addonsDir = "/var/lib/yubeos/addons"

var projectRE = regexp.MustCompile(`^yubeos-[a-z0-9][a-z0-9-]{0,62}$`)

type lifecycleInput struct {
	Action        string `json:"action"`
	ID            string `json:"id"`
	Project       string `json:"project"`
	Dir           string `json:"dir"`
	DeleteVolumes bool   `json:"deleteVolumes"`
}

// RegisterComposeLifecycle adds the mutating compose method. Only an allow-list of compose subcommands is possible:
// the request names an action, never a command line.
func RegisterComposeLifecycle(s *Server) {
	s.Register(Method{Name: "compose.lifecycle", Class: Mutate, Handle: func(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
		in, derr := Decode[lifecycleInput](raw)
		if derr != nil {
			return nil, derr
		}
		if !addonID.MatchString(in.ID) || !projectRE.MatchString(in.Project) || in.Project != "yubeos-"+in.ID {
			return nil, priv.Errorf(priv.CodeInvalidParams, "invalid add-on id or project")
		}
		clean, pe := resolveAddonDir(addonsDir, in.ID, in.Dir)
		if pe != nil {
			return nil, pe
		}
		if fi, err := os.Stat(filepath.Join(clean, "compose.yaml")); err != nil || fi.IsDir() {
			return nil, priv.Errorf(priv.CodeNotFound, "add-on package not found")
		}
		args, err := composeArgs(in)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
		defer cancel()
		base := []string{"compose", "-p", in.Project, "--project-directory", clean,
			"-f", filepath.Join(clean, "compose.yaml"), "-f", filepath.Join(clean, "compose.yubeos.yaml")}
		if _, err := os.Stat(filepath.Join(clean, ".env")); err == nil {
			base = append(base, "--env-file", filepath.Join(clean, ".env"))
		}
		if in.Action == ActionUpdate {
			if out, err := exec.CommandContext(ctx, "docker", append(base, "pull")...).CombinedOutput(); err != nil {
				return nil, priv.Errorf(priv.CodeUnavailable, "compose pull failed: %s", tail(string(out)))
			}
		}
		cmd := exec.CommandContext(ctx, "docker", append(base, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, priv.Errorf(priv.CodeTimeout, "compose %s timed out", in.Action)
			}
			return nil, priv.Errorf(priv.CodeUnavailable, "compose %s failed: %s", in.Action, tail(string(out)))
		}
		return map[string]string{"output": tail(string(out))}, nil
	}})
}

// resolveAddonDir accepts only <base>/<id> after resolving symlinks. The daemon writes this tree, so a directory
// swapped for a symlink must not make the helper read a compose file from somewhere else and run it as root.
func resolveAddonDir(base, id, dir string) (string, *priv.Error) {
	clean := filepath.Clean(dir)
	prefix := base + string(filepath.Separator)
	if !strings.HasPrefix(clean+string(filepath.Separator), prefix) || clean == base {
		return "", priv.Errorf(priv.CodeForbidden, "add-on directory outside %s", base)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", priv.Errorf(priv.CodeNotFound, "add-on package not found")
	}
	if !strings.HasPrefix(resolved+string(filepath.Separator), prefix) || resolved == base || filepath.Base(resolved) != id {
		return "", priv.Errorf(priv.CodeForbidden, "add-on directory does not resolve inside %s", base)
	}
	return resolved, nil
}

const (
	ActionInstall  = "install"
	ActionStart    = "start"
	ActionStop     = "stop"
	ActionRestart  = "restart"
	ActionUpdate   = "update"
	ActionRollback = "rollback"
	ActionRemove   = "remove"
)

func composeArgs(in lifecycleInput) ([]string, error) {
	switch in.Action {
	case ActionInstall, ActionStart:
		return []string{"up", "-d", "--remove-orphans"}, nil
	case ActionStop:
		return []string{"stop"}, nil
	case ActionRestart:
		return []string{"restart"}, nil
	case ActionUpdate:
		return []string{"up", "-d", "--remove-orphans", "--force-recreate"}, nil
	case ActionRollback:
		// There is no stored previous digest: rollback recreates the containers from the currently installed
		// files, which only differs from update when the image tag itself was changed.
		return []string{"up", "-d", "--remove-orphans", "--force-recreate"}, nil
	case ActionRemove:
		if in.DeleteVolumes {
			return []string{"down", "--volumes", "--remove-orphans"}, nil
		}
		return []string{"down", "--remove-orphans"}, nil
	}
	return nil, priv.Errorf(priv.CodeInvalidParams, "unknown action %q", in.Action)
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 2000 {
		return "…" + s[len(s)-2000:]
	}
	return s
}

var _ = fmt.Sprintf
