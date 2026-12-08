//go:build unix

package privd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

// fakeZpool puts a `zpool` that records its argv on PATH, so the test asserts exactly what the helper would run.
func fakeZpool(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(dir, "zpool"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func zpoolArgs(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("zpool did not run: %v", err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func call(t *testing.T, h Handler, params any) (any, error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return h(context.Background(), priv.Meta{}, raw)
}

func TestPoolCreateRebuildsTheCommandFromIntent(t *testing.T) {
	log := fakeZpool(t)
	atime := false
	if _, err := call(t, poolCreate, poolCreateParams{
		Pool: "tank", Layout: "mirror", Disks: []string{"/dev/sda", "/dev/disk/by-id/ata-X"},
		Ashift: 12, Compression: "lz4", Atime: &atime,
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"create", "-f", "-o", "ashift=12", "-O", "compression=lz4", "-O", "atime=off",
		"tank", "mirror", "/dev/sda", "/dev/disk/by-id/ata-X"}
	if got := zpoolArgs(t, log); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}

func TestPoolExportRebuildsTheCommand(t *testing.T) {
	log := fakeZpool(t)
	if _, err := call(t, poolExport, poolParams{Pool: "tank"}); err != nil {
		t.Fatal(err)
	}
	if got := zpoolArgs(t, log); strings.Join(got, " ") != "export tank" {
		t.Fatalf("argv = %q", got)
	}
	for _, bad := range []string{"tank; reboot", "-f", "/dev/sda", "tank/../x"} {
		if _, err := call(t, poolExport, poolParams{Pool: bad}); err == nil {
			t.Fatalf("pool %q was accepted", bad)
		}
	}
}

func TestPoolCreateRefusesAnythingThatIsNotAValidatedIntent(t *testing.T) {
	for name, p := range map[string]poolCreateParams{
		"shell in pool":     {Pool: "tank; rm -rf /", Layout: "stripe", Disks: []string{"/dev/sda"}, Ashift: 12, Compression: "lz4"},
		"path traversal":    {Pool: "tank", Layout: "stripe", Disks: []string{"/dev/../../etc/shadow"}, Ashift: 12, Compression: "lz4"},
		"outside /dev":      {Pool: "tank", Layout: "stripe", Disks: []string{"/root/sda"}, Ashift: 12, Compression: "lz4"},
		"duplicate disk":    {Pool: "tank", Layout: "mirror", Disks: []string{"/dev/sda", "/dev/sda"}, Ashift: 12, Compression: "lz4"},
		"no disk":           {Pool: "tank", Layout: "stripe", Disks: nil, Ashift: 12, Compression: "lz4"},
		"layout injection":  {Pool: "tank", Layout: "stripe -o altroot=/", Disks: []string{"/dev/sda"}, Ashift: 12, Compression: "lz4"},
		"ashift too small":  {Pool: "tank", Layout: "stripe", Disks: []string{"/dev/sda"}, Ashift: 8, Compression: "lz4"},
		"compression flag":  {Pool: "tank", Layout: "stripe", Disks: []string{"/dev/sda"}, Ashift: 12, Compression: "lz4 -f"},
		"empty compression": {Pool: "tank", Layout: "stripe", Disks: []string{"/dev/sda"}, Ashift: 12},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := call(t, poolCreate, p); err == nil {
				t.Fatal("invalid intent must be refused")
			}
		})
	}
}

func TestPoolScrubAndDestroy(t *testing.T) {
	log := fakeZpool(t)
	if _, err := call(t, poolScrub, scrubParams{Pool: "tank", Op: "start"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, poolScrub, scrubParams{Pool: "tank", Op: "stop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, poolDestroy, poolParams{Pool: "tank"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(zpoolArgs(t, log), " "); got != "scrub tank scrub -s tank destroy tank" {
		t.Fatalf("argv = %q", got)
	}
	for name, p := range map[string]any{
		"unknown scrub op": scrubParams{Pool: "tank", Op: "pause"},
		"bad pool":         scrubParams{Pool: "$(id)", Op: "start"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := call(t, poolScrub, p); err == nil {
				t.Fatal("invalid scrub must be refused")
			}
		})
	}
	if _, err := call(t, poolDestroy, poolParams{Pool: "tank -f"}); err == nil {
		t.Fatal("invalid destroy must be refused")
	}
}

func TestPoolMethodsAreRegisteredWithTheirClass(t *testing.T) {
	s := NewServer(nil)
	RegisterStorage(s)
	for name, want := range map[string]Class{"storage.pool.create": Mutate, "storage.pool.scrub": Mutate, "storage.pool.destroy": Destructive} {
		m, ok := s.methods[name]
		if !ok || m.Class != want {
			t.Fatalf("%s: method missing or class %v (want %v)", name, m.Class, want)
		}
	}
}
