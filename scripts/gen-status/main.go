// Command gen-status renders the status tables of README.md and docs/ROADMAP.md from docs/status.yaml.
//
// The project used to repeat its phase state in five documents, and they disagreed (docs/ROADMAP.md A-E06, A-19).
// Now the numbers live in one file and every table is generated between a pair of HTML comment markers:
//
//	<!-- status:begin ... -->  ...generated...  <!-- status:end -->
//
// `go run ./scripts/gen-status` rewrites the blocks; `go run ./scripts/gen-status -check` exits 1 when a block is out
// of date (the CI gate). Run either command from the repository root.
package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	beginMarker = "<!-- status:begin"
	endMarker   = "<!-- status:end -->"
)

type status struct {
	Updated  string `yaml:"updated"`
	Overall  int    `yaml:"overall"`
	Features int    `yaml:"features"`
	Gate     int    `yaml:"gate"`
	Areas    []struct {
		Name    string `yaml:"name"`
		Percent int    `yaml:"percent"`
		Basis   string `yaml:"basis"`
	} `yaml:"areas"`
}

// targets are the files whose generated block is rewritten, in the order they are reported.
var targets = []struct {
	path    string
	heading string
}{
	{"README.md", "README status line and weakest areas"},
	{"docs/ROADMAP.md", "ROADMAP scorecard table"},
}

func main() {
	check := flag.Bool("check", false, "exit 1 instead of writing when a generated block is out of date")
	flag.Parse()

	raw, err := os.ReadFile("docs/status.yaml")
	if err != nil {
		fail("%v", err)
	}
	var st status
	if err := yaml.Unmarshal(raw, &st); err != nil {
		fail("docs/status.yaml: %v", err)
	}
	if len(st.Areas) == 0 || st.Overall == 0 {
		fail("docs/status.yaml: no areas or no overall percentage")
	}

	blocks := map[string]string{
		"README.md":       st.readmeBlock(),
		"docs/ROADMAP.md": st.roadmapBlock(),
	}
	stale := 0
	for _, t := range targets {
		changed, err := render(t.path, blocks[t.path], *check)
		if err != nil {
			fail("%s: %v", t.path, err)
		}
		if changed {
			stale++
			if *check {
				fmt.Printf("stale: %s (%s)\n", t.path, t.heading)
			} else {
				fmt.Printf("updated: %s (%s)\n", t.path, t.heading)
			}
		}
	}
	if *check && stale > 0 {
		fmt.Println("run `make status` and commit the result")
		os.Exit(1)
	}
	if !*check && stale == 0 {
		fmt.Println("status tables are already up to date")
	}
}

// render replaces the block between the markers in one file and reports whether it changed anything.
func render(path, block string, check bool) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	text := string(raw)
	start := strings.Index(text, beginMarker)
	if start < 0 {
		return false, fmt.Errorf("no %q marker", beginMarker)
	}
	openEnd := strings.Index(text[start:], "-->")
	if openEnd < 0 {
		return false, fmt.Errorf("%q marker is not closed with -->", beginMarker)
	}
	openEnd += start + len("-->")
	end := strings.Index(text[openEnd:], endMarker)
	if end < 0 {
		return false, fmt.Errorf("no %q marker after the begin marker", endMarker)
	}
	end += openEnd

	next := text[:openEnd] + "\n" + block + text[end:]
	if next == text {
		return false, nil
	}
	if check {
		return true, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return true, os.WriteFile(path, []byte(next), info.Mode().Perm())
}

func (s status) readmeBlock() string {
	weakest := make([]int, len(s.Areas))
	for i := range weakest {
		weakest[i] = i
	}
	sort.SliceStable(weakest, func(a, b int) bool { return s.Areas[weakest[a]].Percent < s.Areas[weakest[b]].Percent })
	var b strings.Builder
	fmt.Fprintf(&b, "\n**Overall %d %%** · planned features %d %% · 1.0 gate %d %% · updated %s\n\n", s.Overall, s.Features, s.Gate, s.Updated)
	b.WriteString("Weakest areas (the full scorecard is in [ROADMAP A.2](docs/ROADMAP.md#a2-scorecard)):\n\n")
	for _, i := range weakest[:3] {
		fmt.Fprintf(&b, "- %s — %d %%\n", s.Areas[i].Name, s.Areas[i].Percent)
	}
	return b.String()
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gen-status: "+format+"\n", args...)
	os.Exit(1)
}

func (s status) roadmapBlock() string {
	var b strings.Builder
	b.WriteString("\n| Area | Done | Basis (measured) |\n|---|---:|---|\n")
	for _, a := range s.Areas {
		fmt.Fprintf(&b, "| %s | %d %% | %s |\n", a.Name, a.Percent, a.Basis)
	}
	fmt.Fprintf(&b, "\n**Overall %d %%.** Feature work alone: %d %%. 1.0 gate (tests + release + security acceptance): **%d %%**, because it depends almost entirely on the VM lab (TD-007).\n", s.Overall, s.Features, s.Gate)
	return b.String()
}
