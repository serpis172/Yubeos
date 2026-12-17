//go:build linux

package privd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
	"github.com/serpis172/Yubeos/internal/pty"
)

// MaxPTYSessions bounds concurrent terminals across all users (terminal.maxSessionsPerUser is enforced by yubeosd).
const MaxPTYSessions = 64

// PTY implements the terminal side of the helper: pty.spawn allocates the pair and starts the account's login
// shell, pty.resize forwards window changes, pty.kill terminates the whole process group.
//
// Authority rules enforced here, not in the daemon:
//   - uid 0 is never allowed (a compromised daemon must not obtain a root shell);
//   - spawning for another account requires the helper to run as root; without root only the helper's own uid;
//   - the shell must be an absolute path that exists.
type PTY struct {
	log      *slog.Logger
	mu       sync.Mutex
	sessions map[string]*pty.Session
	// systemdRun is a test override for the systemd-run binary path; empty looks it up on PATH (A-11).
	systemdRun string
}

func NewPTY(log *slog.Logger) *PTY {
	if log == nil {
		log = slog.Default()
	}
	return &PTY{log: log, sessions: map[string]*pty.Session{}}
}

// Register adds the pty.* methods to s.
func (p *PTY) Register(s *Server) {
	s.Register(Method{Name: "pty.spawn", Class: Mutate, Handle: p.spawn})
	s.Register(Method{Name: "pty.resize", Class: Mutate, Handle: p.resize})
	s.Register(Method{Name: "pty.kill", Class: Destructive, Handle: p.kill})
}

// CloseAll terminates every session (helper shutdown).
func (p *PTY) CloseAll() {
	p.mu.Lock()
	sessions := make([]*pty.Session, 0, len(p.sessions))
	for id, s := range p.sessions {
		sessions = append(sessions, s)
		delete(p.sessions, id)
	}
	p.mu.Unlock()
	for _, s := range sessions {
		s.Terminate(2 * time.Second)
		_ = s.Close()
	}
}

type ptySpawnParams struct {
	User  string `json:"user"`
	Shell string `json:"shell,omitempty"`
	Cols  uint16 `json:"cols"`
	Rows  uint16 `json:"rows"`
}

type ptySpawnResult struct {
	ID  string `json:"id"`
	Pid int    `json:"pid"`

	fd *os.File
}

// TakeFD lets privd attach the master descriptor to the response (SCM_RIGHTS); the JSON carries only id/pid.
func (r *ptySpawnResult) TakeFD() *os.File {
	f := r.fd
	r.fd = nil
	return f
}

type ptyIDParams struct {
	ID   string `json:"id"`
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
}

func (p *PTY) spawn(ctx context.Context, meta priv.Meta, raw json.RawMessage) (any, error) {
	req, err := Decode[ptySpawnParams](raw)
	if err != nil {
		return nil, err
	}
	if req.User == "" {
		return nil, priv.Errorf(priv.CodeInvalidParams, "user is required")
	}
	if req.Cols == 0 || req.Rows == 0 || req.Cols > 1000 || req.Rows > 1000 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "cols and rows must be 1..1000")
	}
	acct, err := lookupAccount(req.User)
	if err != nil {
		return nil, priv.Errorf(priv.CodeNotFound, "unknown Linux account")
	}
	if acct.uid == 0 {
		return nil, priv.Errorf(priv.CodeForbidden, "terminal sessions for root are not allowed")
	}
	euid := os.Geteuid()
	if euid != 0 && acct.uid != euid {
		return nil, priv.Errorf(priv.CodeForbidden, "spawning a session for another account requires root")
	}
	// /usr/sbin/nologin and /bin/false exist to deny interactive login; a helper that runs as root must not hand
	// that account a shell just because the daemon asked for one (terminal.shell or a crafted request).
	if refuseNoLogin(acct.shell, euid) {
		p.log.Warn("pty: refused, account has no login shell", "user", acct.name, "shell", acct.shell, "actor", meta.Actor, "ip", meta.IP, "reqId", meta.ReqID)
		return nil, priv.Errorf(priv.CodeForbidden, "account %s has no login shell", acct.name)
	}
	shell := req.Shell
	if shell == "" {
		shell = acct.shell
	}
	if !filepath.IsAbs(shell) {
		return nil, priv.Errorf(priv.CodeInvalidParams, "shell must be an absolute path")
	}
	if fi, err := os.Stat(shell); err != nil || fi.IsDir() {
		return nil, priv.Errorf(priv.CodeInvalidParams, "shell does not exist")
	}
	home := acct.home
	if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
		home = "/"
	}

	p.mu.Lock()
	n := len(p.sessions)
	p.mu.Unlock()
	if n >= MaxPTYSessions {
		return nil, priv.Errorf(priv.CodeUnavailable, "too many terminal sessions on this host")
	}

	spec := pty.Request{
		Shell: shell, Args: []string{"-l"}, Env: loginEnv(acct), Dir: home,
		Cols: req.Cols, Rows: req.Rows, UID: -1, GID: -1, ChownSlave: -1,
	}
	if euid == 0 {
		spec.UID, spec.GID, spec.Groups = acct.uid, acct.gid, acct.groups
		spec.ChownSlave, spec.ChownSlaveGID = acct.uid, acct.gid
	}
	var sess *pty.Session
	// Preferred path on a real host (A-11, ADR-0014): a transient systemd service opens a PAM login session for the
	// account, so sudo, loginctl and writes under $HOME work even though the helper itself is sandboxed. The direct
	// fork remains the fallback when systemd-run is absent, the helper is not root, or the transient unit fails.
	if euid == 0 {
		if sr := p.systemdRunPath(); sr != "" {
			unit := "yubeos-term-" + randomID()[:12]
			var serr error
			sess, serr = pty.Spawn(systemdRunSpec(sr, acct, shell, home, unit, req.Cols, req.Rows))
			if serr != nil {
				p.log.Warn("pty: systemd-run spawn failed; using the direct spawner", "user", acct.name, "unit", unit, "err", serr)
				sess = nil
			}
		}
	}
	if sess == nil {
		var serr error
		sess, serr = pty.Spawn(spec)
		if serr != nil {
			p.log.Error("pty: spawn failed", "user", acct.name, "reqId", meta.ReqID, "err", serr)
			return nil, priv.Errorf(priv.CodeInternal, "cannot start the shell")
		}
	}
	// Duplicate the master for the wire: the session keeps its own descriptor and may exit at any moment.
	dup, err := syscall.Dup(int(sess.Master.Fd()))
	if err != nil {
		sess.Terminate(time.Second)
		_ = sess.Close()
		return nil, priv.Errorf(priv.CodeInternal, "cannot duplicate the terminal descriptor")
	}
	id := randomID()
	p.mu.Lock()
	p.sessions[id] = sess
	p.mu.Unlock()
	go func() {
		waitErr := sess.Wait()
		p.mu.Lock()
		delete(p.sessions, id)
		p.mu.Unlock()
		_ = sess.Close()
		p.log.Info("pty: session ended", "id", id, "user", acct.name, "pid", sess.Pid(), "exitCode", sess.ExitCode(), "err", waitErr)
	}()
	p.log.Info("pty: session started", "id", id, "user", acct.name, "actor", meta.Actor, "ip", meta.IP, "reqId", meta.ReqID, "pid", sess.Pid())
	return &ptySpawnResult{ID: id, Pid: sess.Pid(), fd: os.NewFile(uintptr(dup), "pty-master")}, nil
}

func (p *PTY) resize(_ context.Context, meta priv.Meta, raw json.RawMessage) (any, error) {
	req, err := Decode[ptyIDParams](raw)
	if err != nil {
		return nil, err
	}
	if req.Cols == 0 || req.Rows == 0 || req.Cols > 1000 || req.Rows > 1000 {
		return nil, priv.Errorf(priv.CodeInvalidParams, "cols and rows must be 1..1000")
	}
	sess := p.lookup(req.ID)
	if sess == nil {
		return nil, priv.Errorf(priv.CodeNotFound, "no such terminal session")
	}
	if err := sess.Resize(req.Cols, req.Rows); err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "cannot resize the terminal")
	}
	_ = meta
	return nil, nil
}

func (p *PTY) kill(_ context.Context, meta priv.Meta, raw json.RawMessage) (any, error) {
	req, err := Decode[ptyIDParams](raw)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	sess := p.sessions[req.ID]
	delete(p.sessions, req.ID)
	p.mu.Unlock()
	if sess == nil {
		return nil, nil // already gone: idempotent
	}
	p.log.Info("pty: session killed", "id", req.ID, "actor", meta.Actor, "ip", meta.IP, "reqId", meta.ReqID)
	sess.Terminate(2 * time.Second)
	_ = sess.Close()
	return nil, nil
}

func (p *PTY) lookup(id string) *pty.Session {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions[id]
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

// loginEnv is built here, never supplied by the daemon: no LD_*/PAM_* injection into a shell the helper
// starts, and no secrets. A login shell (-l) then sources /etc/profile for the account's own PATH.
// systemdRunPath returns the systemd-run binary to use: an explicit test override or the one on PATH ("" if absent).
func (p *PTY) systemdRunPath() string {
	if p.systemdRun != "" {
		return p.systemdRun
	}
	path, err := exec.LookPath("systemd-run")
	if err != nil {
		return ""
	}
	return path
}

// systemdRunSpec builds the PTY declaration that runs `systemd-run --pty` on our slave for the account. It runs as
// root (the helper) and drops to the target account inside the transient service (`--uid`, `--gid`), which gets a
// PAM session from systemd-logind; the login environment reaches the service through `--setenv`.
func systemdRunSpec(sr string, acct *account, shell, home, unit string, cols, rows uint16) pty.Request {
	env := loginEnv(acct)
	args := []string{
		"--pty", "--quiet", "--collect", "--unit=" + unit, "--description=Yubeos terminal",
		"--uid=" + acct.name, "--gid=" + strconv.Itoa(acct.gid), "--working-directory=" + home,
	}
	for _, kv := range env {
		args = append(args, "--setenv="+kv)
	}
	args = append(args, "--", shell, "-l")
	return pty.Request{
		Shell: sr, Args: args, Env: []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root"},
		Dir: "/", Cols: cols, Rows: rows, UID: -1, GID: -1, ChownSlave: acct.uid, ChownSlaveGID: acct.gid,
	}
}

func loginEnv(a *account) []string {
	return []string{
		"HOME=" + a.home,
		"USER=" + a.name,
		"LOGNAME=" + a.name,
		"SHELL=" + a.shell,
		"TERM=xterm-256color",
		"LANG=C.UTF-8",
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}
}

// refuseNoLogin reports whether a spawn must be refused because the account's passwd entry denies login while the
// helper would be starting the shell as a different identity. Without root the helper can only run as itself, so the
// account already made that choice by running the helper.
func refuseNoLogin(passwdShell string, euid int) bool {
	if euid != 0 {
		return false
	}
	switch filepath.Base(passwdShell) {
	case "nologin", "false":
		return true
	}
	return false
}
