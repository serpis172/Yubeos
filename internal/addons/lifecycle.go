package addons

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Lifecycle actions, all executed as jobs by the root helper (docs/modules/addons.md §3).
const (
	ActionInstall  = "install"
	ActionStart    = "start"
	ActionStop     = "stop"
	ActionRestart  = "restart"
	ActionUpdate   = "update"
	ActionRollback = "rollback"
	ActionRemove   = "remove"
)

// Manager installs and controls add-ons. Package files live under Dir (owned by yubeosd); Docker runs through the
// privileged helper, which never accepts an arbitrary command.
type Manager struct {
	Caller  priv.Caller
	Catalog *CatalogClient
	Dir     string
	// Demo skips downloads and Docker, recording actions instead of running them.
	Demo bool

	actions []string

	// restarts is an in-memory ring of restart timestamps per add-on id.
	restarts  map[string][]time.Time
	restartMu sync.Mutex
}

// RestartCount is one add-on's restart count inside a window.
type RestartCount struct {
	ID    string
	Count int
}

// restartWindow is how much restart history the ring keeps. The add-on health rule looks at one hour, and a longer
// ring costs nothing, so a caller may ask for a wider window without finding the history already discarded.
const restartWindow = 24 * time.Hour

// Install fetches, validates, writes and starts an add-on.
func (m *Manager) Install(ctx context.Context, entry CatalogEntry, values map[string]string, acceptRisky bool) (Manifest, error) {
	var (
		manifest Manifest
		compose  []byte
		err      error
	)
	if m.Demo {
		manifest = DemoManifest(entry.ID)
		compose = []byte("services:\n  " + entry.ID + ":\n    image: example/" + entry.ID + ":latest\n")
	} else {
		if m.Catalog == nil {
			return Manifest{}, errors.New("addons: no catalogue client")
		}
		if manifest, err = m.Catalog.FetchManifest(ctx, entry.Manifest); err != nil {
			return Manifest{}, err
		}
		if manifest.Metadata.ID != entry.ID {
			return Manifest{}, bad("manifest id %q does not match catalogue entry %q", manifest.Metadata.ID, entry.ID)
		}
		if compose, err = m.Catalog.FetchFile(ctx, entry.Compose); err != nil {
			return Manifest{}, err
		}
	}
	return m.installPackage(ctx, manifest, compose, values, acceptRisky)
}

// installPackage is the shared second half of an install (catalogue add-on or store app): validate the values,
// apply the permission review, write the package files and ask the helper to start it.
func (m *Manager) installPackage(ctx context.Context, manifest Manifest, compose []byte, values map[string]string, acceptRisky bool) (Manifest, error) {
	validated, err := manifest.Values(values)
	if err != nil {
		return Manifest{}, err
	}
	if manifest.NeedsApproval(acceptRisky) {
		return Manifest{}, bad("this add-on requests privileged, docker.socket, host network or device access: confirm the permissions explicitly")
	}
	if err := CheckCompose(manifest, compose); err != nil {
		return Manifest{}, err
	}
	override, err := RenderOverride(manifest, compose)
	if err != nil {
		return Manifest{}, err
	}
	dir := filepath.Join(m.Dir, manifest.Metadata.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Manifest{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), compose, 0o644); err != nil {
		return Manifest{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yubeos.yaml"), []byte(override), 0o644); err != nil {
		return Manifest{}, err
	}
	manifestYAML, _ := yaml.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, "addon.yaml"), manifestYAML, 0o644); err != nil {
		return Manifest{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(renderEnv(validated)), 0o600); err != nil {
		return Manifest{}, err
	}
	if err := m.call(ctx, ActionInstall, manifest.Metadata.ID, false); err != nil {
		return Manifest{}, &StartError{ID: manifest.Metadata.ID, Err: err}
	}
	return manifest, nil
}

// StartError says the package was written but the helper could not start it. The files stay on disk, so the add-on
// is listed as failed and can be started, inspected or removed instead of vanishing with the error message.
type StartError struct {
	ID  string
	Err error
}

func (e *StartError) Error() string {
	return "add-on " + e.ID + " was installed but did not start (it is listed as failed): " + e.Err.Error()
}

func (e *StartError) Unwrap() error { return e.Err }

// Action runs start/stop/restart/update/rollback for an installed add-on.
func (m *Manager) Action(ctx context.Context, id, action string) error {
	if !addonID.MatchString(id) {
		return bad("invalid add-on id")
	}
	if action != ActionStart && action != ActionStop && action != ActionRestart && action != ActionUpdate && action != ActionRollback {
		return bad("unknown action %q", action)
	}
	if _, err := os.Stat(filepath.Join(m.Dir, id, "compose.yaml")); err != nil && !m.Demo {
		return fmt.Errorf("addons: %s is not installed", id)
	}
	err := m.call(ctx, action, id, false)
	if err == nil && action == ActionRestart {
		m.recordRestart(id)
	}
	return err
}

// Remove stops an add-on. Package files are removed; volumes and bind mounts are kept unless deleteData is set, and
// even then only volumes declared by the add-on are dropped.
func (m *Manager) Remove(ctx context.Context, id string, deleteData bool) error {
	if !addonID.MatchString(id) {
		return bad("invalid add-on id")
	}
	if err := m.call(ctx, ActionRemove, id, deleteData); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(m.Dir, id)); err != nil {
		return err
	}
	return nil
}

func (m *Manager) call(ctx context.Context, action, id string, deleteVolumes bool) error {
	m.actions = append(m.actions, action+" "+id)
	if m.Demo {
		return nil
	}
	if m.Caller == nil {
		return errors.New("addons: privileged helper not configured")
	}
	return m.Caller.Call(ctx, "compose.lifecycle", priv.Meta{}, map[string]any{
		"action": action, "id": id, "project": "yubeos-" + id, "dir": filepath.Join(m.Dir, id), "deleteVolumes": deleteVolumes,
	}, nil)
}

// Actions lists what the manager was asked to do (tests and demo).
func (m *Manager) Actions() []string { return append([]string(nil), m.actions...) }

func (m *Manager) recordRestart(id string) {
	m.restartMu.Lock()
	defer m.restartMu.Unlock()
	if m.restarts == nil {
		m.restarts = map[string][]time.Time{}
	}
	// Keep one window of history: older timestamps can never raise an alert and the ring must not grow forever.
	cutoff := time.Now().Add(-restartWindow)
	kept := m.restarts[id][:0]
	for _, t := range m.restarts[id] {
		if !t.Before(cutoff) {
			kept = append(kept, t)
		}
	}
	m.restarts[id] = append(kept, time.Now())
}

// RecentRestarts returns per-add-on restart counts inside the window.
func (m *Manager) RecentRestarts(ctx context.Context, window time.Duration) []RestartCount {
	if window <= 0 {
		window = time.Hour
	}
	cutoff := time.Now().Add(-window)
	m.restartMu.Lock()
	defer m.restartMu.Unlock()
	var out []RestartCount
	for id, ts := range m.restarts {
		n := 0
		for _, t := range ts {
			if !t.Before(cutoff) {
				n++
			}
		}
		if n > 0 {
			out = append(out, RestartCount{ID: id, Count: n})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// RenderOverride builds compose.yubeos.yaml: the labels Yubeos discovers containers by, plus the hardening options
// that do not change the application's behaviour.
func RenderOverride(m Manifest, compose []byte) (string, error) {
	var doc struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(compose, &doc); err != nil {
		return "", bad("compose file is not valid YAML: %v", err)
	}
	if len(doc.Services) == 0 {
		return "", bad("compose file declares no services")
	}
	names := make([]string, 0, len(doc.Services))
	for name := range doc.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("# Generated by Yubeos — do not edit.\nservices:\n")
	for _, name := range names {
		fmt.Fprintf(&b, "  %s:\n    labels:\n", name)
		fmt.Fprintf(&b, "      dev.yubeos.managed: \"true\"\n      dev.yubeos.addon: %q\n", m.Metadata.ID)
		fmt.Fprintf(&b, "      dev.yubeos.name: %q\n      dev.yubeos.version: %q\n", m.Metadata.Name, m.Metadata.Version)
		fmt.Fprintf(&b, "      dev.yubeos.ui.embed: %q\n      dev.yubeos.ui.path: %q\n      dev.yubeos.ui.port: %q\n",
			orEmbed(m.Spec.UI.Embed), orPath(m.Spec.UI.Path), fmt.Sprint(m.Spec.UI.Port))
		fmt.Fprintf(&b, "      dev.yubeos.ui.sidebar: %q\n", fmt.Sprint(m.Spec.UI.Sidebar))
		if m.Metadata.Icon != "" {
			fmt.Fprintf(&b, "      dev.yubeos.icon: %q\n", m.Metadata.Icon)
		}
		if m.Metadata.Description != "" {
			fmt.Fprintf(&b, "      dev.yubeos.description: %q\n", m.Metadata.Description)
		}
		if len(m.Metadata.Categories) > 0 {
			fmt.Fprintf(&b, "      dev.yubeos.categories: %q\n", strings.Join(m.Metadata.Categories, ","))
		}
		b.WriteString("    security_opt:\n      - no-new-privileges:true\n")
		if m.Spec.Permissions.HostNetwork {
			b.WriteString("    # host network requested and approved by the admin\n")
		}
	}
	return b.String(), nil
}

func orEmbed(v string) string {
	if v == "" {
		return "link"
	}
	return v
}

func orPath(v string) string {
	if v == "" {
		return "/"
	}
	return v
}

// renderEnv writes KEY=value lines for the compose project. Values are single-line (validation rejects NULs); quotes
// and backslashes are escaped so .env parsing cannot break out.
func renderEnv(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		v := strings.ReplaceAll(values[k], "\\", "\\\\")
		v = strings.ReplaceAll(v, "\"", "\\\"")
		v = strings.ReplaceAll(v, "\n", " ")
		fmt.Fprintf(&b, "%s=\"%s\"\n", k, v)
	}
	return b.String()
}
