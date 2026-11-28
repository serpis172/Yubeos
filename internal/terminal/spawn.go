//go:build linux

package terminal

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
	"github.com/serpis172/Yubeos/internal/pty"
)

// LocalSpawner starts shells in this process, as the user yubeosd runs as. It is used by --demo (where the
// single principal is fake and no privilege boundary exists) and by tests; production uses PrivSpawner.
type LocalSpawner struct {
	Shell string // terminal.shell; empty = $SHELL or /bin/sh
}

func (l LocalSpawner) Spawn(_ context.Context, req SpawnRequest) (Pty, error) {
	shell := l.Shell
	if shell == "" {
		shell = os.Getenv("SHELL")
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	dir := os.Getenv("HOME")
	if dir == "" {
		dir = "/"
	}
	s, err := pty.Spawn(pty.Request{
		Shell: shell, Args: []string{"-l"}, Env: os.Environ(), Dir: dir,
		Cols: req.Cols, Rows: req.Rows, UID: -1, GID: -1, ChownSlave: -1,
	})
	if err != nil {
		return nil, fmt.Errorf("terminal: %w", err)
	}
	return s, nil
}

// PrivSpawner starts shells through yubeos-priv (pty.spawn) and receives the PTY master by SCM_RIGHTS.
type PrivSpawner struct {
	Client *priv.Client
	Shell  string // terminal.shell; empty = the account's login shell
}

func (p PrivSpawner) Spawn(ctx context.Context, req SpawnRequest) (Pty, error) {
	if p.Client == nil {
		return nil, fmt.Errorf("terminal: no privileged helper configured")
	}
	var out struct {
		ID  string `json:"id"`
		Pid int    `json:"pid"`
	}
	file, err := p.Client.CallFD(ctx, "pty.spawn", priv.Meta{}, map[string]any{
		"user": req.User, "shell": p.Shell, "cols": req.Cols, "rows": req.Rows,
	}, &out)
	if err != nil {
		return nil, fmt.Errorf("terminal: %w", err)
	}
	if out.ID == "" {
		_ = file.Close()
		return nil, fmt.Errorf("terminal: helper returned no session id")
	}
	return &privPty{file: file, id: out.ID, pid: out.Pid, client: p.Client}, nil
}

// privPty is the daemon's side of a helper-owned PTY.
type privPty struct {
	file   *os.File
	id     string
	pid    int
	client *priv.Client
	once   sync.Once
}

func (p *privPty) Read(b []byte) (int, error)  { return p.file.Read(b) }
func (p *privPty) Write(b []byte) (int, error) { return p.file.Write(b) }
func (p *privPty) Close() error {
	var err error
	p.once.Do(func() { err = p.file.Close() })
	return err
}
func (p *privPty) Pid() int { return p.pid }

func (p *privPty) Resize(cols, rows uint16) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return p.client.Call(ctx, "pty.resize", priv.Meta{}, map[string]any{"id": p.id, "cols": cols, "rows": rows}, nil)
}

// Terminate asks the helper to end the whole process group; the helper also reaps the shell.
func (p *privPty) Terminate(_ time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = p.client.Call(ctx, "pty.kill", priv.Meta{}, map[string]any{"id": p.id}, nil)
}
