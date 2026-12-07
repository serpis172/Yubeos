package storage

import (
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
