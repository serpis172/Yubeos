// Package deb only holds the test of the maintainer-script helper next to it.
package deb

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, inc string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", append([]string{"yubeos-samba-include"}, args...)...)
	cmd.Env = append(os.Environ(), "YUBEOS_SAMBA_INCLUDE="+inc)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestSambaIncludeAddCheckRemove(t *testing.T) {
	dir := t.TempDir()
	conf, inc := filepath.Join(dir, "smb.conf"), filepath.Join(dir, "yubeos.conf")
	orig := "[global]\n   workgroup = WORKGROUP\n\n[printers]\n   path = /var/spool/samba\n"
	if err := os.WriteFile(conf, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, inc, "check", conf); err == nil {
		t.Fatal("check passed before add")
	}
	for i := 0; i < 2; i++ { // idempotent
		if out, err := run(t, inc, "add", conf); err != nil {
			t.Fatalf("add: %v %s", err, out)
		}
	}
	got, _ := os.ReadFile(conf)
	if strings.Count(string(got), "include = "+inc) != 1 || !strings.HasPrefix(string(got), orig) {
		t.Fatalf("after add:\n%s", got)
	}
	if _, err := os.Stat(conf + ".yubeos-orig"); err != nil {
		t.Fatalf("no backup of the original: %v", err)
	}
	if _, err := run(t, inc, "check", conf); err != nil {
		t.Fatalf("check failed after add: %v", err)
	}
	// a different include path is not ours
	if _, err := run(t, filepath.Join(dir, "other.conf"), "check", conf); err == nil {
		t.Fatal("check matched another file")
	}
	if out, err := run(t, inc, "remove", conf); err != nil {
		t.Fatalf("remove: %v %s", err, out)
	}
	got, _ = os.ReadFile(conf)
	if string(got) != orig {
		t.Fatalf("remove did not restore the file:\n%q", got)
	}
	if st, _ := os.Stat(conf); st.Mode().Perm() != 0o640 {
		t.Fatalf("mode changed to %v", st.Mode().Perm())
	}
}

func TestSambaIncludeWithoutSambaAndBadUsage(t *testing.T) {
	inc := filepath.Join(t.TempDir(), "yubeos.conf")
	missing := filepath.Join(t.TempDir(), "nope", "smb.conf")
	for _, a := range []string{"add", "remove"} {
		if out, err := run(t, inc, a, missing); err != nil {
			t.Fatalf("%s without smb.conf must be a no-op: %v %s", a, err, out)
		}
	}
	if _, err := run(t, inc, "bogus"); err == nil {
		t.Fatal("unknown action accepted")
	}
}

// With a real Samba: after `add`, a share written to the included file is actually visible to smbd's parser.
func TestSambaReadsTheIncludedShares(t *testing.T) {
	testparm, err := exec.LookPath("testparm")
	if err != nil {
		t.Skip("testparm (Samba) not installed")
	}
	dir := t.TempDir()
	conf, inc := filepath.Join(dir, "smb.conf"), filepath.Join(dir, "yubeos.conf")
	if err := os.WriteFile(conf, []byte("[global]\n   workgroup = WORKGROUP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inc, []byte("# Managed by Yubeos\n[media]\n   path = /tmp\n   read only = yes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	see := func() string {
		out, _ := exec.Command(testparm, "-s", "--suppress-prompt", "--section-name=media", conf).CombinedOutput()
		return string(out)
	}
	if strings.Contains(see(), "path = /tmp") {
		t.Fatal("Samba sees the share without the include line: the test proves nothing")
	}
	if out, err := run(t, inc, "add", conf); err != nil {
		t.Fatalf("add: %v %s", err, out)
	}
	if !strings.Contains(see(), "path = /tmp") {
		t.Fatalf("Samba does not load the included share:\n%s", see())
	}
}
