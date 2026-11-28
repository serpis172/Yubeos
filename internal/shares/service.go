package shares

import (
	"context"
)

// Service is the API-facing layer over the store and the applier.
type Service struct {
	Store   Store
	Applier Applier
	// Roots are the file roots a share path must live under (docs/modules/storage.md §5).
	Roots []string
}

// List returns the stored shares.
func (s *Service) List(ctx context.Context) ([]Share, error) {
	if s.Store == nil {
		return []Share{}, nil
	}
	return s.Store.List(ctx)
}

// Save validates and stores a share. An empty ID creates a new one.
func (s *Service) Save(ctx context.Context, in Share) (Share, error) {
	if err := Validate(&in, s.Roots); err != nil {
		return Share{}, err
	}
	if s.Store == nil {
		return Share{}, ErrInvalid
	}
	return s.Store.Put(ctx, in)
}

// Delete removes a share.
func (s *Service) Delete(ctx context.Context, id string) error {
	if s.Store == nil {
		return ErrNotFound
	}
	return s.Store.Delete(ctx, id)
}

// Status reports drift for both protocols.
func (s *Service) Status(ctx context.Context) []DriftState {
	list, err := s.List(ctx)
	if err != nil {
		return []DriftState{}
	}
	return Status(ctx, s.Applier, list)
}

// Apply renders and installs both configurations.
func (s *Service) Apply(ctx context.Context) error {
	list, err := s.List(ctx)
	if err != nil {
		return err
	}
	return ApplyAll(ctx, s.Applier, list)
}

// SeedDemo adds one share when the demo store is empty.
func (s *Service) SeedDemo(ctx context.Context) {
	if list, err := s.List(ctx); err == nil && len(list) == 0 && len(s.Roots) > 0 {
		sh := Share{Name: "media", Protocol: "smb", Path: s.Roots[0], Comment: "Demo share", ReadOnly: true,
			Browseable: true, RecycleBin: true, Enabled: true}
		if err := Validate(&sh, s.Roots); err == nil {
			_, _ = s.Store.Put(ctx, sh)
		}
	}
}
