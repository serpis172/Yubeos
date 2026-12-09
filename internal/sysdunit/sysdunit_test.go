package sysdunit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The drop-in must stay with the unit that runs the file worker: moving it back to yubeosd.service would ask the
// daemon to write inside a root, which ADR-0015 stage 3 removed on purpose.
func TestDropInBelongsToTheHelperUnit(t *testing.T) {
	if DropInDir != "/etc/systemd/system/yubeos-priv.service.d" || Unit != "yubeos-priv.service" {
		t.Fatalf("DropInDir = %q, Unit = %q", DropInDir, Unit)
	}
	res, err := RenderRootsDropIn([]string{"/mnt"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, Unit) {
		t.Fatalf("the header does not name %s:\n%s", Unit, res.Content)
	}
}

func TestRender(t *testing.T) {
	res, err := RenderRootsDropIn([]string{"/mnt/tank", "/mnt/tank/", "/srv/My Files", `/mnt/we"ird\dir%x`, "/home/alice/share", "/proc/x", "/run/user/1000/x", "/data"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"[Service]\n",
		"ReadWritePaths=-/data\n",
		"ReadWritePaths=-/mnt/tank\n",
		"ReadWritePaths=\"-/srv/My Files\"\n",
		`ReadWritePaths="-/mnt/we\"ird\\dir%%x"` + "\n",
		"# not listed: /home/alice/share (ProtectHome=yes hides /home",
	} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("missing %q in:\n%s", want, res.Content)
		}
	}
	if strings.Count(res.Content, "ReadWritePaths=-/mnt/tank\n") != 1 {
		t.Errorf("duplicate roots not merged:\n%s", res.Content)
	}
	if len(res.Writable) != 4 || len(res.Skipped) != 3 {
		t.Errorf("writable=%v skipped=%v", res.Writable, res.Skipped)
	}
	// stable: same roots in another order give the same file (so `dropin --check` is meaningful)
	again, _ := RenderRootsDropIn([]string{"/data", "/run/user/1000/x", "/proc/x", "/home/alice/share", `/mnt/we"ird\dir%x`, "/srv/My Files", "/mnt/tank"})
	if again.Content != res.Content {
		t.Errorf("rendering depends on the order of the roots:\n%s\n---\n%s", res.Content, again.Content)
	}
}

func TestRenderRefusesUnsafeRoots(t *testing.T) {
	for _, bad := range [][]string{{"relative/dir"}, {"/"}, {"/mnt/a\nExecStartPre=/bin/sh"}, {"/mnt/a\x00b"}, {"//"}} {
		if _, err := RenderRootsDropIn(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The strongest check available without a running systemd: have the real parser read the unit plus the drop-in.
func TestSystemdAcceptsTheDropIn(t *testing.T) {
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("systemd-analyze not installed")
	}
	unit, err := os.ReadFile("../../packaging/systemd/yubeosd.service")
	if err != nil {
		t.Fatal(err)
	}
	res, err := RenderRootsDropIn([]string{"/mnt", "/srv/My Files", `/mnt/we"ird\dir%x`, "/data"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "yubeosd.service.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	// the unit's binary does not exist here; point it at /bin/true so only the settings are judged
	unitTxt := strings.Replace(string(unit), "ExecStart=/usr/bin/yubeosd", "ExecStart=/bin/true", 1)
	if err := os.WriteFile(filepath.Join(dir, "yubeosd.service"), []byte(unitTxt), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "yubeosd.service.d", DropInName), []byte(res.Content), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(analyze, "verify", filepath.Join(dir, "yubeosd.service")).CombinedOutput()
	text := string(out)
	for _, bad := range []string{"ReadWritePaths", "Unknown key", "Invalid", "Unbalanced", "ignoring"} {
		if strings.Contains(text, bad) {
			t.Fatalf("systemd rejected the drop-in (%q):\n%s", bad, text)
		}
	}
	_ = err // verify also complains about units we do not ship here (yubeos-priv.service); only our settings matter
}

// A deliberately broken drop-in must trip the same check, otherwise the test above proves nothing.
func TestSystemdCheckIsNotVacuous(t *testing.T) {
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("systemd-analyze not installed")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "x.service.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "x.service"), []byte("[Service]\nExecStart=/bin/true\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "x.service.d", "10.conf"), []byte("[Service]\nReadWritePathz=-/mnt\n"), 0o644)
	out, _ := exec.Command(analyze, "verify", filepath.Join(dir, "x.service")).CombinedOutput()
	if !strings.Contains(string(out), "Unknown key") {
		t.Fatalf("systemd-analyze did not flag a bogus key: %s", out)
	}
}
