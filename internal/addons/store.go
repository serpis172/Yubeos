package addons

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/serpis172/Yubeos/internal/priv"
)

// The embedded store is generated from the CasaOS AppStore repository (all of its applications) by
// scripts/casaos-store, and converted at start-up into Yubeos packages. Regenerate it with:
//
//	go run ./scripts/casaos-store -zip CasaOS-AppStore-main.zip -out internal/addons/store/casaos.json
//
//go:embed store/casaos.json
var builtinStoreJSON []byte

// Store is the browseable app store: CasaOS-format applications that Yubeos can install as add-ons.
type Store struct {
	mu     sync.Mutex
	base   string
	apps   []StoreApp
	errs   []StoreError
	loaded bool
}

// Load parses the embedded store and prepares it for the package directory base. base is where add-on packages
// (and therefore their rewritten /DATA paths) live; it only affects the generated manifests.
func (s *Store) Load(base string) ([]StoreApp, []StoreError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded && s.base == base {
		return s.apps, s.errs
	}
	apps, err := ParseCasaStore(builtinStoreJSON, "casaos")
	if err != nil {
		s.apps, s.errs, s.loaded, s.base = nil, []StoreError{{ID: "store", Reason: err.Error()}}, true, base
		return s.apps, s.errs
	}
	s.apps, s.errs = Prepare(apps, base)
	s.loaded, s.base = true, base
	return s.apps, s.errs
}

// Get returns one prepared store app.
func (s *Store) Get(base, id string) (StoreApp, bool) {
	apps, _ := s.Load(base)
	for _, a := range apps {
		if a.ID == id {
			return a, true
		}
	}
	return StoreApp{}, false
}

// StoreJSON is the embedded document (tests and the generator use it).
func StoreJSON() []byte { return builtinStoreJSON }

// InstallStore installs one app from the store: the CasaOS compose file is converted into a Yubeos package
// (paths under /DATA move inside the add-on directory, the permissions it asks for are declared) and then
// installed exactly like a catalogue add-on.
func (m *Manager) InstallStore(ctx context.Context, app StoreApp, values map[string]string, acceptRisky bool) (Manifest, error) {
	manifest, err := app.Manifest(m.Dir)
	if err != nil {
		return Manifest{}, err
	}
	compose, err := app.ComposeFor(m.Dir)
	if err != nil {
		return Manifest{}, err
	}
	if m.Demo {
		compose = []byte("services:\n  " + app.ID + ":\n    image: example/" + app.ID + ":latest\n")
	}
	return m.installPackage(ctx, manifest, compose, values, acceptRisky)
}

// LogSource reads the container log of an installed add-on.
type LogSource interface {
	Logs(ctx context.Context, id string, lines int) ([]string, error)
}

// ErrNotFound says there is no add-on package for that id on the host, as opposed to an existing add-on whose
// log cannot be read (helper down, Docker error). Callers map it to 404 and everything else to a failure upstream,
// so the two cases never depend on the wording of an error message.
var ErrNotFound = errors.New("addons: no such add-on")

// PrivLogs reads logs through the privileged helper's read-only compose.logs method.
type PrivLogs struct{ Caller priv.Caller }

func (p PrivLogs) Logs(ctx context.Context, id string, lines int) ([]string, error) {
	var out struct {
		Lines []string `json:"lines"`
	}
	if err := p.Caller.Call(ctx, "compose.logs", priv.Meta{}, map[string]any{"id": id, "lines": lines}, &out); err != nil {
		var pe *priv.Error
		if errors.As(err, &pe) && pe.Code == priv.CodeNotFound { // the helper resolved the id and found no package
			return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return nil, err
	}
	return out.Lines, nil
}

// DemoLogs returns a fixed log so the UI can be built without Docker.
type DemoLogs struct{}

func (DemoLogs) Logs(_ context.Context, id string, lines int) ([]string, error) {
	out := []string{
		"yubeos: " + id + " demo container",
		"2026-12-08T10:00:00Z starting",
		"2026-12-08T10:00:01Z ready, listening",
	}
	if lines > 0 && lines < len(out) {
		out = out[len(out)-lines:]
	}
	return out, nil
}

// NormalizeLogs trims blank trailing lines and bounds the amount of text handed to the browser.
func NormalizeLogs(in []string, max int) []string {
	out := make([]string, 0, len(in))
	for _, l := range in {
		out = append(out, strings.TrimRight(l, "\r"))
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if max > 0 && len(out) > max {
		out = out[len(out)-max:]
	}
	return out
}

// MarshalStore writes a CasaOS-format document (used by the importer and by tests).
func MarshalStore(apps []StoreApp) ([]byte, error) {
	return json.MarshalIndent(CasaStore{Apps: apps}, "", " ")
}
