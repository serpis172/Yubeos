//go:build linux

package privd

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os/user"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
	"github.com/serpis172/Yubeos/internal/pty"
)

// The systemd-run spawner (A-11) keeps the helper's authority rules: it runs as root, drops to the account inside a
// transient service, starts a login shell with the account's environment and shares our PTY slave.
func TestSystemdRunSpec(t *testing.T) {
	acct := &account{name: "bob", uid: 1000, gid: 1001, home: "/home/bob", shell: "/bin/bash", groups: []int{1001, 27}}
	spec := systemdRunSpec("/usr/bin/systemd-run", acct, "/bin/bash", "/home/bob", "yubeos-term-abc123", 120, 32)
	if spec.Shell != "/usr/bin/systemd-run" {
		t.Fatalf("shell = %q", spec.Shell)
	}
	if spec.UID != -1 || spec.GID != -1 {
		t.Fatalf("systemd-run itself must run as root (UID/GID -1), got %d/%d", spec.UID, spec.GID)
	}
	if spec.ChownSlave != 1000 || spec.ChownSlaveGID != 1001 {
		t.Fatalf("slave owner = %d/%d, want 1000/1001", spec.ChownSlave, spec.ChownSlaveGID)
	}
	joined := strings.Join(spec.Args, " ")
	for _, want := range []string{
		"--pty", "--quiet", "--collect", "--unit=yubeos-term-abc123",
		"--uid=bob", "--gid=1001", "--working-directory=/home/bob",
		"--setenv=HOME=/home/bob", "--setenv=USER=bob", "-- /bin/bash -l",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q:\n%s", want, joined)
		}
	}
	if spec.Dir != "/" || spec.Cols != 120 || spec.Rows != 32 {
		t.Fatalf("spec dir/size = %q %dx%d", spec.Dir, spec.Cols, spec.Rows)
	}
}

func TestSystemdRunPathOverride(t *testing.T) {
	p := NewPTY(slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.systemdRun = "/tmp/fake-systemd-run"
	if got := p.systemdRunPath(); got != "/tmp/fake-systemd-run" {
		t.Fatalf("override = %q", got)
	}
	// With no override and nothing on PATH the helper falls back to the direct spawner.
	t.Setenv("PATH", "")
	if got := NewPTY(nil).systemdRunPath(); got != "" {
		t.Fatalf("empty PATH = %q, want no systemd-run", got)
	}
}

func TestRefuseNoLoginAsRoot(t *testing.T) {
	if !refuseNoLogin("/usr/sbin/nologin", 0) || !refuseNoLogin("/bin/false", 0) {
		t.Error("root must refuse nologin/false accounts")
	}
	if refuseNoLogin("/bin/bash", 0) {
		t.Error("root must allow a real shell")
	}
	if refuseNoLogin("/usr/sbin/nologin", 1000) {
		t.Error("a non-root helper can only start its own account")
	}
}

func TestPTYValidationAndIdleCalls(t *testing.T) {
	p := NewPTY(nil)
	p.CloseAll() // empty map is a no-op
	ctx := context.Background()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	badSpawns := []string{
		`{`,
		`{}`,
		`{"user":"` + me.Username + `","cols":0,"rows":24}`,
		`{"user":"` + me.Username + `","cols":80,"rows":1600}`,
		`{"user":"definitely-not-a-user","cols":80,"rows":24}`,
		`{"user":"` + me.Username + `","cols":80,"rows":24,"shell":"relative/sh"}`,
		`{"user":"` + me.Username + `","cols":80,"rows":24,"shell":"/no/such/shell"}`,
	}
	for _, raw := range badSpawns {
		if _, err := p.spawn(ctx, priv.Meta{}, json.RawMessage(raw)); err == nil {
			t.Errorf("spawn(%s) succeeded, want an error", raw)
		}
	}
	// The session cap is checked before any process is started.
	for i := 0; i < MaxPTYSessions; i++ {
		p.sessions["s"+strings.Repeat("0", i+1)] = &pty.Session{}
	}
	raw := `{"user":"` + me.Username + `","cols":80,"rows":24}`
	if _, err := p.spawn(ctx, priv.Meta{}, json.RawMessage(raw)); err == nil {
		t.Error("spawn at the session cap succeeded")
	}

	for _, raw := range []string{`{`, `{"id":"x","cols":0,"rows":24}`, `{"id":"missing","cols":80,"rows":24}`} {
		if _, err := p.resize(ctx, priv.Meta{}, json.RawMessage(raw)); err == nil {
			t.Errorf("resize(%s) succeeded, want an error", raw)
		}
	}
	if _, err := p.kill(ctx, priv.Meta{}, json.RawMessage(`{`)); err == nil {
		t.Error("kill with bad JSON succeeded")
	}
	if _, err := p.kill(ctx, priv.Meta{}, json.RawMessage(`{"id":"missing"}`)); err != nil {
		t.Errorf("kill of an unknown session = %v, want nil", err)
	}
	p.sessions = map[string]*pty.Session{}
}
