package shares

import (
	"context"
	"errors"
)

// Service is the API-facing layer over the store and the applier.
type Service struct {
	Store   Store
	Applier Applier
	// Roots are the file roots a share path must live under (docs/modules/storage.md §5).
	Roots []string
	// Accounts holds the SMB passwords; nil when the deployment cannot manage them.
	Accounts Accounts
}

// ErrNoAccounts means SMB passwords cannot be managed here.
var ErrNoAccounts = errors.New("shares: SMB accounts are not available")

// SetSMBPassword gives a system user the password Samba will check for them.
func (s *Service) SetSMBPassword(ctx context.Context, user, password string) error {
	if s.Accounts == nil {
		return ErrNoAccounts
	}
	if err := ValidatePassword(password); err != nil {
		return err
	}
	return s.Accounts.SetPassword(ctx, user, password)
}

// HasSMBPassword reports whether the user already has an SMB password.
func (s *Service) HasSMBPassword(ctx context.Context, user string) (bool, error) {
	if s.Accounts == nil {
		return false, ErrNoAccounts
	}
	return s.Accounts.HasPassword(ctx, user)
}

// normalize gives the list fields their JSON array shape (never null), so API clients can iterate them blindly.
func normalize(s Share) Share {
	s.ValidUsers = orEmpty(s.ValidUsers)
	s.ValidGroups = orEmpty(s.ValidGroups)
	s.HostsAllow = orEmpty(s.HostsAllow)
	return s
}

// List returns the stored shares.
func (s *Service) List(ctx context.Context) ([]Share, error) {
	if s.Store == nil {
		return []Share{}, nil
	}
	list, err := s.Store.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i] = normalize(list[i])
	}
	return list, nil
}

// Save validates and stores a share. An empty ID creates a new one.
func (s *Service) Save(ctx context.Context, in Share) (Share, error) {
	in = normalize(in)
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
