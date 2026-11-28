//go:build !linux

package privd

import "log/slog"

// PTY is a no-op off Linux (there is no PTY/SCM_RIGHTS terminal there).
type PTY struct{}

func NewPTY(*slog.Logger) *PTY { return &PTY{} }
func (*PTY) Register(*Server)  {}
func (*PTY) CloseAll()         {}
