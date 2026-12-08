package storage

import (
	"context"
	"fmt"

	"github.com/serpis172/Yubeos/internal/priv"
)

// PoolWriter executes the mutating pool commands. The packaged daemon has no privilege for /dev/zfs, so
// production uses PrivilegedZFS and the helper rebuilds the argv from this validated intent; demo and unit tests
// leave it nil and the backend runs the command itself.
type PoolWriter interface {
	Create(ctx context.Context, plan Plan) error
	Scrub(ctx context.Context, pool, op string) error
	Destroy(ctx context.Context, pool string) error
	Export(ctx context.Context, pool string) error
}

// PrivilegedWrites is the writer the packaged daemon installs: pool and dataset methods over the same helper socket.
type PrivilegedWrites struct {
	*PrivilegedZFS
	*PrivilegedDatasets
}

// NewPrivilegedWrites wires both clients to one socket.
func NewPrivilegedWrites(caller priv.Caller) *PrivilegedWrites {
	return &PrivilegedWrites{PrivilegedZFS: &PrivilegedZFS{Caller: caller}, PrivilegedDatasets: &PrivilegedDatasets{Caller: caller}}
}

// PrivilegedZFS is the yubeos-priv client for storage.pool.* (docs/modules/storage.md §8).
type PrivilegedZFS struct{ Caller priv.Caller }

func (p *PrivilegedZFS) Create(ctx context.Context, plan Plan) error {
	if p.Caller == nil {
		return fmt.Errorf("%w: no privileged helper configured", ErrNotSupported)
	}
	if plan.Spec == nil {
		return fmt.Errorf("%w: plan carries no specification", ErrInvalid)
	}
	params := map[string]any{
		"pool":        plan.Spec.Name,
		"layout":      plan.Spec.Layout,
		"disks":       plan.Spec.Disks,
		"ashift":      plan.Spec.Ashift,
		"compression": plan.Spec.Compression,
		"atime":       plan.Spec.Atime,
	}
	return p.Caller.Call(ctx, "storage.pool.create", priv.Meta{}, params, nil)
}

func (p *PrivilegedZFS) Scrub(ctx context.Context, pool, op string) error {
	if p.Caller == nil {
		return fmt.Errorf("%w: no privileged helper configured", ErrNotSupported)
	}
	return p.Caller.Call(ctx, "storage.pool.scrub", priv.Meta{}, map[string]any{"pool": pool, "op": op}, nil)
}

func (p *PrivilegedZFS) Destroy(ctx context.Context, pool string) error {
	if p.Caller == nil {
		return fmt.Errorf("%w: no privileged helper configured", ErrNotSupported)
	}
	return p.Caller.Call(ctx, "storage.pool.destroy", priv.Meta{}, map[string]any{"pool": pool}, nil)
}

func (p *PrivilegedZFS) Export(ctx context.Context, pool string) error {
	if p.Caller == nil {
		return fmt.Errorf("%w: no privileged helper configured", ErrNotSupported)
	}
	return p.Caller.Call(ctx, "storage.pool.export", priv.Meta{}, map[string]any{"pool": pool}, nil)
}
