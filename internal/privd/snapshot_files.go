package privd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Browsing a snapshot and restoring one file from it (docs/ROADMAP.md Item 6). A snapshot is visible at
// <mountpoint>/.zfs/snapshot/<name>/; the helper resolves the mountpoint with `zfs get`, then copies one regular file
// back. It never accepts a mountpoint, a source directory or a flag from the caller, so the worst a compromised daemon
// can do here is overwrite a path inside a dataset it already manages.
//
// The copy itself lives in snapshot_restore_linux.go: it resolves both the snapshot path and the live one through
// directory descriptors with O_NOFOLLOW (openat2 with RESOLVE_NO_SYMLINKS where the kernel has it), so a symlink in
// any component is refused instead of followed and swapping a directory for a symlink between a check and an open
// cannot redirect root.
const maxSnapshotDiffEntries = 500

type snapshotDiffParams struct {
	Dataset  string `json:"dataset"`
	Snapshot string `json:"snapshot"`
}

type snapshotRestoreFileParams struct {
	Dataset  string `json:"dataset"`
	Snapshot string `json:"snapshot"`
	Path     string `json:"path"`
}

type snapshotChange struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	To   string `json:"to,omitempty"`
}

// unsafeRestore is a refusal the request caused: a symlink, a directory, or a destination that is not a regular file.
// The handler answers invalid params for it instead of reporting a helper failure.
type unsafeRestore struct{ msg string }

func (e unsafeRestore) Error() string { return e.msg }

func refuseRestore(format string, args ...any) error {
	return unsafeRestore{msg: fmt.Sprintf(format, args...)}
}

// RegisterSnapshotFiles adds the read-only diff and the single-file restore.
func RegisterSnapshotFiles(s *Server) {
	// A diff reads, but `zfs diff` on a large dataset can outlast the 10 s read ceiling, so it uses the mutate timeout.
	s.Register(Method{Name: "storage.snapshot.diff", Class: Mutate, Handle: snapshotDiff})
	s.Register(Method{Name: "storage.snapshot.restore", Class: Destructive, Handle: snapshotRestoreFile})
}

func snapshotDiff(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[snapshotDiffParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkSnapshot(in.Dataset, in.Snapshot); pe != nil {
		return nil, pe
	}
	out, err := execZFS(ctx, "diff", "-H", in.Dataset+"@"+in.Snapshot)
	if err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "zfs diff failed: %s", strings.TrimSpace(string(out)))
	}
	return map[string]any{"items": parseSnapshotDiff(out)}, nil
}

// parseSnapshotDiff reads `zfs diff -H` lines: <type>\t<path>, and for a rename <type>\t<old>\t<new>. Anything it does
// not understand is skipped instead of guessed at.
func parseSnapshotDiff(out []byte) []snapshotChange {
	items := []snapshotChange{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 2 {
			continue
		}
		var kind string
		switch f[0] {
		case "+":
			kind = "added"
		case "-":
			kind = "removed"
		case "M":
			kind = "modified"
		case "R":
			kind = "renamed"
		default:
			continue
		}
		path, err := normalizeSnapshotPath(f[1])
		if err != nil {
			continue
		}
		change := snapshotChange{Kind: kind, Path: path}
		if kind == "renamed" && len(f) >= 3 {
			if to, err := normalizeSnapshotPath(f[2]); err == nil {
				change.To = to
			}
		}
		items = append(items, change)
		if len(items) >= maxSnapshotDiffEntries {
			break
		}
	}
	return items
}

func snapshotRestoreFile(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[snapshotRestoreFileParams](raw)
	if err != nil {
		return nil, err
	}
	if pe := checkSnapshot(in.Dataset, in.Snapshot); pe != nil {
		return nil, pe
	}
	rel, nerr := normalizeSnapshotPath(in.Path)
	if nerr != nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "%s", nerr)
	}
	out, err := execZFS(ctx, "get", "-H", "-o", "value", "mountpoint", in.Dataset)
	if err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "zfs get mountpoint failed: %s", strings.TrimSpace(string(out)))
	}
	root, perr := snapshotMountpoint(string(out))
	if perr != nil {
		return nil, perr
	}
	size, err := restoreFileFromSnapshot(root, in.Snapshot, rel)
	if err != nil {
		var refusal unsafeRestore
		switch {
		case errors.As(err, &refusal):
			return nil, priv.Errorf(priv.CodeInvalidParams, "%s", refusal.Error())
		case errors.Is(err, os.ErrNotExist):
			return nil, priv.Errorf(priv.CodeNotFound, "%q is not in %s@%s", rel, in.Dataset, in.Snapshot)
		}
		return nil, priv.Errorf(priv.CodeInternal, "cannot restore %q: %v", rel, err)
	}
	return map[string]any{"path": rel, "sizeBytes": size}, nil
}

// snapshotMountpoint validates `zfs get -H -o value mountpoint`: an absolute directory that is neither `/` nor a
// property placeholder. Restoring into `/` would let one file land on the host.
func snapshotMountpoint(out string) (string, *priv.Error) {
	mp := strings.TrimSpace(out)
	switch mp {
	case "", "/", "none", "legacy", "-":
		return "", priv.Errorf(priv.CodeInvalidParams, "dataset has no usable mountpoint (%q)", mp)
	}
	if !filepath.IsAbs(mp) {
		return "", priv.Errorf(priv.CodeInvalidParams, "dataset mountpoint is relative (%q)", mp)
	}
	return filepath.Clean(mp), nil
}

// normalizeSnapshotPath mirrors storage.NormalizeSnapshotPath in the helper: no absolute path, no `..`, no empty
// component and nothing inside `.zfs`.
func normalizeSnapshotPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "/")
	if p == "" || len(p) > 4096 {
		return "", fmt.Errorf("a path is 1..4096 characters")
	}
	if strings.ContainsAny(p, "\x00\n\r") {
		return "", fmt.Errorf("a path cannot contain control characters")
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("%q is not a path inside the dataset", p)
		}
		if part == ".zfs" {
			return "", fmt.Errorf(".zfs is the snapshot directory, not data")
		}
	}
	return p, nil
}
