package addons

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// StateFailed is the state of a package that exists on disk but has no container. An install writes the package
// and only then asks the helper to start it, so this is what a start that failed looks like afterwards; it is also
// what a package whose container was removed by hand looks like. Either way the admin needs to see the add-on:
// hiding it (the container list knows nothing about it) is what made a failed import disappear.
const StateFailed = "failed"

// Installed reads the packages written under dir (an addon.yaml in each add-on directory). It returns the add-ons
// with no container so a failed start can still be listed, started, read and removed. Anything unreadable is
// skipped: this is a listing aid, never a reason to fail the whole panel.
func Installed(dir string) []Addon {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]Addon, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || !addonID.MatchString(e.Name()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name(), "addon.yaml"))
		if err != nil {
			continue
		}
		var m Manifest
		if err := yaml.Unmarshal(raw, &m); err != nil {
			continue
		}
		if m.Metadata.ID != e.Name() { // the directory is what the helper resolves, so it is what we report
			continue
		}
		name := strings.TrimSpace(m.Metadata.Name)
		if name == "" {
			name = m.Metadata.ID
		}
		out = append(out, Addon{
			ID: m.Metadata.ID, Name: name, Version: m.Metadata.Version, Description: m.Metadata.Description,
			Icon: m.Metadata.Icon, Categories: m.Metadata.Categories, State: StateFailed,
			// Nothing is listening yet: a link would point at a port no container publishes.
			Embed: "none", Path: "/", Sidebar: m.Spec.UI.Sidebar, ContainerPort: m.Spec.UI.Port,
		})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}
