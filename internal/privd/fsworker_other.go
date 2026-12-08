//go:build !linux

package privd

import "log/slog"

// FSWorker is a no-op off Linux (the file worker and SCM_RIGHTS hand-off are Linux-only).
type FSWorker struct{}

func NewFSWorker(*slog.Logger, string) *FSWorker { return &FSWorker{} }
func (*FSWorker) Register(*Server)               {}
func (*FSWorker) CloseAll()                      {}
