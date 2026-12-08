package addons

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// CasaOS app-store support (docs/modules/addons.md §8). CasaOS publishes each application as a compose file
// carrying an `x-casaos` block with the store metadata (icon, category, tagline, description, port map, index).
// Yubeos reads that same shape so a CasaOS store can be browsed and installed without rewriting every app, and
// converts each compose file into a Yubeos package: host paths under /DATA are moved inside the add-on directory,
// and the permissions the compose file actually asks for are declared so the admin approval dialog is honest.

// Loc is one translatable store string. Yubeos keeps the two languages the UI speaks (en/it); CasaOS ships
// fifteen, and the importer normalises the en_*/it_* variants into these two fields.
type Loc struct {
	EN string `json:"en,omitempty"`
	IT string `json:"it,omitempty"`
}

func (l Loc) pick(italian bool) string {
	if italian && strings.TrimSpace(l.IT) != "" {
		return l.IT
	}
	return l.EN
}

// StorePort is one port a store app publishes.
type StorePort struct {
	Container   int    `json:"container"`
	Host        int    `json:"host,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Description string `json:"description,omitempty"`
}

// StoreApp is one application in a CasaOS-format store, as Yubeos sees it.
type StoreApp struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Title         Loc         `json:"title"`
	Tagline       Loc         `json:"tagline"`
	Description   Loc         `json:"description"`
	Icon          string      `json:"icon,omitempty"`
	Thumbnail     string      `json:"thumbnail,omitempty"`
	Screenshots   []string    `json:"screenshots,omitempty"`
	Category      string      `json:"category,omitempty"`
	Main          string      `json:"main,omitempty"`
	Version       string      `json:"version,omitempty"`
	Author        string      `json:"author,omitempty"`
	Developer     string      `json:"developer,omitempty"`
	Website       string      `json:"website,omitempty"`
	Repo          string      `json:"repo,omitempty"`
	PortMap       string      `json:"portMap,omitempty"`
	Scheme        string      `json:"scheme,omitempty"`
	Index         string      `json:"index,omitempty"`
	StoreAppID    string      `json:"storeAppId,omitempty"`
	Tips          Loc         `json:"tips,omitempty"`
	Architectures []string    `json:"architectures,omitempty"`
	Ports         []StorePort `json:"ports,omitempty"`
	Volumes       []string    `json:"volumes,omitempty"`
	Permissions   []string    `json:"permissions,omitempty"`
	Compose       string      `json:"compose"`
	Source        string      `json:"source,omitempty"`
}

// CasaStore is a CasaOS-format catalogue document: {"Apps": [ ... ]} (the shape CasaOS builds from its AppStore
// repository). An empty document is valid and simply holds no apps.
type CasaStore struct {
	Apps []StoreApp `json:"Apps"`
}

// ParseCasaStore validates and normalises a CasaOS-format store document.
func ParseCasaStore(data []byte, source string) ([]StoreApp, error) {
	if len(data) > 8<<20 {
		return nil, bad("store is larger than 8 MiB")
	}
	// The document is JSON; decoding it through YAML first keeps the key names (encoding/json alone would be
	// case-insensitive, which is not what CasaOS means) and tolerates a `var AppStore = {...};` wrapper being
	// stripped upstream. Unknown fields are ignored: CasaOS adds metadata over time.
	var generic map[string]any
	if err := yaml.Unmarshal(data, &generic); err != nil {
		return nil, bad("store is not valid JSON/YAML: %v", err)
	}
	body, err := json.Marshal(generic)
	if err != nil {
		return nil, bad("store is not valid JSON/YAML: %v", err)
	}
	var in CasaStore
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, bad("store does not match the CasaOS shape: %v", err)
	}
	seen := map[string]bool{}
	out := make([]StoreApp, 0, len(in.Apps))
	for _, a := range in.Apps {
		if !addonID.MatchString(a.ID) {
			return nil, bad("store contains an invalid id %q", a.ID)
		}
		if seen[a.ID] {
			return nil, bad("store contains a duplicate id %q", a.ID)
		}
		if strings.TrimSpace(a.Compose) == "" {
			return nil, bad("%s: compose is empty", a.ID)
		}
		seen[a.ID] = true
		a.Source = source
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].displayName()) < strings.ToLower(out[j].displayName())
	})
	return out, nil
}

func (a StoreApp) displayName() string {
	if v := strings.TrimSpace(a.Title.EN); v != "" {
		return v
	}
	if v := strings.TrimSpace(a.Name); v != "" {
		return v
	}
	return a.ID
}

// Title returns the app name in the requested language.
func (a StoreApp) DisplayTitle(italian bool) string {
	if v := a.Title.pick(italian); strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return a.displayName()
}

// TaglineText returns the one-line summary in the requested language.
func (a StoreApp) TaglineText(italian bool) string { return strings.TrimSpace(a.Tagline.pick(italian)) }

// DescriptionText returns the long description in the requested language.
func (a StoreApp) DescriptionText(italian bool) string {
	return strings.TrimSpace(a.Description.pick(italian))
}

// AppdataDir is where a store app's /DATA/AppData/$AppID subtree is mounted inside the add-on package directory.
func AppdataDir(base, id string) string { return path.Join(base, id, "appdata") }

// DataDir is where every other /DATA path (media libraries, downloads) is mounted for that add-on.
func DataDir(base, id string) string { return path.Join(base, id, "data") }

var dataPrefix = regexp.MustCompile(`^/DATA(?:/|$)`)

// RewriteDataPaths replaces the CasaOS host paths inside a compose document with paths under the add-on's own
// directory, which is the only tree the privileged helper will run Docker in:
//
//	/DATA/AppData/$AppID/config  ->  <base>/<id>/appdata/config
//	/DATA/Media                  ->  <base>/<id>/data/Media
//
// Paths that do not start with /DATA are left alone.
func RewriteDataPaths(doc map[string]any, base, id string) {
	appdata, data := AppdataDir(base, id), DataDir(base, id)
	services, _ := doc["services"].(map[string]any)
	for _, raw := range services {
		svc, _ := raw.(map[string]any)
		if svc == nil {
			continue
		}
		envValue := func(v string) string {
			if r, changed := mapDataPath(v, appdata, data); changed {
				return r
			}
			return v
		}
		switch env := svc["environment"].(type) {
		case []any:
			for i, e := range env {
				if kv, ok := e.(string); ok {
					if k, v, found := strings.Cut(kv, "="); found && strings.HasPrefix(v, "/DATA") {
						env[i] = k + "=" + envValue(v)
					}
				}
			}
		case map[string]any:
			for k, raw := range env {
				if v, ok := raw.(string); ok && strings.HasPrefix(v, "/DATA") {
					env[k] = envValue(v)
				}
			}
		}
		vols, _ := svc["volumes"].([]any)
		for i, v := range vols {
			switch x := v.(type) {
			case string:
				src, rest, ok := strings.Cut(x, ":")
				if !ok {
					continue
				}
				if r, changed := mapDataPath(src, appdata, data); changed {
					vols[i] = r + ":" + rest
					continue
				}
				vols[i] = forceReadOnly(x)
			case map[string]any:
				if src, _ := x["source"].(string); src != "" {
					if r, changed := mapDataPath(src, appdata, data); changed {
						x["source"] = r
						continue
					}
					if readOnlyHostFile(src) {
						x["read_only"] = true
					}
				}
			}
		}
	}
}

// readOnlyHostFile reports the host files an add-on may mount read-only (the same list composecheck keeps).
func readOnlyHostFile(src string) bool {
	return readOnlyHostFiles[path.Clean(strings.TrimSpace(src))]
}

// forceReadOnly adds the ro flag to a short-form mount of a host file that must never be writable.
func forceReadOnly(mount string) string {
	parts := strings.Split(mount, ":")
	if len(parts) < 2 || !readOnlyHostFile(parts[0]) {
		return mount
	}
	for _, opt := range parts[2:] {
		if strings.EqualFold(strings.TrimSpace(opt), "ro") {
			return mount
		}
	}
	if len(parts) == 2 {
		return mount + ":ro"
	}
	return parts[0] + ":" + parts[1] + ":ro" + strings.Join(parts[2:], ":")
}

func mapDataPath(src, appdata, data string) (string, bool) {
	if !dataPrefix.MatchString(src) {
		return src, false
	}
	src = strings.ReplaceAll(src, "${AppID}", "$AppID")
	rest := strings.TrimPrefix(src, "/DATA")
	appRest := strings.TrimPrefix(rest, "/AppData/$AppID")
	if appRest != rest {
		return appdata + appRest, true
	}
	return data + rest, true
}

// composeView is the part of a compose file the store needs to read: ports, mounts and the permissions that
// decide what the admin is asked to approve.
type composeView struct {
	Name     string                    `yaml:"name"`
	Services map[string]composeService `yaml:"services"`
}

type composeService struct {
	Image        string `yaml:"image"`
	Privileged   any    `yaml:"privileged"`
	NetworkMode  string `yaml:"network_mode"`
	CapAdd       []any  `yaml:"cap_add"`
	Devices      []any  `yaml:"devices"`
	Volumes      []any  `yaml:"volumes"`
	Ports        []any  `yaml:"ports"`
	Sysctls      any    `yaml:"sysctls"`
	GroupAdd     []any  `yaml:"group_add"`
	DeviceCgroup []any  `yaml:"device_cgroup_rules"`
	SecurityOpt  []any  `yaml:"security_opt"`
	Pid          string `yaml:"pid"`
	Ipc          string `yaml:"ipc"`
	UsernsMode   string `yaml:"userns_mode"`
	Uts          string `yaml:"uts"`
	Cgroup       string `yaml:"cgroup"`
}

// Describe fills Ports, Volumes and Permissions from the compose file, so the store card can show what an app
// will do before it is installed.
func (a *StoreApp) Describe() error {
	var doc composeView
	if err := yaml.Unmarshal([]byte(a.Compose), &doc); err != nil {
		return bad("%s: compose is not valid YAML: %v", a.ID, err)
	}
	if len(doc.Services) == 0 {
		return bad("%s: compose declares no services", a.ID)
	}
	names := make([]string, 0, len(doc.Services))
	for n := range doc.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	perm := map[string]bool{}
	var ports []StorePort
	var vols []string
	for _, n := range names {
		svc := doc.Services[n]
		if truthy(svc.Privileged) {
			perm["privileged"] = true
		}
		if strings.EqualFold(svc.NetworkMode, "host") {
			perm["host network"] = true
		}
		for _, key := range []string{svc.Pid, svc.Ipc, svc.UsernsMode, svc.Uts, svc.Cgroup} {
			if strings.EqualFold(strings.TrimSpace(key), "host") {
				perm["host namespaces"] = true
			}
		}
		if hasEntries(svc.Sysctls) || len(svc.GroupAdd) > 0 || len(svc.DeviceCgroup) > 0 {
			perm["privileged"] = true
		}
		for _, c := range svc.CapAdd {
			if !benignCaps[strings.ToUpper(strings.TrimPrefix(strings.ToUpper(str(c)), "CAP_"))] {
				perm["privileged"] = true
			}
		}
		for _, o := range svc.SecurityOpt {
			s := strings.ToLower(str(o))
			if strings.Contains(s, "unconfined") || strings.Contains(s, "label:disable") || strings.Contains(s, "label=disable") {
				perm["privileged"] = true
			}
		}
		for _, d := range svc.Devices {
			host := str(d)
			if m, ok := d.(map[string]any); ok {
				host = str(m["source"])
				if host == "" {
					host = str(m["host"])
				}
			}
			host, _, _ = strings.Cut(host, ":")
			if host != "" {
				vols = append(vols, host+" (device)")
				perm["devices"] = true
			}
		}
		for _, v := range svc.Volumes {
			src, dst := volumeParts(v)
			if strings.Contains(src, "docker.sock") {
				perm["docker socket"] = true
			}
			if strings.HasPrefix(src, "/dev/") {
				perm["devices"] = true
			}
			if dst != "" {
				vols = append(vols, src+" → "+dst)
			}
		}
		for _, p := range svc.Ports {
			if sp, ok := parseStorePort(p); ok {
				ports = append(ports, sp)
			}
		}
	}
	sort.SliceStable(ports, func(i, j int) bool { return ports[i].Container < ports[j].Container })
	a.Ports = ports
	a.Volumes = dedupe(vols)
	a.Permissions = make([]string, 0, len(perm))
	for k := range perm {
		a.Permissions = append(a.Permissions, k)
	}
	sort.Strings(a.Permissions)
	return nil
}

func volumeParts(v any) (src, dst string) {
	switch x := v.(type) {
	case string:
		parts := strings.Split(trimmed(x), ":")
		switch len(parts) {
		case 1:
			return "", parts[0]
		default:
			return parts[0], parts[1]
		}
	case map[string]any:
		return str(x["source"]), str(x["target"])
	}
	return "", ""
}

func trimmed(s string) string { return strings.TrimSpace(s) }

// asInt reads a port written as a YAML integer, a quoted string or a float.
func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	}
	return 0, false
}

// parseStorePort reads both the long (target/published) and the short ("8080:80") compose syntax.
func parseStorePort(v any) (StorePort, bool) {
	switch x := v.(type) {
	case map[string]any:
		c, ok := asInt(x["target"])
		if !ok {
			return StorePort{}, false
		}
		p := StorePort{Container: c, Protocol: strings.ToLower(str(x["protocol"]))}
		if p.Protocol == "" {
			p.Protocol = "tcp"
		}
		if h, ok := asInt(x["published"]); ok {
			p.Host = h
		}
		return p, true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return StorePort{}, false
		}
		proto := "tcp"
		if i := strings.IndexByte(s, '/'); i >= 0 {
			proto = strings.ToLower(s[i+1:])
			s = s[:i]
		}
		parts := strings.Split(s, ":")
		if len(parts) < 2 {
			return StorePort{}, false
		}
		c, err := strconv.Atoi(parts[len(parts)-1])
		if err != nil {
			return StorePort{}, false
		}
		p := StorePort{Container: c, Protocol: proto}
		if h, err := strconv.Atoi(parts[len(parts)-2]); err == nil {
			p.Host = h
		}
		return p, true
	}
	return StorePort{}, false
}

// Manifest builds the Yubeos package description for a store app. base is the directory packages are written to.
func (a *StoreApp) Manifest(base string) (Manifest, error) {
	compose, perms, err := a.convertCompose(base)
	if err != nil {
		return Manifest{}, err
	}
	_ = compose
	m := Manifest{APIVersion: "yubeos.dev/v1", Kind: "Addon"}
	m.Metadata = Metadata{
		ID: a.ID, Name: a.DisplayTitle(false), Version: storeVersion(a.Version),
		Description: truncate(a.TaglineText(false), 300), Icon: a.Icon,
		Categories: storeCategories(a.Category), Author: a.developer(), Homepage: a.Website,
	}
	ui := UI{Embed: "link", Path: storeIndexPath(a.Index), Sidebar: true}
	if mainSvc, ok := a.mainService(); ok && len(mainSvc.Ports) > 0 {
		if p, ok := parseStorePort(mainSvc.Ports[0]); ok {
			ui.Port = p.Container
		}
	}
	if ui.Port == 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(strings.Split(a.PortMap, ",")[0])); err == nil && n > 0 && n < 65536 {
			ui.Port = n
		}
	}
	m.Spec = Spec{
		Runtime: "compose", Compose: "compose.yaml", UI: ui,
		Network:     Network{Expose: "lan", Ports: a.manifestPorts()},
		Permissions: perms,
	}
	return m, m.Validate()
}

func (a StoreApp) developer() string {
	for _, s := range []string{a.Developer, a.Author} {
		if v := strings.TrimSpace(s); v != "" {
			return truncate(v, 80)
		}
	}
	return ""
}

func (a StoreApp) manifestPorts() []Port {
	out := make([]Port, 0, len(a.Ports))
	seen := map[int]bool{}
	for _, p := range a.Ports {
		if seen[p.Container] || p.Container < 1 || p.Container > 65535 {
			continue
		}
		seen[p.Container] = true
		host := "auto"
		if p.Host >= 1024 && p.Host <= 65535 {
			host = strconv.Itoa(p.Host)
		}
		proto := p.Protocol
		if proto != "udp" {
			proto = "tcp"
		}
		out = append(out, Port{Container: p.Container, Host: host, Proto: proto})
	}
	return out
}

// convertCompose returns the compose file rewritten for Yubeos and the permissions it declares.
func (a *StoreApp) convertCompose(base string) ([]byte, Permissions, error) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(a.Compose), &doc); err != nil {
		return nil, Permissions{}, bad("%s: compose is not valid YAML: %v", a.ID, err)
	}
	RewriteDataPaths(doc, base, a.ID)
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, Permissions{}, bad("%s: compose could not be written: %v", a.ID, err)
	}
	var view composeView
	if err := yaml.Unmarshal(out, &view); err != nil {
		return nil, Permissions{}, bad("%s: compose is not valid YAML: %v", a.ID, err)
	}
	perms := Permissions{}
	declaredDev := map[string]bool{}
	for name, svc := range view.Services {
		_ = name
		if truthy(svc.Privileged) || hasEntries(svc.Sysctls) || len(svc.GroupAdd) > 0 || len(svc.DeviceCgroup) > 0 {
			perms.Privileged = true
		}
		if strings.EqualFold(strings.TrimSpace(svc.NetworkMode), "host") {
			perms.HostNetwork = true
		}
		for _, c := range svc.CapAdd {
			if !benignCaps[strings.ToUpper(strings.TrimPrefix(strings.ToUpper(str(c)), "CAP_"))] {
				perms.Privileged = true
			}
		}
		for _, o := range svc.SecurityOpt {
			s := strings.ToLower(str(o))
			if strings.Contains(s, "unconfined") || strings.Contains(s, "label:disable") || strings.Contains(s, "label=disable") {
				perms.Privileged = true
			}
		}
		for _, d := range svc.Devices {
			host := str(d)
			if mm, ok := d.(map[string]any); ok {
				host = str(mm["source"])
				if host == "" {
					host = str(mm["host"])
				}
			}
			host, _, _ = strings.Cut(host, ":")
			host = strings.TrimSpace(host)
			if host != "" && !declaredDev[host] {
				declaredDev[host] = true
				perms.Devices = append(perms.Devices, host)
			}
		}
		for _, v := range svc.Volumes {
			src, _ := volumeParts(v)
			if strings.Contains(src, "docker.sock") {
				perms.DockerSocket = true
			}
			// A device file is mounted as a volume by some apps (tailscale uses /dev/net/tun, terminals use
			// /dev/kvm): declare it exactly like a `devices:` entry so the approval dialog names it.
			if strings.HasPrefix(src, "/dev/") {
				src = path.Clean(src)
				if !declaredDev[src] {
					declaredDev[src] = true
					perms.Devices = append(perms.Devices, src)
				}
			}
		}
	}
	sort.Strings(perms.Devices)
	return out, perms, nil
}

// ComposeFor returns the compose file as it will be written to the add-on directory.
func (a *StoreApp) ComposeFor(base string) ([]byte, error) {
	out, _, err := a.convertCompose(base)
	return out, err
}

func (a StoreApp) mainService() (composeService, bool) {
	var view composeView
	if err := yaml.Unmarshal([]byte(a.Compose), &view); err != nil {
		return composeService{}, false
	}
	if a.Main != "" {
		if svc, ok := view.Services[a.Main]; ok {
			return svc, true
		}
	}
	names := make([]string, 0, len(view.Services))
	for n := range view.Services {
		names = append(names, n)
	}
	if len(names) == 0 {
		return composeService{}, false
	}
	sort.Strings(names)
	return view.Services[names[0]], true
}

func storeIndexPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\r\n\t ") {
		return "/"
	}
	return p
}

var nonID = regexp.MustCompile(`[^a-z0-9-]+`)

// SanitizeID turns a name into a Yubeos add-on id ("Uptime Kuma" → "uptime-kuma").
func SanitizeID(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "_", "-")
	s = nonID.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	if len(s) > 63 {
		s = strings.Trim(s[:63], "-")
	}
	return s
}

var versionPrefix = regexp.MustCompile(`^[vV]`)

// storeVersion keeps the version a manifest can hold; unknown or missing versions become 0.0.0-1.
func storeVersion(v string) string {
	v = strings.TrimSpace(versionPrefix.ReplaceAllString(strings.TrimSpace(v), ""))
	if pkgVer.MatchString(v) {
		return v
	}
	return "0.0.0-1"
}

var categoryRE = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func storeCategories(c string) []string {
	out := []string{}
	for _, part := range strings.Split(c, ",") {
		id := SanitizeID(part)
		if id != "" && categoryRE.MatchString(id) && len(out) < 8 {
			out = append(out, id)
		}
	}
	return out
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	if i := strings.LastIndexByte(cut, ' '); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut) + "…"
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// StoreError names a store app that cannot be represented as a Yubeos package, so the UI can say why instead of
// silently hiding it.
type StoreError struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason"`
}

// Prepare validates every app in the store and returns the installable ones plus the reasons the others cannot
// be installed. It is computed once per store load; the result is not cached on disk.
func Prepare(apps []StoreApp, base string) ([]StoreApp, []StoreError) {
	ok := make([]StoreApp, 0, len(apps))
	var errs []StoreError
	for _, a := range apps {
		a := a
		if err := a.Describe(); err != nil {
			errs = append(errs, StoreError{ID: a.ID, Name: a.displayName(), Reason: storeReason(err)})
			continue
		}
		m, err := a.Manifest(base)
		if err != nil {
			errs = append(errs, StoreError{ID: a.ID, Name: a.displayName(), Reason: storeReason(err)})
			continue
		}
		compose, err := a.ComposeFor(base)
		if err != nil {
			errs = append(errs, StoreError{ID: a.ID, Name: a.displayName(), Reason: storeReason(err)})
			continue
		}
		if err := CheckCompose(m, compose); err != nil {
			errs = append(errs, StoreError{ID: a.ID, Name: a.displayName(), Reason: storeReason(err)})
			continue
		}
		rewriteVolumeSources(&a, base)
		ok = append(ok, a)
	}
	return ok, errs
}

// rewriteVolumeSources points the mount list the UI shows at where the data will really live (inside the add-on
// directory), instead of the CasaOS /DATA placeholders the compose file is written with.
func rewriteVolumeSources(a *StoreApp, base string) {
	appdata, data := AppdataDir(base, a.ID), DataDir(base, a.ID)
	for i, v := range a.Volumes {
		src, dst, found := strings.Cut(v, " → ")
		if !found {
			continue
		}
		if mapped, changed := mapDataPath(src, appdata, data); changed {
			a.Volumes[i] = mapped + " → " + dst
		}
	}
}

func storeReason(err error) string {
	return strings.TrimSpace(strings.TrimPrefix(err.Error(), ErrInvalidManifest.Error()+": "))
}

var _ = fmt.Sprintf
