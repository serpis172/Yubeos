//go:build !linux

package pty

import (
	"errors"
	"time"
)

// errUnsupported: pseudo-terminals are a Linux feature. This stub keeps the package buildable on other
// platforms so that its exported API stays type-checked against the Linux implementation.
var errUnsupported = errors.New("pty: only supported on Linux")

// Request describes the process to start on a fresh pseudo-terminal (unused off Linux).
type Request struct {
	Shell         string
	Args          []string
	Env           []string
	Dir           string
	Cols, Rows    uint16
	UID, GID      int
	Groups        []int
	ChownSlave    int
	ChownSlaveGID int
}

// Session is one running shell attached to a PTY master (unused off Linux).
type Session struct{}

// Spawn reports that pseudo-terminals are unavailable off Linux.
func Spawn(Request) (*Session, error) { return nil, errUnsupported }

func (*Session) Read([]byte) (int, error)    { return 0, errUnsupported }
func (*Session) Write([]byte) (int, error)   { return 0, errUnsupported }
func (*Session) Resize(uint16, uint16) error { return errUnsupported }
func (*Session) Pid() int                    { return 0 }
func (*Session) Terminate(time.Duration)     {}
func (*Session) Close() error                { return nil }
