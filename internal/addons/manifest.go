package addons

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Manifest is an add-on package description (docs/modules/addons.md §2, schemas/addon.schema.json).
type Manifest struct {
	APIVersion string   `yaml:"apiVersion" json:"apiVersion"`
	Kind       string   `yaml:"kind" json:"kind"`
	Metadata   Metadata `yaml:"metadata" json:"metadata"`
	Spec       Spec     `yaml:"spec" json:"spec"`
}

type Metadata struct {
	ID          string   `yaml:"id" json:"id"`
	Name        string   `yaml:"name" json:"name"`
	Version     string   `yaml:"version" json:"version"`
	Description string   `yaml:"description" json:"description"`
	Icon        string   `yaml:"icon" json:"icon,omitempty"`
	Categories  []string `yaml:"categories" json:"categories,omitempty"`
	Author      string   `yaml:"author" json:"author,omitempty"`
	License     string   `yaml:"license" json:"license,omitempty"`
	Homepage    string   `yaml:"homepage" json:"homepage,omitempty"`
}

type Spec struct {
	Runtime     string        `yaml:"runtime" json:"runtime"`
	Compose     string        `yaml:"compose" json:"compose"`
	UI          UI            `yaml:"ui" json:"ui"`
	Storage     []Storage     `yaml:"storage" json:"storage,omitempty"`
	Network     Network       `yaml:"network" json:"network"`
	Resources   Resources     `yaml:"resources" json:"resources,omitempty"`
	Permissions Permissions   `yaml:"permissions" json:"permissions"`
	Config      []ConfigField `yaml:"config" json:"config,omitempty"`
	Healthcheck Healthcheck   `yaml:"healthcheck" json:"healthcheck,omitempty"`
}

type UI struct {
	Service string `yaml:"service" json:"service,omitempty"`
	Port    int    `yaml:"port" json:"port,omitempty"`
	Path    string `yaml:"path" json:"path,omitempty"`
	Embed   string `yaml:"embed" json:"embed"` // iframe | link | none
	Sidebar bool   `yaml:"sidebar" json:"sidebar"`
}

type Storage struct {
	Name     string `yaml:"name" json:"name"`
	Mount    string `yaml:"mount" json:"mount"`
	Kind     string `yaml:"kind" json:"kind"`               // appdata | dataset
	Access   string `yaml:"access" json:"access,omitempty"` // rw | ro
	Required bool   `yaml:"required" json:"required"`
}

type Network struct {
	Expose string `yaml:"expose" json:"expose"` // lan | local | none
	Ports  []Port `yaml:"ports" json:"ports,omitempty"`
}

type Port struct {
	Container int    `yaml:"container" json:"container"`
	Host      string `yaml:"host" json:"host,omitempty"` // auto | number
	Proto     string `yaml:"proto" json:"proto,omitempty"`
}

type Resources struct {
	GPU         string `yaml:"gpu" json:"gpu,omitempty"`
	MemoryLimit string `yaml:"memoryLimit" json:"memoryLimit,omitempty"`
}

type Permissions struct {
	Privileged   bool     `yaml:"privileged" json:"privileged"`
	DockerSocket bool     `yaml:"dockerSocket" json:"dockerSocket"`
	HostNetwork  bool     `yaml:"hostNetwork" json:"hostNetwork"`
	Devices      []string `yaml:"devices" json:"devices,omitempty"`
}

// Risky reports whether the manifest needs an explicit admin approval dialog.
func (p Permissions) Risky() bool {
	return p.Privileged || p.DockerSocket || p.HostNetwork || len(p.Devices) > 0
}

type ConfigField struct {
	Key      string `yaml:"key" json:"key"`
	Type     string `yaml:"type" json:"type"` // string | url | int | bool | password
	Default  string `yaml:"default" json:"default,omitempty"`
	Label    string `yaml:"label" json:"label,omitempty"`
	Required bool   `yaml:"required" json:"required"`
}

type Healthcheck struct {
	Service         string `yaml:"service" json:"service,omitempty"`
	Path            string `yaml:"path" json:"path,omitempty"`
	IntervalSeconds int    `yaml:"intervalSeconds" json:"intervalSeconds,omitempty"`
}

// ErrInvalidManifest wraps every validation failure; the API maps it to 422 with the message.
var ErrInvalidManifest = errors.New("addons: invalid manifest")

var (
	addonID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	pkgVer  = regexp.MustCompile(`^[0-9][0-9A-Za-z.+~-]{0,31}$`)
	confKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	mountRE = regexp.MustCompile(`^/[A-Za-z0-9._/-]{0,200}$`)
	fullURL = regexp.MustCompile(`^https?://[^\s]+$`)
)

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidManifest}, a...)...)
}

// ParseManifest strictly decodes and validates addon.yaml.
func ParseManifest(data []byte) (Manifest, error) {
	if len(data) > 256<<10 {
		return Manifest{}, bad("manifest is larger than 256 KiB")
	}
	var m Manifest
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, bad("%v", err)
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Validate checks the manifest rules from docs/modules/addons.md §2/§6.
func (m Manifest) Validate() error {
	if m.APIVersion != "yubeos.dev/v1" || m.Kind != "Addon" {
		return bad("apiVersion must be yubeos.dev/v1 and kind Addon")
	}
	if !addonID.MatchString(m.Metadata.ID) {
		return bad("metadata.id must match %s", addonID)
	}
	if strings.TrimSpace(m.Metadata.Name) == "" || len(m.Metadata.Name) > 80 {
		return bad("metadata.name is required (max 80 characters)")
	}
	if !pkgVer.MatchString(m.Metadata.Version) {
		return bad("metadata.version must look like 1.2.3-4")
	}
	if len(m.Metadata.Categories) > 8 {
		return bad("at most 8 categories")
	}
	if m.Spec.Runtime != "compose" {
		return bad("spec.runtime must be compose (native is reserved)")
	}
	c := strings.TrimSpace(m.Spec.Compose)
	if c == "" || path.IsAbs(c) || strings.Contains(c, "..") || strings.ContainsAny(c, "\\\x00") {
		return bad("spec.compose must be a relative path inside the add-on")
	}
	if m.Spec.UI.Embed == "" {
		return bad("spec.ui.embed is required (iframe|link|none)")
	}
	switch m.Spec.UI.Embed {
	case "iframe", "link", "none":
	default:
		return bad("spec.ui.embed must be iframe, link or none")
	}
	if m.Spec.UI.Port < 0 || m.Spec.UI.Port > 65535 {
		return bad("spec.ui.port must be 0..65535")
	}
	if m.Spec.UI.Path != "" && (!strings.HasPrefix(m.Spec.UI.Path, "/") || strings.HasPrefix(m.Spec.UI.Path, "//")) {
		return bad("spec.ui.path must start with a single /")
	}
	for i, s := range m.Spec.Storage {
		if !addonID.MatchString(s.Name) || !mountRE.MatchString(s.Mount) {
			return bad("spec.storage[%d]: invalid name or mount", i)
		}
		if s.Kind != "appdata" && s.Kind != "dataset" {
			return bad("spec.storage[%d].kind must be appdata or dataset", i)
		}
		if s.Access != "" && s.Access != "rw" && s.Access != "ro" {
			return bad("spec.storage[%d].access must be rw or ro", i)
		}
	}
	for i, p := range m.Spec.Network.Ports {
		if p.Container < 1 || p.Container > 65535 {
			return bad("spec.network.ports[%d].container must be 1..65535", i)
		}
		if p.Host != "" && p.Host != "auto" {
			if n, err := parsePort(p.Host); err != nil || n < 1024 || n > 65535 {
				return bad("spec.network.ports[%d].host must be auto or 1024..65535", i)
			}
		}
		if p.Proto != "" && p.Proto != "tcp" && p.Proto != "udp" {
			return bad("spec.network.ports[%d].proto must be tcp or udp", i)
		}
	}
	if m.Spec.Network.Expose != "" && m.Spec.Network.Expose != "lan" && m.Spec.Network.Expose != "local" && m.Spec.Network.Expose != "none" {
		return bad("spec.network.expose must be lan, local or none")
	}
	if m.Spec.Resources.GPU != "" && m.Spec.Resources.GPU != "optional" && m.Spec.Resources.GPU != "required" {
		return bad("spec.resources.gpu must be optional, required or empty")
	}
	seen := map[string]bool{}
	for i, f := range m.Spec.Config {
		if !confKey.MatchString(f.Key) {
			return bad("spec.config[%d].key must be UPPER_SNAKE_CASE", i)
		}
		if seen[f.Key] {
			return bad("spec.config[%d].key is duplicated", i)
		}
		seen[f.Key] = true
		switch f.Type {
		case "string", "url", "int", "bool", "password":
		default:
			return bad("spec.config[%d].type must be string|url|int|bool|password", i)
		}
		if f.Type == "url" && f.Default != "" && !fullURL.MatchString(f.Default) {
			return bad("spec.config[%d].default is not a URL", i)
		}
	}
	for i, d := range m.Spec.Permissions.Devices {
		if !strings.HasPrefix(d, "/dev/") || strings.Contains(d, "..") {
			return bad("spec.permissions.devices[%d] must be a /dev path", i)
		}
	}
	if m.Spec.Healthcheck.IntervalSeconds < 0 || m.Spec.Healthcheck.IntervalSeconds > 3600 {
		return bad("spec.healthcheck.intervalSeconds must be 0..3600")
	}
	return nil
}

// Values validates admin-supplied configuration values against the manifest's fields.
func (m Manifest) Values(in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	known := map[string]bool{}
	for _, f := range m.Spec.Config {
		known[f.Key] = true
		v, ok := in[f.Key]
		if !ok || v == "" {
			v = f.Default
		}
		if v == "" {
			if f.Required {
				return nil, bad("configuration value %s is required", f.Key)
			}
			continue
		}
		if len(v) > 1024 || strings.ContainsRune(v, 0) {
			return nil, bad("configuration value %s is too long or invalid", f.Key)
		}
		if f.Type == "url" && !fullURL.MatchString(v) {
			return nil, bad("%s must be an http(s) URL", f.Key)
		}
		out[f.Key] = v
	}
	for k := range in {
		if !known[k] {
			return nil, bad("unknown configuration key %s", k)
		}
	}
	return out, nil
}

func parsePort(s string) (int, error) {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return 0, err
	}
	return n, nil
}

// NeedsApproval reports whether accepting this manifest grants permissions an admin must see explicitly.
func (m Manifest) NeedsApproval(accepted bool) bool {
	return m.Spec.Permissions.Risky() && !accepted
}
