//go:build linux

package privd

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/serpis172/Yubeos/internal/priv"
	"golang.org/x/sys/unix"
)

// MaxFSWorkers bounds concurrent file workers across all accounts (the daemon keeps one per active user session).
const MaxFSWorkers = 64

// FSWorker implements fsworker.spawn: it starts cmd/yubeos-fsworker with one Linux account's real credentials and a
// socketpair, then hands the daemon-side descriptor back over SCM_RIGHTS (ADR-0015 addendum, stage 2).
//
// Authority rules enforced here, not in the daemon:
//   - uid 0 is never allowed: the worker would be a root file server;
//   - spawning for another account requires the helper to run as root; without root only the helper's own uid;
//   - the binary must be an absolute path to an executable regular file.
type FSWorker struct {
	log    *slog.Logger
	binary string
	mu     sync.Mutex
	procs  map[string]*exec.Cmd
}

// NewFSWorker builds the spawner. An empty binary means "next to this executable" (or $YUBEOS_FSWORKER, for tests
// and development installs).
func NewFSWorker(log *slog.Logger, binary string) *FSWorker {
	if log == nil {
		log = slog.Default()
	}
	if binary == "" {
		binary = os.Getenv("YUBEOS_FSWORKER")
	}
	if binary == "" {
		if exe, err := os.Executable(); err == nil {
			binary = filepath.Join(filepath.Dir(exe), "yubeos-fsworker")
		}
	}
	return &FSWorker{log: log, binary: binary, procs: map[string]*exec.Cmd{}}
}

// Register adds fsworker.spawn to s.
func (w *FSWorker) Register(s *Server) {
	s.Register(Method{Name: "fsworker.spawn", Class: Mutate, Handle: w.spawn})
}

// CloseAll terminates every worker the helper started (helper shutdown).
func (w *FSWorker) CloseAll() {
	w.mu.Lock()
	procs := make([]*exec.Cmd, 0, len(w.procs))
	for id, cmd := range w.procs {
		procs = append(procs, cmd)
		delete(w.procs, id)
	}
	w.mu.Unlock()
	for _, cmd := range procs {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
}

type fsSpawnParams struct {
	User string `json:"user"`
}

type fsSpawnResult struct {
	ID  string `json:"id"`
	Pid int    `json:"pid"`

	fd *os.File
}

// TakeFD lets privd attach the socketpair endpoint to the response (SCM_RIGHTS); the JSON carries only id/pid.
func (r *fsSpawnResult) TakeFD() *os.File {
	f := r.fd
	r.fd = nil
	return f
}

func (w *FSWorker) spawn(_ context.Context, meta priv.Meta, raw json.RawMessage) (any, error) {
	req, err := Decode[fsSpawnParams](raw)
	if err != nil {
		return nil, err
	}
	if req.User == "" {
		return nil, priv.Errorf(priv.CodeInvalidParams, "user is required")
	}
	acct, err := lookupAccount(req.User)
	if err != nil {
		return nil, priv.Errorf(priv.CodeNotFound, "unknown Linux account")
	}
	if acct.uid == 0 {
		return nil, priv.Errorf(priv.CodeForbidden, "file workers for root are not allowed")
	}
	euid := os.Geteuid()
	if euid != 0 && acct.uid != euid {
		return nil, priv.Errorf(priv.CodeForbidden, "spawning a file worker for another account requires root")
	}
	if !filepath.IsAbs(w.binary) {
		return nil, priv.Errorf(priv.CodeUnavailable, "the file worker binary is not configured")
	}
	if fi, err := os.Stat(w.binary); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return nil, priv.Errorf(priv.CodeUnavailable, "the file worker binary is missing or not executable")
	}

	w.mu.Lock()
	n := len(w.procs)
	w.mu.Unlock()
	if n >= MaxFSWorkers {
		return nil, priv.Errorf(priv.CodeUnavailable, "too many file workers on this host")
	}

	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "cannot create the worker socket")
	}
	child := os.NewFile(uintptr(pair[0]), "fsworker-child")
	parent := os.NewFile(uintptr(pair[1]), "fsworker-parent")
	fail := func(code string, msg string) (any, error) {
		_ = child.Close()
		_ = parent.Close()
		return nil, priv.Errorf(code, "%s", msg)
	}

	// The environment is built here, never supplied by the daemon: no LD_*/PAM_* injection, no secrets.
	cmd := exec.Command(w.binary, "-fd", "3")
	cmd.Env = []string{
		"HOME=" + acct.home,
		"USER=" + acct.name,
		"LOGNAME=" + acct.name,
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"LANG=C.UTF-8",
	}
	cmd.ExtraFiles = []*os.File{child}
	if euid == 0 {
		groups := make([]uint32, 0, len(acct.groups))
		for _, g := range acct.groups {
			if g > 0 {
				groups = append(groups, uint32(g))
			}
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{
			Uid: uint32(acct.uid), Gid: uint32(acct.gid), Groups: groups,
		}}
	}
	if err := cmd.Start(); err != nil {
		return fail(priv.CodeInternal, fmt.Sprintf("cannot start the file worker: %v", err))
	}
	_ = child.Close() // the child has its own copy after exec

	id := randomID()
	w.mu.Lock()
	w.procs[id] = cmd
	w.mu.Unlock()
	go func() {
		waitErr := cmd.Wait()
		w.mu.Lock()
		delete(w.procs, id)
		w.mu.Unlock()
		w.log.Info("fsworker: exited", "id", id, "user", acct.name, "pid", cmd.Process.Pid, "err", waitErr)
	}()
	w.log.Info("fsworker: started", "id", id, "user", acct.name, "pid", cmd.Process.Pid,
		"actor", meta.Actor, "ip", meta.IP, "reqId", meta.ReqID)
	return &fsSpawnResult{ID: id, Pid: cmd.Process.Pid, fd: parent}, nil
}
