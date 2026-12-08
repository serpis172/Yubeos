// Command casaos-store imports the CasaOS AppStore repository into the compact store Yubeos embeds.
//
//	CasaOS-AppStore main branch zip:
//	  curl -L -o casaos.zip https://github.com/IceWhaleTech/CasaOS-AppStore/archive/refs/heads/main.zip
//	  go run ./scripts/casaos-store -zip casaos.zip -out internal/addons/store/casaos.json
//
//	or from a checkout:
//	  go run ./scripts/casaos-store -dir ../CasaOS-AppStore/Apps -out internal/addons/store/casaos.json
//
// Only the two languages Yubeos speaks are kept, descriptions are shortened to their first paragraphs, and every
// app keeps its original compose file: the conversion to a Yubeos package happens at install time.
package main

import (
	"archive/zip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/serpis172/Yubeos/internal/addons"
)

var composeName = regexp.MustCompile(`(?:^|/)Apps/([^/]+)/(?:docker-compose|compose)\.ya?ml$`)

// storeApp is the wire shape written to the store file: the Yubeos StoreApp plus the raw CasaOS metadata the
// importer reads. Only the Yubeos fields survive in the output.
type casa struct {
	ID            string         `yaml:"id"`
	Main          string         `yaml:"main"`
	Author        string         `yaml:"author"`
	Developer     string         `yaml:"developer"`
	Category      string         `yaml:"category"`
	Icon          string         `yaml:"icon"`
	Thumbnail     string         `yaml:"thumbnail"`
	Index         string         `yaml:"index"`
	PortMap       string         `yaml:"port_map"`
	Scheme        string         `yaml:"scheme"`
	Version       string         `yaml:"version"`
	StoreAppID    string         `yaml:"store_app_id"`
	Website       string         `yaml:"website"`
	Repo          string         `yaml:"repo"`
	Architectures []string       `yaml:"architectures"`
	Screenshot    []string       `yaml:"screenshot_link"`
	Title         map[string]any `yaml:"title"`
	Tagline       map[string]any `yaml:"tagline"`
	Description   map[string]any `yaml:"description"`
	Tips          map[string]any `yaml:"tips"`
}

func main() {
	zipPath := flag.String("zip", "", "CasaOS-AppStore archive (.zip)")
	dir := flag.String("dir", "", "directory holding the Apps/ tree")
	out := flag.String("out", "internal/addons/store/casaos.json", "output store file")
	flag.Parse()

	files := map[string][]byte{}
	var err error
	switch {
	case *zipPath != "":
		files, err = readZip(*zipPath)
	case *dir != "":
		files, err = readDir(*dir)
	default:
		fmt.Fprintln(os.Stderr, "one of -zip or -dir is required")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	apps := make([]addons.StoreApp, 0, len(files))
	used := map[string]bool{}
	for name, compose := range files {
		app, ok := convert(name, compose)
		if !ok {
			continue
		}
		id := app.ID
		for n := 2; used[id]; n++ {
			id = fmt.Sprintf("%s-%d", app.ID, n)
		}
		app.ID = id
		used[id] = true
		apps = append(apps, app)
	}
	sort.Slice(apps, func(i, j int) bool { return strings.ToLower(apps[i].Title.EN) < strings.ToLower(apps[j].Title.EN) })

	data, err := json.Marshal(addons.CasaStore{Apps: apps})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%d apps, %d bytes → %s\n", len(apps), len(data), *out)
}

func readZip(p string) (map[string][]byte, error) {
	r, err := zip.OpenReader(p)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out := map[string][]byte{}
	for _, f := range r.File {
		m := composeName.FindStringSubmatch(f.Name)
		if m == nil {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(rc, 1<<20))
		rc.Close()
		if err != nil {
			return nil, err
		}
		out[m[1]] = body
	}
	return out, nil
}

func readDir(root string) (map[string][]byte, error) {
	out := map[string][]byte{}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		for _, n := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"} {
			if body, err := os.ReadFile(filepath.Join(root, e.Name(), n)); err == nil {
				out[e.Name()] = body
				break
			}
		}
	}
	return out, nil
}

func convert(dirName string, compose []byte) (addons.StoreApp, bool) {
	var doc map[string]any
	if err := yaml.Unmarshal(compose, &doc); err != nil {
		return addons.StoreApp{}, false
	}
	meta, _ := doc["x-casaos"].(map[string]any)
	if meta == nil {
		return addons.StoreApp{}, false
	}
	var c casa
	if err := yaml.Unmarshal(compose, &struct {
		Meta *casa `yaml:"x-casaos"`
	}{Meta: &c}); err != nil {
		return addons.StoreApp{}, false
	}
	// The x-casaos blocks are the catalogue metadata (in fifteen languages); Yubeos keeps the normalised en/it
	// copy above, so the stored compose file carries only what Docker needs.
	delete(doc, "x-casaos")
	if services, ok := doc["services"].(map[string]any); ok {
		for _, raw := range services {
			if svc, ok := raw.(map[string]any); ok {
				delete(svc, "x-casaos")
			}
		}
	}
	slim, err := yaml.Marshal(doc)
	if err != nil {
		return addons.StoreApp{}, false
	}
	app := addons.StoreApp{
		Name:        dirName,
		Title:       loc(c.Title),
		Tagline:     loc(c.Tagline),
		Description: loc(clip(c.Description, 900)),
		Icon:        strings.TrimSpace(c.Icon),
		Thumbnail:   strings.TrimSpace(c.Thumbnail),
		Category:    strings.TrimSpace(c.Category),
		Main:        strings.TrimSpace(c.Main),
		Version:     strings.TrimSpace(c.Version),
		Author:      strings.TrimSpace(c.Author),
		Developer:   strings.TrimSpace(c.Developer),
		Website:     strings.TrimSpace(c.Website),
		Repo:        strings.TrimSpace(c.Repo),
		PortMap:     strings.TrimSpace(c.PortMap),
		Scheme:      strings.TrimSpace(c.Scheme),
		Index:       strings.TrimSpace(c.Index),
		StoreAppID:  strings.TrimSpace(c.StoreAppID),
		Tips:        loc(c.Tips),
		Compose:     string(slim),
	}
	for _, s := range c.Screenshot {
		if s = strings.TrimSpace(s); s != "" && len(app.Screenshots) < 3 {
			app.Screenshots = append(app.Screenshots, s)
		}
	}
	for _, a := range c.Architectures {
		if a = strings.TrimSpace(a); a != "" {
			app.Architectures = append(app.Architectures, a)
		}
	}
	// The id has to be a DNS label: prefer the compose project name, then the directory name.
	if n, _ := doc["name"].(string); addons.SanitizeID(n) != "" && len(addons.SanitizeID(n)) >= 2 {
		app.ID = addons.SanitizeID(n)
	} else {
		app.ID = addons.SanitizeID(dirName)
	}
	if app.ID == "" || len(app.ID) < 2 {
		return addons.StoreApp{}, false
	}
	if strings.TrimSpace(app.Title.EN) == "" {
		app.Title = addons.Loc{EN: strings.ReplaceAll(dirName, "_", " ")}
	}
	return app, true
}

// loc normalises the language map CasaOS ships into the en/it pair Yubeos keeps.
func loc(m map[string]any) addons.Loc {
	get := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	return addons.Loc{EN: get("en_US", "en_GB", "en"), IT: get("it_IT", "it")}
}

func clip(m map[string]any, n int) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if s, ok := v.(string); ok {
			s = strings.TrimSpace(s)
			if len(s) > n {
				cut := s[:n]
				if i := strings.LastIndexByte(cut, ' '); i > n/2 {
					cut = cut[:i]
				}
				s = strings.TrimSpace(cut) + "…"
			}
			out[k] = s
			continue
		}
		out[k] = v
	}
	return out
}

var _ = path.Join
