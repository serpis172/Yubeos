package vms

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Priv runs every libvirt/QEMU operation in the root helper (vm.* methods). yubeosd never executes virsh itself:
// the helper owns the allow-list and the managed directories (docs/modules/vms.md §5).
type Priv struct {
	Caller priv.Caller
}

func (p Priv) call(ctx context.Context, method string, params, result any) error {
	if p.Caller == nil {
		return ErrUnavailable
	}
	return mapPrivErr(p.Caller.Call(ctx, method, priv.Meta{}, params, result))
}

func (p Priv) Host(ctx context.Context) (Host, error) {
	var h Host
	if err := p.call(ctx, "vm.host", nil, &h); err != nil {
		return Host{}, err
	}
	return h, nil
}

func (p Priv) List(ctx context.Context) ([]VM, error) {
	var out struct {
		Items []VM `json:"items"`
	}
	if err := p.call(ctx, "vm.list", nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (p Priv) Create(ctx context.Context, spec CreateSpec) (VM, error) {
	var vm VM
	if err := p.call(ctx, "vm.create", spec, &vm); err != nil {
		return VM{}, err
	}
	return vm, nil
}

func (p Priv) Action(ctx context.Context, name, action string) error {
	return p.call(ctx, "vm.action", struct {
		Name   string `json:"name"`
		Action string `json:"action"`
	}{name, action}, nil)
}

func (p Priv) Delete(ctx context.Context, name string) error {
	return p.call(ctx, "vm.delete", struct {
		Name string `json:"name"`
	}{name}, nil)
}

// fdCaller is the helper client method that also receives a file descriptor (SCM_RIGHTS).
type fdCaller interface {
	CallFD(ctx context.Context, method string, meta priv.Meta, params, result any) (*os.File, error)
}

func (p Priv) Console(ctx context.Context, name string, cols, rows uint16) (Console, error) {
	caller, ok := p.Caller.(fdCaller)
	if !ok {
		return nil, fmt.Errorf("%w: the helper client cannot hand over a console descriptor", ErrUnavailable)
	}
	var out struct {
		ID  string `json:"id"`
		Pid int    `json:"pid"`
	}
	file, err := caller.CallFD(ctx, "vm.console", priv.Meta{}, map[string]any{"name": name, "cols": cols, "rows": rows}, &out)
	if err != nil {
		return nil, mapPrivErr(err)
	}
	if out.ID == "" || file == nil {
		if file != nil {
			_ = file.Close()
		}
		return nil, fmt.Errorf("%w: the helper returned no console session", ErrUnavailable)
	}
	return &privConsole{file: file, id: out.ID, caller: p.Caller}, nil
}

// privConsole is the daemon side of a helper-owned `virsh console` PTY.
type privConsole struct {
	file   *os.File
	id     string
	caller priv.Caller
	once   sync.Once
}

func (c *privConsole) Read(p []byte) (int, error)  { return c.file.Read(p) }
func (c *privConsole) Write(p []byte) (int, error) { return c.file.Write(p) }
func (c *privConsole) Resize(cols, rows uint16) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.caller.Call(ctx, "vm.console.resize", priv.Meta{}, map[string]any{"id": c.id, "cols": cols, "rows": rows}, nil)
}

// Close closes the local descriptor and asks the helper to end virsh (idempotent).
func (c *privConsole) Close() error {
	var err error
	c.once.Do(func() {
		err = c.file.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.caller.Call(ctx, "vm.console.kill", priv.Meta{}, map[string]any{"id": c.id}, nil)
	})
	return err
}

// mapPrivErr turns helper error codes into the sentinels the HTTP layer understands.
func mapPrivErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, priv.ErrUnavailable) {
		return fmt.Errorf("%w: %s", ErrUnavailable, priv.ErrUnavailable.Message)
	}
	var pe *priv.Error
	if errors.As(err, &pe) {
		switch pe.Code {
		case priv.CodeNotFound:
			return fmt.Errorf("%w: %s", ErrNotFound, pe.Message)
		case priv.CodeInvalidParams:
			return fmt.Errorf("%w: %s", ErrInvalid, pe.Message)
		case priv.CodeUnavailable, priv.CodeTimeout, priv.CodeForbidden:
			return fmt.Errorf("%w: %s", ErrUnavailable, pe.Message)
		}
	}
	return err
}
