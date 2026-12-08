package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Service is the API-facing layer: it merges the backend inventory with the stored metadata and owns the
// plan → confirm → execute flow.
type Service struct {
	B     Backend
	Meta  MetaStore
	Plans *Plans
	// Writes is the privileged executor for the mutating pool commands. When nil (demo, tests) the backend runs
	// them itself; the packaged daemon sets it because it cannot open /dev/zfs. It may also implement DatasetWriter.
	Writes PoolWriter
	// Policies stores the automatic snapshot retention (nil: no policies configured).
	Policies PolicyStore
}

// Capabilities reports what the backend supports.
func (s *Service) Capabilities(ctx context.Context) Capabilities {
	if s.B == nil {
		return Capabilities{Provider: "plain", Reason: "no storage backend configured"}
	}
	return s.B.Capabilities(ctx)
}

// Disks returns the inventory with aliases, user tags and derived system tags.
func (s *Service) Disks(ctx context.Context) ([]Disk, error) {
	if s.B == nil {
		return []Disk{}, nil
	}
	disks, err := s.B.Disks(ctx)
	if err != nil {
		return nil, err
	}
	meta := map[string]Meta{}
	if s.Meta != nil {
		if meta, err = s.Meta.All(ctx); err != nil {
			return nil, err
		}
	}
	for i := range disks {
		d := &disks[i]
		if m, ok := meta[d.ID]; ok {
			d.Alias = m.Alias
			d.Tags = append([]string{}, m.Tags...)
		} else if d.Tags == nil {
			d.Tags = []string{}
		}
		d.Tags = mergeTags(d.Tags, systemTags(d))
	}
	return disks, nil
}

// systemTags are derived and cannot be removed (docs/modules/storage.md §2).
func systemTags(d *Disk) []string {
	var out []string
	if d.Boot {
		out = append(out, "MAIN OS")
	}
	if d.Pool != "" {
		out = append(out, "POOL:"+d.Pool)
	}
	if d.SMARTPassed != nil && !*d.SMARTPassed {
		out = append(out, "FAILED")
	}
	if d.Pool == "" && len(d.Mountpoints) == 0 && !hasTag(d.Tags, "UNUSED") {
		out = append(out, "UNUSED")
	}
	return out
}

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if strings.EqualFold(t, want) {
			return true
		}
	}
	return false
}

func mergeTags(user, derived []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, t := range append(append([]string{}, user...), derived...) {
		k := strings.ToLower(t)
		if t == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	sortStrings(out)
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && strings.ToLower(s[j]) < strings.ToLower(s[j-1]); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// SetMeta stores an alias and tags for a disk (admin only in the API layer).
func (s *Service) SetMeta(ctx context.Context, diskID string, m Meta) (Meta, error) {
	if s.Meta == nil {
		return Meta{}, errors.New("storage: metadata store not configured")
	}
	disks, err := s.B.Disks(ctx)
	if err != nil {
		return Meta{}, err
	}
	found := false
	for _, d := range disks {
		if d.ID == diskID {
			found = true
			break
		}
	}
	if !found {
		return Meta{}, ErrNotFound
	}
	m.Alias = strings.TrimSpace(m.Alias)
	if utf8.RuneCountInString(m.Alias) > 40 {
		return Meta{}, fmt.Errorf("%w: alias must be at most 40 characters", ErrInvalid)
	}
	if len(m.Tags) > 12 {
		return Meta{}, fmt.Errorf("%w: at most 12 tags", ErrInvalid)
	}
	clean := make([]string, 0, len(m.Tags))
	for _, t := range m.Tags {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if utf8.RuneCountInString(t) > 24 || strings.IndexFunc(t, unicode.IsControl) >= 0 {
			return Meta{}, fmt.Errorf("%w: invalid tag %q", ErrInvalid, t)
		}
		clean = append(clean, t)
	}
	m.Tags = clean
	return s.Meta.Put(ctx, diskID, m)
}

// Pools lists pools.
func (s *Service) Pools(ctx context.Context) ([]Pool, error) {
	if s.B == nil {
		return []Pool{}, nil
	}
	return s.B.Pools(ctx)
}

// Datasets lists the datasets of a pool.
func (s *Service) Datasets(ctx context.Context, pool string) ([]Dataset, error) {
	if s.B == nil {
		return []Dataset{}, nil
	}
	return s.B.Datasets(ctx, pool)
}

// PlanPool validates and plans a pool creation, returning the plan the UI must confirm.
func (s *Service) PlanPool(ctx context.Context, spec PoolSpec) (Plan, error) {
	if s.B == nil {
		return Plan{}, ErrNotSupported
	}
	plan, err := s.B.Plan(ctx, spec)
	if err != nil {
		return Plan{}, err
	}
	if s.Plans == nil {
		s.Plans = NewPlans()
	}
	return s.Plans.Put(plan), nil
}

// CreatePool executes a plan after the operator typed the pool name. The inventory must be unchanged since the
// plan was made (docs/modules/storage.md §6.2).
func (s *Service) CreatePool(ctx context.Context, planID, typedName string) (Plan, error) {
	if s.B == nil || s.Plans == nil {
		return Plan{}, ErrNotSupported
	}
	disks, err := s.B.Disks(ctx)
	if err != nil {
		return Plan{}, err
	}
	plan, err := s.Plans.Get(planID, InventoryHash(disks))
	if err != nil {
		return Plan{}, err
	}
	if typedName == "" || typedName != plan.PoolName {
		return Plan{}, fmt.Errorf("%w: type the pool name to confirm", ErrInvalid)
	}
	if s.Writes != nil {
		err = s.Writes.Create(ctx, plan)
	} else {
		err = s.B.Create(ctx, plan)
	}
	if err != nil {
		return Plan{}, err
	}
	s.Plans.Delete(plan.ID)
	return plan, nil
}

// Scrub starts or stops a scrub.
func (s *Service) Scrub(ctx context.Context, pool, op string) error {
	if s.B == nil {
		return ErrNotSupported
	}
	if s.Writes != nil {
		return s.Writes.Scrub(ctx, pool, op)
	}
	return s.B.Scrub(ctx, pool, op)
}

// DestroyPool destroys a pool; the caller must supply its exact name and have passed a step-up check.
func (s *Service) DestroyPool(ctx context.Context, pool, typedName string) error {
	if s.B == nil {
		return ErrNotSupported
	}
	if typedName != pool {
		return fmt.Errorf("%w: type the pool name to confirm", ErrInvalid)
	}
	if s.Writes != nil {
		return s.Writes.Destroy(ctx, pool)
	}
	return s.B.Destroy(ctx, pool)
}

// ExportPool unmounts a pool and removes it from the host. The caller must type the pool name and have passed a
// step-up check; nothing is deleted, the data stays on the disks for a later `zpool import`.
func (s *Service) ExportPool(ctx context.Context, pool, typedName string) error {
	if s.B == nil {
		return ErrNotSupported
	}
	if typedName != pool {
		return fmt.Errorf("%w: type the pool name to confirm", ErrInvalid)
	}
	if s.Writes != nil {
		return s.Writes.Export(ctx, pool)
	}
	return s.B.Export(ctx, pool)
}
