package storage

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Mock is the deterministic backend used by --demo and tests (docs/modules/storage.md §4): one healthy mirror,
// one degraded pool, a spare disk and a failing disk.
type Mock struct {
	mu        sync.Mutex
	pools     []Pool
	created   []string
	scrubs    []string
	datasets  map[string][]Dataset // written lazily on the first mutation (mock_datasets.go)
	snaps     map[string][]Snapshot
	snapClock int64
	// files and snapFiles hold the demo file tree per dataset and the copy taken with each snapshot, so the diff and
	// single-file restore can be exercised without ZFS (snapshot_files.go).
	files     map[string]map[string][]byte
	snapFiles map[string]map[string]map[string][]byte
}

// NewMock returns the demo backend.
func NewMock() *Mock {
	return &Mock{pools: []Pool{
		{Name: "tank", SizeBytes: 2_000_000_000_000, AllocatedBytes: 600_000_000_000, FreeBytes: 1_400_000_000_000,
			Health: "ONLINE", CapacityPct: 30, FragmentationPct: 4, Scan: "scrub repaired 0B in 00:11:20 with 0 errors",
			Errors: "No known data errors", VDevs: []VDev{
				{Name: "tank", State: "ONLINE", Children: []VDev{
					{Name: "mirror-0", State: "ONLINE", Children: []VDev{{Name: "/dev/sda", State: "ONLINE"}, {Name: "/dev/sdb", State: "ONLINE"}}},
				}},
			}},
		{Name: "backup", SizeBytes: 4_000_000_000_000, AllocatedBytes: 3_000_000_000_000, FreeBytes: 1_000_000_000_000,
			Health: "DEGRADED", CapacityPct: 75, FragmentationPct: 31, Scan: "resilver in progress since Sun Nov 23 03:11:02 2026, 41.2% done",
			Errors: "No known data errors", VDevs: []VDev{
				{Name: "backup", State: "DEGRADED", Children: []VDev{
					{Name: "raidz2-0", State: "DEGRADED", Children: []VDev{
						{Name: "/dev/sdc", State: "ONLINE"}, {Name: "/dev/sdd", State: "FAULTED"},
						{Name: "/dev/sde", State: "ONLINE"}, {Name: "/dev/sdf", State: "ONLINE"},
					}},
				}},
			}},
	}}
}

var mockDisks = []Disk{
	{ID: "ata-DEMO-OS-1", Device: "/dev/sda", Model: "DEMO SSD 500GB", Serial: "OS0001", Type: "SSD", Transport: "SATA",
		SizeBytes: 500_000_000_000, Partitions: 3, Mountpoints: []string{"/", "/boot/efi"}, Boot: true, Pool: "tank",
		Tags: []string{"MAIN OS", "POOL:tank"}, SMARTPassed: boolPtr(true), TemperatureC: intPtr(38), PowerOnHours: intPtr(12_000)},
	{ID: "ata-DEMO-DATA-2", Device: "/dev/sdb", Model: "DEMO HDD 2TB", Serial: "DT0002", Type: "HDD", Transport: "SATA",
		SizeBytes: 2_000_000_000_000, Rotational: true, Pool: "tank", Tags: []string{"POOL:tank"},
		SMARTPassed: boolPtr(true), TemperatureC: intPtr(34), PowerOnHours: intPtr(21_000)},
	{ID: "ata-DEMO-DATA-3", Device: "/dev/sdc", Model: "DEMO HDD 4TB", Serial: "DT0003", Type: "HDD", Transport: "SATA",
		SizeBytes: 4_000_000_000_000, Rotational: true, Pool: "backup", Tags: []string{"POOL:backup"},
		SMARTPassed: boolPtr(true), TemperatureC: intPtr(36), PowerOnHours: intPtr(31_000)},
	{ID: "ata-DEMO-FAIL-4", Device: "/dev/sdd", Model: "DEMO HDD 4TB", Serial: "DT0004", Type: "HDD", Transport: "SATA",
		SizeBytes: 4_000_000_000_000, Rotational: true, Pool: "backup", Tags: []string{"POOL:backup", "FAILED"},
		SMARTPassed: boolPtr(false), TemperatureC: intPtr(49), PowerOnHours: intPtr(52_000)},
	{ID: "ata-DEMO-SPARE-5", Device: "/dev/sde", Model: "DEMO HDD 4TB", Serial: "DT0005", Type: "HDD", Transport: "SATA",
		SizeBytes: 4_000_000_000_000, Rotational: true, Tags: []string{"UNUSED"}, SMARTPassed: boolPtr(true), TemperatureC: intPtr(30)},
	{ID: "ata-DEMO-SPARE-6", Device: "/dev/sdf", Model: "DEMO HDD 4TB", Serial: "DT0006", Type: "HDD", Transport: "SATA",
		SizeBytes: 4_000_000_000_000, Rotational: true, Tags: []string{"UNUSED"}, SMARTPassed: boolPtr(true), TemperatureC: intPtr(30)},
	{ID: "ata-DEMO-SPARE-7", Device: "/dev/sdg", Model: "DEMO HDD 4TB", Serial: "DT0007", Type: "HDD", Transport: "SATA",
		SizeBytes: 4_000_000_000_000, Rotational: true, Tags: []string{"UNUSED"}, SMARTPassed: boolPtr(true), TemperatureC: intPtr(31)},
	{ID: "ata-DEMO-SPARE-8", Device: "/dev/sdh", Model: "DEMO HDD 4TB", Serial: "DT0008", Type: "HDD", Transport: "SATA",
		SizeBytes: 4_000_000_000_000, Rotational: true, Tags: []string{"UNUSED"}, SMARTPassed: boolPtr(true), TemperatureC: intPtr(31)},
}

func boolPtr(b bool) *bool { return &b }
func intPtr(n int) *int    { return &n }

func (m *Mock) Capabilities(context.Context) Capabilities {
	return Capabilities{Provider: "mock", ZFSVersion: "zfs-2.3.0 (mock)", CanWrite: true}
}

func (m *Mock) Disks(context.Context) ([]Disk, error) {
	out := make([]Disk, len(mockDisks))
	copy(out, mockDisks)
	return out, nil
}

func (m *Mock) Pools(context.Context) ([]Pool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Pool(nil), m.pools...), nil
}

func (m *Mock) Datasets(_ context.Context, pool string) ([]Dataset, error) {
	m.mu.Lock()
	rows, ok := m.datasets[pool]
	m.mu.Unlock()
	if ok {
		return append([]Dataset(nil), rows...), nil
	}
	return seedDatasets(pool)
}

func seedDatasets(pool string) ([]Dataset, error) {
	switch pool {
	case "tank":
		return []Dataset{
			{Name: "tank", Type: "filesystem", UsedBytes: 120 << 30, AvailBytes: 1_400 << 30, ReferBytes: 96 << 20, Mountpoint: "/mnt/tank", Compression: "lz4"},
			{Name: "tank/media", Type: "filesystem", UsedBytes: 480 << 30, AvailBytes: 1_400 << 30, ReferBytes: 480 << 30, Mountpoint: "/mnt/tank/media", Compression: "lz4"},
			{Name: "tank/backups", Type: "filesystem", UsedBytes: 90 << 30, AvailBytes: 1_400 << 30, ReferBytes: 90 << 30, QuotaBytes: 200 << 30, Mountpoint: "/mnt/tank/backups", Compression: "zstd"},
		}, nil
	case "backup":
		return []Dataset{
			{Name: "backup", Type: "filesystem", UsedBytes: 3_000 << 30, AvailBytes: 1_000 << 30, ReferBytes: 1 << 20, Mountpoint: "/mnt/backup", Compression: "lz4"},
		}, nil
	}
	return nil, ErrNotFound
}

func (m *Mock) Plan(_ context.Context, spec PoolSpec) (Plan, error) {
	disks, _ := m.Disks(context.Background())
	spec, err := ValidatePoolSpec(spec, disks)
	if err != nil {
		return Plan{}, err
	}
	return BuildPlan(spec, disks, InventoryHash(disks)), nil
}

func (m *Mock) Create(_ context.Context, plan Plan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.created = append(m.created, strings.Join(plan.Command, " "))
	return nil
}

func (m *Mock) Scrub(_ context.Context, pool, op string) error {
	if !poolNameRE.MatchString(pool) {
		return fmt.Errorf("%w: invalid pool name", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scrubs = append(m.scrubs, pool+":"+op)
	return nil
}

// Export removes the pool from the host without touching its data: the demo backend forgets it, which is what an
// exported pool looks like to `zpool list`.
func (m *Mock) Export(_ context.Context, pool string) error {
	if !poolNameRE.MatchString(pool) {
		return fmt.Errorf("%w: invalid pool name", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.pools {
		if m.pools[i].Name == pool {
			m.pools = append(m.pools[:i], m.pools[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("%w: pool %q does not exist", ErrInvalid, pool)
}

func (m *Mock) Destroy(_ context.Context, pool string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.pools {
		if m.pools[i].Name == pool {
			m.pools = append(m.pools[:i], m.pools[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

// Actions lists what Create/Scrub were asked to do (tests).
func (m *Mock) Actions() (created, scrubs []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.created...), append([]string(nil), m.scrubs...)
}
