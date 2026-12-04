package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The historical form must keep working unchanged: a plain string is a root every signed-in user can use.
func TestRootStringFormIsVisibleToEveryone(t *testing.T) {
	c, err := Load(writeConfig(t, "files:\n  roots:\n    - /mnt/media\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Files.Roots) != 1 {
		t.Fatalf("roots = %+v", c.Files.Roots)
	}
	r := c.Files.Roots[0]
	if r.Path != "/mnt/media" || len(r.Groups) != 0 || r.ReadOnly() || r.Label != "" {
		t.Fatalf("string root = %+v", r)
	}
}

func TestRootObjectForm(t *testing.T) {
	c, err := Load(writeConfig(t, `files:
  roots:
    - /mnt/media
    - path: /mnt/backup
      label: Backup
      groups: [backup, media]
      mode: ro
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := c.Files.Roots[1]
	if r.Path != "/mnt/backup" || r.Label != "Backup" || len(r.Groups) != 2 || !r.ReadOnly() {
		t.Fatalf("object root = %+v", r)
	}
	if paths := c.Files.RootPaths(); len(paths) != 2 || paths[1] != "/mnt/backup" {
		t.Fatalf("RootPaths = %v", paths)
	}
}

// A typo in an object root must fail the load: "group:" instead of "groups:" would otherwise open the root to everyone.
func TestRootObjectRejectsUnknownKeys(t *testing.T) {
	_, err := Load(writeConfig(t, "files:\n  roots:\n    - path: /mnt/x\n      group: [media]\n"), nil)
	if err == nil || !strings.Contains(err.Error(), "group") {
		t.Fatalf("unknown key accepted: %v", err)
	}
}

func TestRootValidation(t *testing.T) {
	cases := map[string]Root{
		"empty path":    {},
		"relative":      {Path: "srv/x"},
		"root":          {Path: "/"},
		"bad mode":      {Path: "/mnt/x", Mode: "read-only"},
		"bad group":     {Path: "/mnt/x", Groups: []string{"-x"}},
		"long label":    {Path: "/mnt/x", Label: strings.Repeat("a", 65)},
		"double group":  {Path: "/mnt/x", Groups: []string{"media", "media"}},
		"newline label": {Path: "/mnt/x", Label: "a\nb"},
	}
	for name, root := range cases {
		c := Default()
		c.Files.Roots = []Root{root}
		if err := c.Validate(); err == nil {
			t.Fatalf("%s: accepted %+v", name, root)
		}
	}
	ok := Default()
	ok.Files.Roots = []Root{{Path: "/mnt/x", Label: "X", Groups: []string{"media", "backup_2"}, Mode: "ro"}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid root refused: %v", err)
	}
}

// A plain root must still serialise as a string, so a round-trip stays readable; an object keeps its fields.
func TestRootJSONRoundTrip(t *testing.T) {
	c := Default()
	c.Files.Roots = []Root{{Path: "/mnt/a"}, {Path: "/mnt/b", Label: "B", Groups: []string{"media"}, Mode: "ro"}}
	raw, err := json.Marshal(c.Files)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"/mnt/a"`) {
		t.Fatalf("plain root not a string: %s", raw)
	}
	var back Files
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Roots) != 2 || back.Roots[1].Label != "B" || !back.Roots[1].ReadOnly() {
		t.Fatalf("round trip = %+v", back.Roots)
	}
}

// YUBEOS_FILES_ROOTS keeps its old meaning: a comma-separated list of paths visible to everyone.
func TestRootsEnvListParses(t *testing.T) {
	c, err := Load("", []string{"YUBEOS_FILES_ROOTS=/mnt/a, /mnt/b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Files.Roots) != 2 || c.Files.Roots[1].Path != "/mnt/b" || len(c.Files.Roots[1].Groups) != 0 {
		t.Fatalf("roots = %+v", c.Files.Roots)
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
