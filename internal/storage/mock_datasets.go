package storage

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// The mock keeps datasets and snapshots in memory so --demo and the handler tests exercise the whole flow (create,
// quota, snapshot, rollback, prune) without ZFS. The seeded pools are copied on the first mutation.

func (m *Mock) ensureDatasets(pool string) {
	if m.datasets == nil {
		m.datasets = map[string][]Dataset{}
	}
	if _, ok := m.datasets[pool]; ok {
		return
	}
	rows, err := seedDatasets(pool)
	if err != nil {
		return
	}
	m.datasets[pool] = rows
}

func (m *Mock) CreateDataset(_ context.Context, in DatasetCreate) error {
	full := in.Pool + "/" + in.Name
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureDatasets(in.Pool)
	for _, d := range m.datasets[in.Pool] {
		if d.Name == full {
			return fmt.Errorf("%w: dataset %q already exists", ErrInvalid, full)
		}
	}
	m.datasets[in.Pool] = append(m.datasets[in.Pool], Dataset{Name: full, Type: "filesystem",
		QuotaBytes: in.QuotaBytes, Compression: in.Compression, Mountpoint: "/mnt/" + full})
	return nil
}

func (m *Mock) SetDataset(_ context.Context, in DatasetSet) error {
	pool, _, _ := strings.Cut(in.Dataset, "/")
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureDatasets(pool)
	for i := range m.datasets[pool] {
		d := &m.datasets[pool][i]
		if d.Name != in.Dataset {
			continue
		}
		if in.QuotaBytes != nil {
			d.QuotaBytes = *in.QuotaBytes
		}
		if in.Compression != nil {
			d.Compression = *in.Compression
		}
		return nil
	}
	return fmt.Errorf("%w: dataset %q", ErrNotFound, in.Dataset)
}

func (m *Mock) RenameDataset(_ context.Context, from, to string) error {
	pool, _, _ := strings.Cut(from, "/")
	newPool, _, _ := strings.Cut(to, "/")
	if pool != newPool {
		return fmt.Errorf("%w: a rename cannot change the pool", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureDatasets(pool)
	found := false
	for i := range m.datasets[pool] {
		if m.datasets[pool][i].Name == from {
			found = true
		}
		if m.datasets[pool][i].Name == from || strings.HasPrefix(m.datasets[pool][i].Name, from+"/") {
			m.datasets[pool][i].Name = to + strings.TrimPrefix(m.datasets[pool][i].Name, from)
		}
	}
	if !found {
		return fmt.Errorf("%w: dataset %q", ErrNotFound, from)
	}
	if m.snaps == nil {
		m.snaps = map[string][]Snapshot{}
	}
	for i := range m.snaps[from] {
		m.snaps[from][i].Dataset = to
		m.snaps[from][i].Name = to + "@" + m.snaps[from][i].Short
	}
	m.snaps[to] = append(m.snaps[to], m.snaps[from]...)
	delete(m.snaps, from)
	if files, ok := m.files[from]; ok {
		m.files[to] = files
		delete(m.files, from)
	}
	if versions, ok := m.snapFiles[from]; ok {
		m.snapFiles[to] = versions
		delete(m.snapFiles, from)
	}
	return nil
}

func (m *Mock) DestroyDataset(_ context.Context, name string, recursive bool) error {
	pool, _, _ := strings.Cut(name, "/")
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureDatasets(pool)
	kept := make([]Dataset, 0, len(m.datasets[pool]))
	found := false
	for _, d := range m.datasets[pool] {
		if d.Name == name {
			found = true
			continue
		}
		if strings.HasPrefix(d.Name, name+"/") {
			if !recursive {
				return fmt.Errorf("%w: %q has child datasets; recursive is required", ErrInvalid, name)
			}
			continue
		}
		kept = append(kept, d)
	}
	if !found {
		return fmt.Errorf("%w: dataset %q", ErrNotFound, name)
	}
	m.datasets[pool] = kept
	for ds := range m.snaps {
		if ds == name || strings.HasPrefix(ds, name+"/") {
			delete(m.snaps, ds)
			delete(m.files, ds)
			delete(m.snapFiles, ds)
		}
	}
	return nil
}

func (m *Mock) CreateSnapshot(_ context.Context, dataset, short string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snaps == nil {
		m.snaps = map[string][]Snapshot{}
	}
	for _, s := range m.snaps[dataset] {
		if s.Short == short {
			return fmt.Errorf("%w: snapshot %q already exists", ErrInvalid, dataset+"@"+short)
		}
	}
	// One second per creation, even when the demo takes several in the same second: the mock's ordering, pruning and
	// rollback guard depend on `creation` being strictly increasing, exactly as ZFS's does.
	m.snapClock++
	if now := time.Now().Unix(); m.snapClock < now {
		m.snapClock = now
	}
	m.snaps[dataset] = append(m.snaps[dataset], Snapshot{Name: dataset + "@" + short, Dataset: dataset,
		Short: short, Creation: m.snapClock})
	if m.snapFiles == nil {
		m.snapFiles = map[string]map[string]map[string][]byte{}
	}
	if m.snapFiles[dataset] == nil {
		m.snapFiles[dataset] = map[string]map[string][]byte{}
	}
	m.snapFiles[dataset][short] = copyMockFiles(m.files[dataset])
	return nil
}

func (m *Mock) DestroySnapshot(_ context.Context, dataset, short string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snaps == nil {
		return fmt.Errorf("%w: snapshot %q", ErrNotFound, dataset+"@"+short)
	}
	kept := make([]Snapshot, 0, len(m.snaps[dataset]))
	found := false
	for _, s := range m.snaps[dataset] {
		if s.Short == short {
			found = true
			continue
		}
		kept = append(kept, s)
	}
	if !found {
		return fmt.Errorf("%w: snapshot %q", ErrNotFound, dataset+"@"+short)
	}
	m.snaps[dataset] = kept
	delete(m.snapFiles[dataset], short)
	return nil
}

func (m *Mock) RollbackSnapshot(_ context.Context, dataset, short string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.snaps[dataset] {
		if s.Short == short {
			// The real `zfs rollback` refuses while a newer snapshot exists; the mock says so too, so the page has to
			// handle the same answer it gets on hardware.
			for _, other := range m.snaps[dataset] {
				if other.Creation > s.Creation {
					return fmt.Errorf("%w: newer snapshots exist; destroy them before rolling back", ErrInvalid)
				}
			}
			return nil
		}
	}
	return fmt.Errorf("%w: snapshot %q", ErrNotFound, dataset+"@"+short)
}

func (m *Mock) Snapshots(_ context.Context, dataset string) ([]Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]Snapshot(nil), m.snaps[dataset]...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Creation > out[j].Creation })
	return out, nil
}

// WriteFile puts a file in the demo dataset (tests and --demo). It is not an API: the mock has no live file tree of its
// own, so a test that wants to prove a restore happened writes the file, snapshots it and edits it again.
func (m *Mock) WriteFile(dataset, path string, content []byte) error {
	p, err := NormalizeSnapshotPath(path)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files == nil {
		m.files = map[string]map[string][]byte{}
	}
	if m.files[dataset] == nil {
		m.files[dataset] = map[string][]byte{}
	}
	m.files[dataset][p] = append([]byte(nil), content...)
	return nil
}

// FileContent reads a file from the demo dataset (tests).
func (m *Mock) FileContent(dataset, path string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	content, ok := m.files[dataset][path]
	return append([]byte(nil), content...), ok
}

// DiffSnapshot compares the demo file tree with the copy taken by CreateSnapshot. The mock cannot see renames, so a
// renamed file shows up as one removed and one added path, which is still a correct restore offer.
func (m *Mock) DiffSnapshot(_ context.Context, dataset, short string) ([]SnapshotChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.snapFiles[dataset][short]
	if !ok {
		return nil, fmt.Errorf("%w: snapshot %q", ErrNotFound, dataset+"@"+short)
	}
	live := m.files[dataset]
	out := []SnapshotChange{}
	for p, content := range live {
		before, had := old[p]
		switch {
		case !had:
			out = append(out, SnapshotChange{Kind: SnapshotAdded, Path: p})
		case !bytes.Equal(before, content):
			out = append(out, SnapshotChange{Kind: SnapshotModified, Path: p})
		}
	}
	for p := range old {
		if _, exists := live[p]; !exists {
			out = append(out, SnapshotChange{Kind: SnapshotRemoved, Path: p})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// RestoreSnapshotFile copies one file from the demo snapshot copy over the live one.
func (m *Mock) RestoreSnapshotFile(_ context.Context, dataset, short, path string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	content, ok := m.snapFiles[dataset][short][path]
	if !ok {
		return 0, fmt.Errorf("%w: %q is not in %s@%s", ErrNotFound, path, dataset, short)
	}
	if m.files == nil {
		m.files = map[string]map[string][]byte{}
	}
	if m.files[dataset] == nil {
		m.files[dataset] = map[string][]byte{}
	}
	m.files[dataset][path] = append([]byte(nil), content...)
	return int64(len(content)), nil
}

func copyMockFiles(files map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for p, content := range files {
		out[p] = append([]byte(nil), content...)
	}
	return out
}
