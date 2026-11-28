//go:build !linux

package terminal

import (
	"context"
	"errors"

	"github.com/serpis172/Yubeos/internal/priv"
)

// errUnsupported: terminals need Linux PTYs; the daemon still builds and runs elsewhere (the route answers 503).
var errUnsupported = errors.New("terminal: only supported on Linux")

// LocalSpawner is a stub off Linux.
type LocalSpawner struct{ Shell string }

func (LocalSpawner) Spawn(context.Context, SpawnRequest) (Pty, error) { return nil, errUnsupported }

// PrivSpawner is a stub off Linux.
type PrivSpawner struct {
	Client *priv.Client
	Shell  string
}

func (PrivSpawner) Spawn(context.Context, SpawnRequest) (Pty, error) { return nil, errUnsupported }
