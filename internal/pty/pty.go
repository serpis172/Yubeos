//go:build linux

// Package pty allocates pseudo-terminals and starts login shells on them (docs/modules/terminal.md §3).
//
// It deliberately does not decide WHO may run a shell: internal/privd resolves the Linux account and refuses
// uid 0. This package only knows how to create the terminal pair and move the child into it.
package pty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Request describes the process to start on a fresh pseudo-terminal.
type Request struct {
	Shell      string   // absolute path (required)
	Args       []string // e.g. ["-l"] for a login shell
	Env        []string
	Dir        string
	Cols, Rows uint16
	// UID/GID < 0 inherit the caller's credentials (development / same user). Supplementary Groups are applied
	// only when a credential switch happens.
	UID, GID int
	Groups   []int
	// ChownSlave >= 0 makes the pts node owned by that uid/gid. Root must do this so /dev/tty and `sudo` work
	// for the target account; ignored for non-root callers by the kernel.
	ChownSlave    int
	ChownSlaveGID int
}

// Session is one running shell attached to a PTY master.
type Session struct {
	Master *os.File
	PID    int // shell process id (also its process-group id: it is a session leader)

	cmd  *exec.Cmd
	done chan struct{}
	err  error
	once sync.Once
}

// Spawn opens a new PTY pair and starts req.Shell on the slave side as a session leader with the slave as its
// controlling terminal.
func Spawn(req Request) (*Session, error) {
	if req.Shell == "" || req.Shell[0] != '/' {
		return nil, errors.New("pty: shell must be an absolute path")
	}
	cols, rows := req.Cols, req.Rows
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	master, slavePath, err := openMaster()
	if err != nil {
		return nil, err
	}
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		return nil, fmt.Errorf("pty: open slave: %w", err)
	}
	if err := setWinsize(master, cols, rows); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, err
	}
	if req.ChownSlave >= 0 && os.Geteuid() == 0 {
		if err := os.Chown(slavePath, req.ChownSlave, req.ChownSlaveGID); err != nil {
			_ = slave.Close()
			_ = master.Close()
			return nil, fmt.Errorf("pty: chown slave: %w", err)
		}
	}

	cmd := exec.Command(req.Shell, req.Args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.Env = req.Env
	cmd.Dir = req.Dir
	attr := &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if req.UID >= 0 {
		groups := make([]uint32, 0, len(req.Groups))
		for _, g := range req.Groups {
			if g >= 0 {
				groups = append(groups, uint32(g))
			}
		}
		attr.Credential = &syscall.Credential{Uid: uint32(req.UID), Gid: uint32(req.GID), Groups: groups}
	}
	cmd.SysProcAttr = attr
	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, fmt.Errorf("pty: start shell: %w", err)
	}
	_ = slave.Close() // the child holds its own copies

	s := &Session{Master: master, PID: cmd.Process.Pid, cmd: cmd, done: make(chan struct{})}
	go func() {
		s.err = cmd.Wait()
		close(s.done)
	}()
	return s, nil
}

func openMaster() (*os.File, string, error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, "", fmt.Errorf("pty: open ptmx: %w", err)
	}
	// Unlock the slave (TIOCSPTLCK) and read its number (TIOCGPTN).
	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		_ = m.Close()
		return nil, "", fmt.Errorf("pty: unlock slave: %w", err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		_ = m.Close()
		return nil, "", fmt.Errorf("pty: slave number: %w", err)
	}
	return m, "/dev/pts/" + strconv.Itoa(n), nil
}

func setWinsize(f *os.File, cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return errors.New("pty: cols and rows must be positive")
	}
	if err := unix.IoctlSetWinsize(int(f.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols}); err != nil {
		return fmt.Errorf("pty: set window size: %w", err)
	}
	return nil
}

// Read reads output produced by the shell.
func (s *Session) Read(b []byte) (int, error) { return s.Master.Read(b) }

// Write sends input to the shell.
func (s *Session) Write(b []byte) (int, error) { return s.Master.Write(b) }

// Resize sets the terminal window size; the kernel sends SIGWINCH to the foreground process group.
func (s *Session) Resize(cols, rows uint16) error { return setWinsize(s.Master, cols, rows) }

// Pid returns the shell process id.
func (s *Session) Pid() int { return s.PID }

// Signal sends sig to the shell's process group (a session leader is its own group).
func (s *Session) Signal(sig syscall.Signal) error {
	err := syscall.Kill(-s.PID, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// Terminate asks the shell (and its job-control group) to exit, escalating to SIGKILL after grace.
func (s *Session) Terminate(grace time.Duration) {
	if grace <= 0 {
		grace = 2 * time.Second
	}
	_ = s.Signal(syscall.SIGHUP)
	select {
	case <-s.done:
		return
	case <-time.After(grace):
	}
	_ = s.Signal(syscall.SIGKILL)
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
	}
}

// Done is closed when the shell has exited and been reaped.
func (s *Session) Done() <-chan struct{} { return s.done }

// Wait blocks until the shell exits and returns the exit error (nil for status 0).
func (s *Session) Wait() error {
	<-s.done
	return s.err
}

// ExitCode returns the shell's exit status, or -1 when it was killed by a signal / not finished yet.
func (s *Session) ExitCode() int {
	select {
	case <-s.done:
	default:
		return -1
	}
	var ee *exec.ExitError
	if errors.As(s.err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
			return ws.ExitStatus()
		}
		return -1
	}
	if s.err == nil {
		return 0
	}
	return -1
}

// Close closes the master side (the shell receives SIGHUP). It is idempotent.
func (s *Session) Close() error {
	var err error
	s.once.Do(func() { err = s.Master.Close() })
	return err
}
