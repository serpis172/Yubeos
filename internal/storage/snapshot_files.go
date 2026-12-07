package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Single-file restore from a snapshot (docs/ROADMAP.md Item 6). A snapshot is browsable at
// <mountpoint>/.zfs/snapshot/<name>/ on the live filesystem, so one file can be copied back without rolling the whole
// dataset back and losing everything written since. The helper resolves the mountpoint and performs the copy; the
// daemon only chooses a dataset, a snapshot and a path inside it.
const (
	MaxSnapshotDiffEntries = 500
	SnapshotAdded          = "added"    // present now, not in the snapshot
	SnapshotModified       = "modified" // different content since the snapshot
	SnapshotRemoved        = "removed"  // in the snapshot, gone now
	SnapshotRenamed        = "renamed"  // in the snapshot at Path, now at To
)

// SnapshotChange is one path that differs between a snapshot and the live dataset. Path is the path in the snapshot
// (what a restore reads), To the current path of a renamed file.
type SnapshotChange struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	To   string `json:"to,omitempty"`
}

// SnapshotFileRestore is the result of restoring one file.
type SnapshotFileRestore struct {
	Dataset   string `json:"dataset"`
	Snapshot  string `json:"snapshot"`
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes"`
}

// SnapshotFiles compares a snapshot with the live dataset and restores one file from it. The mock and the privileged
// helper implement it; a plain ZFS backend without the helper leaves it nil.
type SnapshotFiles interface {
	DiffSnapshot(ctx context.Context, dataset, short string) ([]SnapshotChange, error)
	RestoreSnapshotFile(ctx context.Context, dataset, short, path string) (int64, error)
}

// NormalizeSnapshotPath accepts a path inside a dataset: relative, no `..`, no empty component, and never inside the
// `.zfs` metadata directory (a snapshot of a snapshot is not data). A leading slash is accepted because `zfs diff`
// prints paths that way; it is removed before returning.
func NormalizeSnapshotPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "/")
	if p == "" || len(p) > 4096 {
		return "", fmt.Errorf("%w: a path is 1..4096 characters", ErrInvalid)
	}
	if strings.ContainsAny(p, "\x00\n\r") {
		return "", fmt.Errorf("%w: a path cannot contain control characters", ErrInvalid)
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("%w: %q is not a path inside the dataset", ErrInvalid, p)
		}
		if part == ".zfs" {
			return "", fmt.Errorf("%w: .zfs is the snapshot directory, not data", ErrInvalid)
		}
	}
	return p, nil
}

func (s *Service) snapshotFiles() SnapshotFiles {
	if s.Writes != nil {
		if f, ok := s.Writes.(SnapshotFiles); ok {
			return f
		}
	}
	if f, ok := s.B.(SnapshotFiles); ok {
		return f
	}
	return unsupportedSnapshotFiles{}
}

// DiffSnapshot lists what changed between a snapshot and the live dataset, newest path order. The privileged helper
// runs `zfs diff -H`.
func (s *Service) DiffSnapshot(ctx context.Context, dataset, short string) ([]SnapshotChange, error) {
	name, err := NormalizeDatasetName(dataset)
	if err != nil {
		return nil, err
	}
	if short, err = NormalizeSnapshotName(short); err != nil {
		return nil, err
	}
	changes, err := s.snapshotFiles().DiffSnapshot(ctx, name, short)
	if err != nil {
		return nil, err
	}
	out := make([]SnapshotChange, 0, len(changes))
	for _, c := range changes {
		path, err := NormalizeSnapshotPath(c.Path)
		if err != nil {
			continue // zfs never prints such a path; drop it rather than offer a restore that cannot work
		}
		c.Path = path
		if c.To != "" {
			if to, err := NormalizeSnapshotPath(c.To); err == nil {
				c.To = to
			} else {
				c.To = ""
			}
		}
		out = append(out, c)
		if len(out) >= MaxSnapshotDiffEntries {
			break
		}
	}
	return out, nil
}

// RestoreSnapshotFile copies one file from the snapshot over the live one. It overwrites the current content, which is
// why it is destructive and needs the full `dataset@snapshot` typed back plus a step-up, exactly like a rollback.
func (s *Service) RestoreSnapshotFile(ctx context.Context, dataset, short, path, typed string) (SnapshotFileRestore, error) {
	name, err := NormalizeDatasetName(dataset)
	if err != nil {
		return SnapshotFileRestore{}, err
	}
	if short, err = NormalizeSnapshotName(short); err != nil {
		return SnapshotFileRestore{}, err
	}
	clean, err := NormalizeSnapshotPath(path)
	if err != nil {
		return SnapshotFileRestore{}, err
	}
	if typed != name+"@"+short {
		return SnapshotFileRestore{}, fmt.Errorf("%w: type dataset@snapshot to confirm", ErrInvalid)
	}
	size, err := s.snapshotFiles().RestoreSnapshotFile(ctx, name, short, clean)
	if err != nil {
		return SnapshotFileRestore{}, err
	}
	return SnapshotFileRestore{Dataset: name, Snapshot: short, Path: clean, SizeBytes: size}, nil
}

type unsupportedSnapshotFiles struct{}

func (unsupportedSnapshotFiles) DiffSnapshot(context.Context, string, string) ([]SnapshotChange, error) {
	return nil, fmt.Errorf("%w: browsing a snapshot needs the privileged helper", ErrNotSupported)
}

func (unsupportedSnapshotFiles) RestoreSnapshotFile(context.Context, string, string, string) (int64, error) {
	return 0, fmt.Errorf("%w: restoring a file needs the privileged helper", ErrNotSupported)
}

// DiffSnapshot lists the changed paths through yubeos-priv (storage.snapshot.diff).
func (p *PrivilegedDatasets) DiffSnapshot(ctx context.Context, dataset, short string) ([]SnapshotChange, error) {
	if p == nil || p.Caller == nil {
		return nil, fmt.Errorf("%w: no privileged helper configured", ErrNotSupported)
	}
	var out struct {
		Items []SnapshotChange `json:"items"`
	}
	if err := p.Caller.Call(ctx, "storage.snapshot.diff", priv.Meta{},
		map[string]any{"dataset": dataset, "snapshot": short}, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// RestoreSnapshotFile copies one file through yubeos-priv (storage.snapshot.restore) and returns its size.
func (p *PrivilegedDatasets) RestoreSnapshotFile(ctx context.Context, dataset, short, path string) (int64, error) {
	if p == nil || p.Caller == nil {
		return 0, fmt.Errorf("%w: no privileged helper configured", ErrNotSupported)
	}
	var out struct {
		SizeBytes int64 `json:"sizeBytes"`
	}
	if err := p.Caller.Call(ctx, "storage.snapshot.restore", priv.Meta{},
		map[string]any{"dataset": dataset, "snapshot": short, "path": path}, &out); err != nil {
		return 0, err
	}
	return out.SizeBytes, nil
}
