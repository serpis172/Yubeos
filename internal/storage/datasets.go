package storage

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Datasets and snapshots (docs/ROADMAP.md Item 6). The daemon validates the intent; the helper rebuilds the argv from
// closed sets exactly like storage.pool.*, because `zfs create/destroy/rollback` run as root in yubeos-priv.
var (
	datasetNameRE  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,63}(/[A-Za-z0-9_.:-]{1,64}){0,8}$`)
	snapshotNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
	// MaxQuota bounds a quota at 1 PiB: a typo of extra digits then fails instead of pinning the filesystem.
	MaxQuota = int64(1) << 50
	// MaxSnapshotsPerDataset caps both the listing and one prune call.
	MaxSnapshotsPerDataset = 500
)

// DatasetCreate is the request to create a filesystem inside an existing pool.
type DatasetCreate struct {
	Pool        string `json:"pool"`
	Name        string `json:"name"` // the part after the pool, e.g. "media" or "media/films"
	QuotaBytes  int64  `json:"quotaBytes"`
	Compression string `json:"compression"`
}

// DatasetSet changes the properties of an existing dataset. A nil field is left alone.
type DatasetSet struct {
	Dataset     string  `json:"dataset"`
	QuotaBytes  *int64  `json:"quotaBytes,omitempty"`
	Compression *string `json:"compression,omitempty"`
}

// Snapshot is one snapshot of a dataset. Name is the full `dataset@snapshot`, Short the part after `@`.
type Snapshot struct {
	Name      string `json:"name"`
	Dataset   string `json:"dataset"`
	Short     string `json:"snapshot"`
	UsedBytes int64  `json:"usedBytes"`
	Creation  int64  `json:"creation"` // Unix seconds
}

// DatasetWriter executes the dataset and snapshot commands. Production uses PrivilegedDatasets (the packaged daemon
// has no /dev/zfs access); demo and tests leave it nil and the mock backend runs them in memory.
type DatasetWriter interface {
	CreateDataset(ctx context.Context, in DatasetCreate) error
	SetDataset(ctx context.Context, in DatasetSet) error
	RenameDataset(ctx context.Context, from, to string) error
	DestroyDataset(ctx context.Context, name string, recursive bool) error
	CreateSnapshot(ctx context.Context, dataset, short string) error
	DestroySnapshot(ctx context.Context, dataset, short string) error
	RollbackSnapshot(ctx context.Context, dataset, short string) error
}

// SnapshotReader lists snapshots. The ZFS backend reads them with `zfs list -t snapshot -d 1`.
type SnapshotReader interface {
	Snapshots(ctx context.Context, dataset string) ([]Snapshot, error)
}

// DatasetBackend is implemented by the mock so --demo can create datasets and snapshots without ZFS.
type DatasetBackend interface {
	DatasetWriter
	SnapshotReader
}

// NormalizeDatasetName accepts `pool/dataset` (and nested names) without `..`, a leading dash or a trailing slash.
func NormalizeDatasetName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 || strings.Contains(name, "..") || strings.HasPrefix(name, "-") || strings.HasSuffix(name, "/") {
		return "", fmt.Errorf("%w: %q is not a dataset name", ErrInvalid, name)
	}
	if !datasetNameRE.MatchString(name) {
		return "", fmt.Errorf("%w: a dataset name is pool/name with letters, digits, '.', '_', ':' or '-'", ErrInvalid)
	}
	return name, nil
}

// NormalizeSnapshotName accepts the short snapshot name (after the `@`).
func NormalizeSnapshotName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !snapshotNameRE.MatchString(name) {
		return "", fmt.Errorf("%w: a snapshot name is 1..64 characters: letters, digits, '.', ':', '_' or '-'", ErrInvalid)
	}
	return name, nil
}

// NormalizeCompression maps a user value to the allow-list zfs accepts.
func NormalizeCompression(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return "lz4", nil
	}
	switch v {
	case "lz4", "zstd", "gzip", "off":
		return v, nil
	}
	return "", fmt.Errorf("%w: compression must be lz4, zstd, gzip or off", ErrInvalid)
}

func checkQuota(n int64) error {
	if n < 0 || n > MaxQuota {
		return fmt.Errorf("%w: the quota must be between 0 (none) and 1 PiB", ErrInvalid)
	}
	return nil
}

// CreateDataset validates a creation request and executes it. The pool must already exist.
func (s *Service) CreateDataset(ctx context.Context, in DatasetCreate) (Dataset, error) {
	if strings.TrimSpace(in.Pool) == "" {
		return Dataset{}, fmt.Errorf("%w: a dataset needs a pool", ErrInvalid)
	}
	name, err := NormalizeDatasetName(in.Name)
	if err != nil {
		return Dataset{}, err
	}
	if strings.Contains(name, "@") {
		return Dataset{}, fmt.Errorf("%w: a dataset name cannot contain '@'", ErrInvalid)
	}
	full := in.Pool + "/" + name
	if full, err = NormalizeDatasetName(full); err != nil {
		return Dataset{}, err
	}
	if err := checkQuota(in.QuotaBytes); err != nil {
		return Dataset{}, err
	}
	if in.Compression, err = NormalizeCompression(in.Compression); err != nil {
		return Dataset{}, err
	}
	pools, err := s.Pools(ctx)
	if err != nil {
		return Dataset{}, err
	}
	found := false
	for _, p := range pools {
		if p.Name == in.Pool {
			found = true
			break
		}
	}
	if !found {
		return Dataset{}, fmt.Errorf("%w: pool %q", ErrNotFound, in.Pool)
	}
	in.Name = name
	if err := s.datasetWriter().CreateDataset(ctx, in); err != nil {
		return Dataset{}, err
	}
	return Dataset{Name: full, Type: "filesystem", QuotaBytes: in.QuotaBytes, Compression: in.Compression}, nil
}

// SetDataset applies a quota or compression change.
func (s *Service) SetDataset(ctx context.Context, in DatasetSet) (Dataset, error) {
	name, err := NormalizeDatasetName(in.Dataset)
	if err != nil {
		return Dataset{}, err
	}
	if in.QuotaBytes == nil && in.Compression == nil {
		return Dataset{}, fmt.Errorf("%w: nothing to change", ErrInvalid)
	}
	if in.QuotaBytes != nil {
		if err := checkQuota(*in.QuotaBytes); err != nil {
			return Dataset{}, err
		}
	}
	if in.Compression != nil {
		c, err := NormalizeCompression(*in.Compression)
		if err != nil {
			return Dataset{}, err
		}
		in.Compression = &c
	}
	in.Dataset = name
	if err := s.datasetWriter().SetDataset(ctx, in); err != nil {
		return Dataset{}, err
	}
	ds := Dataset{Name: name}
	if in.QuotaBytes != nil {
		ds.QuotaBytes = *in.QuotaBytes
	}
	if in.Compression != nil {
		ds.Compression = *in.Compression
	}
	return ds, nil
}

// RenameDataset renames a dataset; the typed confirmation must name the current dataset.
func (s *Service) RenameDataset(ctx context.Context, from, to, typed string) error {
	fromN, err := NormalizeDatasetName(from)
	if err != nil {
		return err
	}
	toN, err := NormalizeDatasetName(to)
	if err != nil {
		return err
	}
	if typed != fromN {
		return fmt.Errorf("%w: type the dataset name to confirm", ErrInvalid)
	}
	if fromN == toN {
		return fmt.Errorf("%w: the new name is the current one", ErrInvalid)
	}
	return s.datasetWriter().RenameDataset(ctx, fromN, toN)
}

// DestroyDataset destroys a dataset; `typed` must equal the dataset name and `recursive` must be explicit in the
// request because it takes every child dataset and snapshot with it.
func (s *Service) DestroyDataset(ctx context.Context, name, typed string, recursive bool) error {
	n, err := NormalizeDatasetName(name)
	if err != nil {
		return err
	}
	if typed != n {
		return fmt.Errorf("%w: type the dataset name to confirm", ErrInvalid)
	}
	return s.datasetWriter().DestroyDataset(ctx, n, recursive)
}

// Snapshots lists the snapshots of one dataset, newest first.
func (s *Service) Snapshots(ctx context.Context, dataset string) ([]Snapshot, error) {
	name, err := NormalizeDatasetName(dataset)
	if err != nil {
		return nil, err
	}
	r, ok := s.B.(SnapshotReader)
	if !ok {
		return []Snapshot{}, nil
	}
	snaps, err := r.Snapshots(ctx, name)
	if err != nil {
		return nil, err
	}
	if len(snaps) > MaxSnapshotsPerDataset {
		snaps = snaps[:MaxSnapshotsPerDataset]
	}
	return snaps, nil
}

// CreateSnapshot takes a snapshot. An empty name is generated as `manual-<UTC timestamp>`.
func (s *Service) CreateSnapshot(ctx context.Context, dataset, short string, now time.Time) (Snapshot, error) {
	name, err := NormalizeDatasetName(dataset)
	if err != nil {
		return Snapshot{}, err
	}
	if strings.TrimSpace(short) == "" {
		short = "manual-" + now.UTC().Format("20060102T150405")
	}
	if short, err = NormalizeSnapshotName(short); err != nil {
		return Snapshot{}, err
	}
	if err := s.datasetWriter().CreateSnapshot(ctx, name, short); err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Name: name + "@" + short, Dataset: name, Short: short, Creation: now.Unix()}, nil
}

// DestroySnapshot destroys one snapshot after a typed confirmation.
func (s *Service) DestroySnapshot(ctx context.Context, dataset, short, typed string) error {
	name, err := NormalizeDatasetName(dataset)
	if err != nil {
		return err
	}
	short, err = NormalizeSnapshotName(short)
	if err != nil {
		return err
	}
	if typed != name+"@"+short {
		return fmt.Errorf("%w: type dataset@snapshot to confirm", ErrInvalid)
	}
	return s.datasetWriter().DestroySnapshot(ctx, name, short)
}

// RollbackSnapshot rolls a dataset back to a snapshot. The typed confirmation names the snapshot; zfs refuses the
// rollback while a newer snapshot exists, which is why the helper does not pass `-r` (that would destroy them).
func (s *Service) RollbackSnapshot(ctx context.Context, dataset, short, typed string) error {
	name, err := NormalizeDatasetName(dataset)
	if err != nil {
		return err
	}
	short, err = NormalizeSnapshotName(short)
	if err != nil {
		return err
	}
	if typed != name+"@"+short {
		return fmt.Errorf("%w: type dataset@snapshot to confirm", ErrInvalid)
	}
	return s.datasetWriter().RollbackSnapshot(ctx, name, short)
}

func (s *Service) datasetWriter() DatasetWriter {
	if s.Writes != nil {
		if w, ok := s.Writes.(DatasetWriter); ok {
			return w
		}
	}
	if b, ok := s.B.(DatasetBackend); ok {
		return b
	}
	return unsupportedWriter{}
}

type unsupportedWriter struct{}

func (unsupportedWriter) CreateDataset(context.Context, DatasetCreate) error {
	return fmt.Errorf("%w: dataset writes need the privileged helper", ErrNotSupported)
}
func (unsupportedWriter) SetDataset(context.Context, DatasetSet) error {
	return fmt.Errorf("%w: dataset writes need the privileged helper", ErrNotSupported)
}
func (unsupportedWriter) RenameDataset(context.Context, string, string) error {
	return fmt.Errorf("%w: dataset writes need the privileged helper", ErrNotSupported)
}
func (unsupportedWriter) DestroyDataset(context.Context, string, bool) error {
	return fmt.Errorf("%w: dataset writes need the privileged helper", ErrNotSupported)
}
func (unsupportedWriter) CreateSnapshot(context.Context, string, string) error {
	return fmt.Errorf("%w: snapshot writes need the privileged helper", ErrNotSupported)
}
func (unsupportedWriter) DestroySnapshot(context.Context, string, string) error {
	return fmt.Errorf("%w: snapshot writes need the privileged helper", ErrNotSupported)
}
func (unsupportedWriter) RollbackSnapshot(context.Context, string, string) error {
	return fmt.Errorf("%w: snapshot writes need the privileged helper", ErrNotSupported)
}

// PrivilegedDatasets is the yubeos-priv client for storage.dataset.* and storage.snapshot.*.
type PrivilegedDatasets struct{ Caller priv.Caller }

func (p *PrivilegedDatasets) call(ctx context.Context, method string, params map[string]any) error {
	if p == nil || p.Caller == nil {
		return fmt.Errorf("%w: no privileged helper configured", ErrNotSupported)
	}
	return p.Caller.Call(ctx, method, priv.Meta{}, params, nil)
}

func (p *PrivilegedDatasets) CreateDataset(ctx context.Context, in DatasetCreate) error {
	return p.call(ctx, "storage.dataset.create", map[string]any{"pool": in.Pool, "name": in.Name,
		"quotaBytes": in.QuotaBytes, "compression": in.Compression})
}

func (p *PrivilegedDatasets) SetDataset(ctx context.Context, in DatasetSet) error {
	params := map[string]any{"dataset": in.Dataset}
	if in.QuotaBytes != nil {
		params["quotaBytes"] = *in.QuotaBytes
	}
	if in.Compression != nil {
		params["compression"] = *in.Compression
	}
	return p.call(ctx, "storage.dataset.set", params)
}

func (p *PrivilegedDatasets) RenameDataset(ctx context.Context, from, to string) error {
	return p.call(ctx, "storage.dataset.rename", map[string]any{"from": from, "to": to})
}

func (p *PrivilegedDatasets) DestroyDataset(ctx context.Context, name string, recursive bool) error {
	return p.call(ctx, "storage.dataset.destroy", map[string]any{"dataset": name, "recursive": recursive})
}

func (p *PrivilegedDatasets) CreateSnapshot(ctx context.Context, dataset, short string) error {
	return p.call(ctx, "storage.snapshot.create", map[string]any{"dataset": dataset, "snapshot": short})
}

func (p *PrivilegedDatasets) DestroySnapshot(ctx context.Context, dataset, short string) error {
	return p.call(ctx, "storage.snapshot.destroy", map[string]any{"dataset": dataset, "snapshot": short})
}

func (p *PrivilegedDatasets) RollbackSnapshot(ctx context.Context, dataset, short string) error {
	return p.call(ctx, "storage.snapshot.rollback", map[string]any{"dataset": dataset, "snapshot": short})
}

// ErrNoDatasetWriter tells the API that this build cannot write datasets (no helper, no mock).
var ErrNoDatasetWriter = errors.New("storage: dataset writes are not available")
