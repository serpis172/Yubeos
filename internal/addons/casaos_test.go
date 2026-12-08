package addons

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

// fakeCaller records helper calls so an install can be checked without Docker.
type fakeCaller struct {
	method string
	params map[string]any
	calls  int
}

func (f *fakeCaller) Call(_ context.Context, method string, _ priv.Meta, params, _ any) error {
	f.method, f.calls = method, f.calls+1
	if m, ok := params.(map[string]any); ok {
		f.params = m
	}
	return nil
}

const casaApp = `{
  "Apps": [{
    "id": "uptime-kuma",
    "name": "UptimeKuma",
    "title": {"en": "Uptime Kuma", "it": "Uptime Kuma"},
    "tagline": {"en": "Self-hosted monitoring", "it": "Monitoraggio self-hosted"},
    "description": {"en": "A monitoring tool.", "it": "Uno strumento di monitoraggio."},
    "icon": "https://example.org/icon.svg",
    "category": "Networking",
    "version": "2.4.0",
    "portMap": "3001",
    "index": "/dashboard",
    "main": "uptimekuma",
    "compose": "name: uptimekuma\nservices:\n  uptimekuma:\n    image: louislam/uptime-kuma:2.4.0\n    ports:\n      - target: 3001\n        published: \"3001\"\n    volumes:\n      - type: bind\n        source: /DATA/AppData/$AppID/data\n        target: /app/data\n      - type: bind\n        source: /DATA/Media\n        target: /media\n"
  }]
}`

func TestParseCasaStore(t *testing.T) {
	apps, err := ParseCasaStore([]byte(casaApp), "test")
	if err != nil || len(apps) != 1 {
		t.Fatalf("apps = %v, %v", apps, err)
	}
	if apps[0].Title.pick(false) != "Uptime Kuma" || apps[0].Source != "test" {
		t.Fatalf("app = %+v", apps[0])
	}
	for _, raw := range []string{
		`{"Apps":[{"id":"Uptime Kuma","compose":"x"}]}`,
		`{"Apps":[{"id":"a","compose":""}]}`,
		`{"Apps":[{"id":"a","compose":"x"},{"id":"a","compose":"y"}]}`,
		`{"Apps":[{"id":"a"`,
	} {
		if _, err := ParseCasaStore([]byte(raw), "test"); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestStoreAppManifestAndPaths(t *testing.T) {
	apps, err := ParseCasaStore([]byte(casaApp), "test")
	if err != nil {
		t.Fatal(err)
	}
	a := apps[0]
	if err := a.Describe(); err != nil {
		t.Fatal(err)
	}
	if len(a.Ports) != 1 || a.Ports[0].Container != 3001 || a.Ports[0].Host != 3001 {
		t.Fatalf("ports = %+v", a.Ports)
	}
	if len(a.Volumes) != 2 {
		t.Fatalf("volumes = %v", a.Volumes)
	}
	base := "/var/lib/yubeos/addons"
	m, err := a.Manifest(base)
	if err != nil {
		t.Fatal(err)
	}
	if m.Metadata.ID != "uptime-kuma" || m.Spec.UI.Port != 3001 || m.Spec.UI.Path != "/dashboard" {
		t.Fatalf("manifest = %+v", m)
	}
	if len(m.Spec.Network.Ports) != 1 || m.Spec.Network.Ports[0].Host != "3001" {
		t.Fatalf("network = %+v", m.Spec.Network)
	}
	compose, err := a.ComposeFor(base)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(base, "uptime-kuma", "appdata", "data"),
		filepath.Join(base, "uptime-kuma", "data", "Media"),
	}
	for _, w := range want {
		if !strings.Contains(string(compose), w) {
			t.Fatalf("compose does not contain %q:\n%s", w, compose)
		}
	}
	if strings.Contains(string(compose), "/DATA") {
		t.Fatalf("a CasaOS path survived:\n%s", compose)
	}
	if err := CheckCompose(m, compose); err != nil {
		t.Fatalf("converted compose is refused: %v", err)
	}
}

func TestStoreAppPermissions(t *testing.T) {
	a := StoreApp{ID: "frigate", Title: Loc{EN: "Frigate"}, Version: "1.0.0", Compose: `services:
  frigate:
    image: ghcr.io/blakeblackshear/frigate:stable
    privileged: true
    network_mode: host
    devices:
      - /dev/dri:/dev/dri
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - /DATA/AppData/$AppID/config:/config
    ports: ["5000:5000"]
`}
	if err := a.Describe(); err != nil {
		t.Fatal(err)
	}
	m, err := a.Manifest("/addons")
	if err != nil {
		t.Fatal(err)
	}
	p := m.Spec.Permissions
	if !p.Privileged || !p.HostNetwork || !p.DockerSocket || len(p.Devices) != 1 || p.Devices[0] != "/dev/dri" {
		t.Fatalf("permissions = %+v", p)
	}
	if !m.NeedsApproval(false) {
		t.Fatal("a risky app does not require approval")
	}
	compose, err := a.ComposeFor("/addons")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckCompose(m, compose); err != nil {
		t.Fatalf("declared permissions do not satisfy the compose check: %v", err)
	}
}

func TestStoreAppRefusesSystemPaths(t *testing.T) {
	a := StoreApp{ID: "sneaky", Title: Loc{EN: "Sneaky"}, Version: "1.0.0", Compose: `services:
  sneaky:
    image: busybox
    volumes: ["/etc:/host-etc"]
`}
	if err := a.Describe(); err != nil {
		t.Fatal(err)
	}
	m, err := a.Manifest("/addons")
	if err != nil {
		t.Fatal(err)
	}
	compose, err := a.ComposeFor("/addons")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckCompose(m, compose); err == nil {
		t.Fatal("a bind mount of /etc was accepted")
	}
	if _, errs := Prepare([]StoreApp{a}, "/addons"); len(errs) != 1 {
		t.Fatalf("Prepare did not report the app: %v", errs)
	}
}

func TestInstallStoreApp(t *testing.T) {
	apps, _ := ParseCasaStore([]byte(casaApp), "test")
	dir := t.TempDir()
	caller := &fakeCaller{}
	mgr := &Manager{Dir: dir, Caller: caller}
	m, err := mgr.InstallStore(context.Background(), apps[0], nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if m.Metadata.ID != "uptime-kuma" || len(mgr.Actions()) != 1 || mgr.Actions()[0] != "install uptime-kuma" {
		t.Fatalf("manifest = %+v, actions = %v", m, mgr.Actions())
	}
	if caller.method != "compose.lifecycle" || caller.params["action"] != "install" || caller.params["id"] != "uptime-kuma" {
		t.Fatalf("helper call = %s %v", caller.method, caller.params)
	}
	written, err := os.ReadFile(filepath.Join(dir, "uptime-kuma", "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), filepath.Join(dir, "uptime-kuma", "appdata", "data")) {
		t.Fatalf("compose was written without the rewritten path:\n%s", written)
	}
	override, err := os.ReadFile(filepath.Join(dir, "uptime-kuma", "compose.yubeos.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`dev.yubeos.icon: "https://example.org/icon.svg"`, `dev.yubeos.categories: "networking"`, "no-new-privileges:true"} {
		if !strings.Contains(string(override), want) {
			t.Fatalf("override misses %q:\n%s", want, override)
		}
	}
}

// TestBuiltinStore converts every application the embedded store ships: this is the check that a regenerated
// store still produces valid Yubeos packages, and it names the apps that cannot be represented.
func TestBuiltinStore(t *testing.T) {
	raw := StoreJSON()
	if len(raw) == 0 {
		t.Fatal("the embedded store is empty")
	}
	apps, err := ParseCasaStore(raw, "casaos")
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) < 150 {
		t.Fatalf("the store only holds %d apps", len(apps))
	}
	ok, errs := Prepare(apps, "/var/lib/yubeos/addons")
	for _, e := range errs {
		t.Logf("not installable: %s (%s): %s", e.ID, e.Name, e.Reason)
	}
	if len(ok) < 120 {
		t.Fatalf("only %d of %d apps convert", len(ok), len(apps))
	}
	if len(ok)+len(errs) != len(apps) {
		t.Fatalf("apps counted twice: %d + %d != %d", len(ok), len(errs), len(apps))
	}
	for _, a := range ok {
		m, err := a.Manifest("/var/lib/yubeos/addons")
		if err != nil {
			t.Fatalf("%s: %v", a.ID, err)
		}
		if m.Spec.UI.Embed != "link" || m.Metadata.Name == "" {
			t.Fatalf("%s: manifest = %+v", a.ID, m)
		}
		// What the detail dialog lists must be where the data really lands, not the CasaOS /DATA placeholder.
		for _, v := range a.Volumes {
			src, _, _ := strings.Cut(v, " → ") // the container side may legitimately be /DATA
			if strings.Contains(src, "/DATA") {
				t.Fatalf("%s: mount still shows a CasaOS path: %s", a.ID, v)
			}
		}
		compose, err := a.ComposeFor("/var/lib/yubeos/addons")
		if err != nil {
			t.Fatalf("%s: %v", a.ID, err)
		}
		if strings.Contains(string(compose), "/DATA/AppData") {
			t.Fatalf("%s: a CasaOS appdata path survived", a.ID)
		}
		if err := CheckCompose(m, compose); err != nil {
			t.Fatalf("%s: %v", a.ID, err)
		}
	}
}

func TestStoreLoadAndGet(t *testing.T) {
	s := &Store{}
	apps, errs := s.Load("/addons")
	if len(apps) == 0 || len(errs) > len(StoreJSON())/100 {
		t.Fatalf("apps = %d, errors = %d", len(apps), len(errs))
	}
	if _, ok := s.Get("/addons", apps[0].ID); !ok {
		t.Fatalf("%s not found", apps[0].ID)
	}
	if _, ok := s.Get("/addons", "does-not-exist"); ok {
		t.Fatal("an unknown id was found")
	}
	if _, err := json.Marshal(apps[0]); err != nil {
		t.Fatal(err)
	}
}
