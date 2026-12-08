// Package storage implements the Disk Manager backend (docs/modules/storage.md, Phase 5): disk inventory, ZFS pools
// and datasets, and the plan → approve → execute path for destructive operations. Command execution is behind a
// Runner so the logic is testable without ZFS.
package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Errors returned to the API layer.
var (
	ErrNotSupported = errors.New("storage: operation not supported by this backend")
	ErrInvalid      = errors.New("storage: invalid request")
	ErrPlanInvalid  = errors.New("storage: plan unknown or expired")
	ErrNotFound     = errors.New("storage: not found")
	ErrUnsafeDisk   = errors.New("storage: disk is not safe to use")
)

// Disk is one block device.
type Disk struct {
	ID           string   `json:"id"` // stable identity: /dev/disk/by-id entry when available
	Device       string   `json:"device"`
	Model        string   `json:"model,omitempty"`
	Serial       string   `json:"serial,omitempty"`
	Transport    string   `json:"transport,omitempty"` // SATA | SAS | NVMe | USB | virtio | unknown
	Type         string   `json:"type"`                // HDD | SSD | NVMe
	SizeBytes    int64    `json:"sizeBytes"`
	Rotational   bool     `json:"rotational"`
	Removable    bool     `json:"removable"`
	Partitions   int      `json:"partitions"`
	Mountpoints  []string `json:"mountpoints,omitempty"`
	Pool         string   `json:"pool,omitempty"`
	Boot         bool     `json:"boot"`
	Alias        string   `json:"alias,omitempty"`
	Tags         []string `json:"tags"`
	SMARTPassed  *bool    `json:"smartPassed,omitempty"`
	TemperatureC *int     `json:"temperatureC,omitempty"`
	PowerOnHours *int     `json:"powerOnHours,omitempty"`
}

// VDev is one node of a pool's topology tree.
type VDev struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Read     int64  `json:"read"`
	Write    int64  `json:"write"`
	Cksum    int64  `json:"cksum"`
	Children []VDev `json:"children,omitempty"`
}

// Pool is a ZFS pool.
type Pool struct {
	Name             string `json:"name"`
	SizeBytes        int64  `json:"sizeBytes"`
	AllocatedBytes   int64  `json:"allocatedBytes"`
	FreeBytes        int64  `json:"freeBytes"`
	Health           string `json:"health"`
	CapacityPct      int    `json:"capacityPct"`
	FragmentationPct int    `json:"fragmentationPct"`
	Scan             string `json:"scan,omitempty"`
	Errors           string `json:"errors,omitempty"`
	VDevs            []VDev `json:"vdevs,omitempty"`
}

// Dataset is a ZFS filesystem or volume.
type Dataset struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // filesystem | volume
	UsedBytes   int64  `json:"usedBytes"`
	AvailBytes  int64  `json:"availBytes"`
	ReferBytes  int64  `json:"referBytes"`
	QuotaBytes  int64  `json:"quotaBytes"` // 0 = none
	Mountpoint  string `json:"mountpoint,omitempty"`
	Compression string `json:"compression,omitempty"`
}

// Capabilities describes what the backend can do.
type Capabilities struct {
	Provider   string `json:"provider"` // zfs | plain | mock
	ZFSVersion string `json:"zfsVersion,omitempty"`
	CanWrite   bool   `json:"canWrite"`
	Reason     string `json:"reason,omitempty"`
}

// Meta is the user-managed part of a disk (stored in SQLite, never on the device).
type Meta struct {
	Alias string   `json:"alias,omitempty"`
	Tags  []string `json:"tags"`
}

// MetaStore persists disk aliases and tags.
type MetaStore interface {
	All(ctx context.Context) (map[string]Meta, error)
	Put(ctx context.Context, diskID string, m Meta) (Meta, error)
}

// Backend is implemented by ZFS, the plain-volume backend and the deterministic mock.
type Backend interface {
	Capabilities(ctx context.Context) Capabilities
	Disks(ctx context.Context) ([]Disk, error)
	Pools(ctx context.Context) ([]Pool, error)
	Datasets(ctx context.Context, pool string) ([]Dataset, error)
	Plan(ctx context.Context, spec PoolSpec) (Plan, error)
	Create(ctx context.Context, plan Plan) error
	Scrub(ctx context.Context, pool, op string) error
	Destroy(ctx context.Context, pool string) error
	Export(ctx context.Context, pool string) error
}

// PoolSpec is the request to create a pool.
type PoolSpec struct {
	Name        string   `json:"name"`
	Layout      string   `json:"layout"` // stripe | mirror | raidz1 | raidz2 | raidz3
	Disks       []string `json:"disks"`  // disk IDs
	Ashift      int      `json:"ashift"`
	Compression string   `json:"compression"`
	Atime       *bool    `json:"atime"`
}

// Plan is the result of a dry run; the client must send ID back to execute (docs/modules/storage.md §6).
type Plan struct {
	ID        string    `json:"id"`
	PoolName  string    `json:"poolName"`
	Command   []string  `json:"command"`
	Topology  string    `json:"topology"`
	Warnings  []string  `json:"warnings"`
	CreatedAt time.Time `json:"createdAt"`
	// inventory hash: the plan is only valid while the disks have not changed.
	Hash string `json:"-"`
	// Spec is the validated intent the plan was built from. It stays server-side so the privileged helper can
	// rebuild the command instead of trusting an argv that crossed the API.
	Spec *PoolSpec `json:"-"`
}

// Plans keeps short-lived dry-run plans (5 minutes, bound to the inventory hash).
type Plans struct {
	mu   sync.Mutex
	byID map[string]Plan
	Now  func() time.Time
}

// NewPlans returns an empty plan registry.
func NewPlans() *Plans { return &Plans{byID: map[string]Plan{}, Now: time.Now} }

func (p *Plans) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Put stores a plan under a fresh random ID. The ID used to be derived from the command and the inventory hash, which
// made two identical plans share one ID: the second silently replaced the first, and a planId a client had already
// shown to the operator could point at a different (later) plan.
func (p *Plans) Put(plan Plan) Plan {
	plan.CreatedAt = p.now()
	plan.ID = newPlanID(plan.CreatedAt)
	p.mu.Lock()
	p.byID[plan.ID] = plan
	for id, old := range p.byID { // opportunistic expiry
		if plan.CreatedAt.Sub(old.CreatedAt) > 5*time.Minute {
			delete(p.byID, id)
		}
	}
	p.mu.Unlock()
	return plan
}

// newPlanID returns a random 64-bit id in hex, falling back to the creation time if the system RNG is unavailable.
func newPlanID(created time.Time) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(created.UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// Get returns the plan with id when it is still valid for inventoryHash, WITHOUT consuming it: a failed confirmation
// must not force the operator to plan again.
func (p *Plans) Get(id, inventoryHash string) (Plan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	plan, ok := p.byID[id]
	if !ok || p.now().Sub(plan.CreatedAt) > 5*time.Minute || plan.Hash != inventoryHash {
		delete(p.byID, id)
		return Plan{}, ErrPlanInvalid
	}
	return plan, nil
}

// Delete forgets a plan once it has been executed.
func (p *Plans) Delete(id string) {
	p.mu.Lock()
	delete(p.byID, id)
	p.mu.Unlock()
}

// InventoryHash is a stable fingerprint of the current disk inventory.
func InventoryHash(disks []Disk) string {
	var b strings.Builder
	for _, d := range disks {
		b.WriteString(d.ID)
		b.WriteByte('|')
		fmt.Fprintf(&b, "%d|%t|%s\n", d.SizeBytes, d.Boot, d.Pool)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

var poolNameRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.:-]{0,63}$`)

var reservedPools = map[string]bool{"mirror": true, "raidz": true, "raidz1": true, "raidz2": true, "raidz3": true,
	"spare": true, "log": true, "cache": true, "special": true, "dedup": true, "pool": true}

// ValidatePoolSpec checks a creation request against the inventory.
func ValidatePoolSpec(spec PoolSpec, disks []Disk) (PoolSpec, error) {
	if !poolNameRE.MatchString(spec.Name) || reservedPools[strings.ToLower(spec.Name)] {
		return spec, fmt.Errorf("%w: invalid or reserved pool name", ErrInvalid)
	}
	spec.Layout = strings.ToLower(strings.TrimSpace(spec.Layout))
	switch spec.Layout {
	case "stripe", "mirror", "raidz1", "raidz2", "raidz3":
	default:
		return spec, fmt.Errorf("%w: layout must be stripe|mirror|raidz1|raidz2|raidz3", ErrInvalid)
	}
	min := map[string]int{"stripe": 1, "mirror": 2, "raidz1": 3, "raidz2": 4, "raidz3": 5}[spec.Layout]
	if len(spec.Disks) < min {
		return spec, fmt.Errorf("%w: %s needs at least %d disks", ErrInvalid, spec.Layout, min)
	}
	if spec.Ashift == 0 {
		spec.Ashift = 12
	}
	if spec.Ashift < 9 || spec.Ashift > 16 {
		return spec, fmt.Errorf("%w: ashift must be 9..16", ErrInvalid)
	}
	if spec.Compression == "" {
		spec.Compression = "lz4"
	}
	switch spec.Compression {
	case "lz4", "zstd", "gzip", "off":
	default:
		return spec, fmt.Errorf("%w: compression must be lz4|zstd|gzip|off", ErrInvalid)
	}
	byID := map[string]Disk{}
	for _, d := range disks {
		byID[d.ID] = d
	}
	seen := map[string]bool{}
	for _, id := range spec.Disks {
		d, ok := byID[id]
		if !ok {
			return spec, fmt.Errorf("%w: unknown disk %q", ErrInvalid, id)
		}
		if seen[id] {
			return spec, fmt.Errorf("%w: disk %q selected twice", ErrInvalid, id)
		}
		seen[id] = true
		if d.Boot || d.Pool != "" || len(d.Mountpoints) > 0 || d.Removable {
			return spec, fmt.Errorf("%w: %s is in use (boot, mounted, pool member or removable)", ErrUnsafeDisk, id)
		}
	}
	return spec, nil
}

// BuildPlan turns a validated spec into the zpool command and warnings.
func BuildPlan(spec PoolSpec, disks []Disk, inventoryHash string) Plan {
	args := []string{"create", "-f", "-o", fmt.Sprintf("ashift=%d", spec.Ashift), "-O", "compression=" + spec.Compression}
	if spec.Atime != nil && !*spec.Atime {
		args = append(args, "-O", "atime=off")
	}
	args = append(args, spec.Name)
	switch spec.Layout {
	case "stripe":
		args = append(args, spec.Disks...)
	case "mirror":
		args = append(args, "mirror")
		args = append(args, spec.Disks...)
	default: // raidz1/2/3 have the same syntax
		args = append(args, spec.Layout)
		args = append(args, spec.Disks...)
	}
	warnings := []string{}
	if spec.Layout == "stripe" {
		warnings = append(warnings, "A stripe has no redundancy: the failure of any disk destroys the pool.")
	}
	if spec.Layout == "raidz1" {
		for _, id := range spec.Disks {
			if d := findDisk(disks, id); d != nil && d.SizeBytes >= 8<<40 {
				warnings = append(warnings, fmt.Sprintf("%s is %s: RAID-Z1 with disks of 8 TB or more has a long resilver window; RAID-Z2 is the recommended default.", id, HumanBytes(d.SizeBytes)))
			}
		}
	}
	command := append([]string{"zpool"}, args...)
	intent := spec
	return Plan{PoolName: spec.Name, Command: command, Topology: fmt.Sprintf("%s × %d", spec.Layout, len(spec.Disks)), Warnings: warnings, Hash: inventoryHash, Spec: &intent}
}

func findDisk(disks []Disk, id string) *Disk {
	for i := range disks {
		if disks[i].ID == id {
			return &disks[i]
		}
	}
	return nil
}

// HumanBytes formats a byte count for warnings and UI text.
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 5; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
