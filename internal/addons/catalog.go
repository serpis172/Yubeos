package addons

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// CatalogEntry is one add-on in a catalogue index (docs/modules/addons.md §4).
type CatalogEntry struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description,omitempty"`
	Icon        string   `json:"icon,omitempty"`
	Categories  []string `json:"categories,omitempty"`
	Author      string   `json:"author,omitempty"`
	// Manifest and Compose are absolute URLs to the package files (HTTPS only in production).
	Manifest string `json:"manifest"`
	Compose  string `json:"compose"`
}

// Index is a catalogue index.json.
type Index struct {
	Version int            `json:"version"`
	Addons  []CatalogEntry `json:"addons"`
}

// ParseIndex validates a catalogue document.
func ParseIndex(data []byte) (Index, error) {
	if len(data) > 2<<20 {
		return Index{}, bad("catalogue index is larger than 2 MiB")
	}
	var in Index
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return Index{}, bad("catalogue index: %v", err)
	}
	if in.Version != 1 {
		return Index{}, bad("catalogue version must be 1")
	}
	seen := map[string]bool{}
	out := Index{Version: 1, Addons: []CatalogEntry{}}
	for _, e := range in.Addons {
		if !addonID.MatchString(e.ID) || seen[e.ID] {
			return Index{}, bad("catalogue contains an invalid or duplicate id %q", e.ID)
		}
		if !fullURL.MatchString(e.Manifest) || !fullURL.MatchString(e.Compose) {
			return Index{}, bad("%s: manifest and compose must be http(s) URLs", e.ID)
		}
		if strings.TrimSpace(e.Name) == "" {
			return Index{}, bad("%s: name is required", e.ID)
		}
		seen[e.ID] = true
		out.Addons = append(out.Addons, e)
	}
	sort.Slice(out.Addons, func(i, j int) bool { return strings.ToLower(out.Addons[i].Name) < strings.ToLower(out.Addons[j].Name) })
	return out, nil
}

// CatalogClient fetches catalogue indexes with an ETag cache.
type CatalogClient struct {
	HTTP *http.Client
	DB   *sql.DB
	Now  func() time.Time
}

func (c *CatalogClient) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// Refresh fetches url (honouring a stored ETag) and caches the parsed index.
func (c *CatalogClient) Refresh(ctx context.Context, catalogID, url string) (Index, time.Time, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Index{}, time.Time{}, bad("%v", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "yubeos/addons")
	if c.DB != nil {
		var etag string
		if err := c.DB.QueryRowContext(ctx, `SELECT etag FROM addon_catalog WHERE catalog_id=?`, catalogID).Scan(&etag); err == nil && etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
	}
	res, err := c.client().Do(req)
	if err != nil {
		return Index{}, time.Time{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotModified {
		idx, at, err := c.Cached(ctx, catalogID)
		return idx, at, err
	}
	if res.StatusCode != http.StatusOK {
		return Index{}, time.Time{}, bad("%s answered %s", url, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil {
		return Index{}, time.Time{}, err
	}
	idx, err := ParseIndex(body)
	if err != nil {
		return Index{}, time.Time{}, err
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	at := now()
	if c.DB != nil {
		data, _ := json.Marshal(idx)
		_, err = c.DB.ExecContext(ctx, `INSERT INTO addon_catalog(catalog_id, url, etag, data, fetched_at) VALUES(?,?,?,?,?)
			ON CONFLICT(catalog_id) DO UPDATE SET url=excluded.url, etag=excluded.etag, data=excluded.data, fetched_at=excluded.fetched_at`,
			catalogID, url, res.Header.Get("ETag"), string(data), at.UnixMilli())
		if err != nil {
			return Index{}, time.Time{}, err
		}
	}
	return idx, at, nil
}

// Cached returns the last stored index for a catalogue.
func (c *CatalogClient) Cached(ctx context.Context, catalogID string) (Index, time.Time, error) {
	if c.DB == nil {
		return Index{}, time.Time{}, bad("no cache")
	}
	var (
		data string
		at   int64
	)
	if err := c.DB.QueryRowContext(ctx, `SELECT data, fetched_at FROM addon_catalog WHERE catalog_id=?`, catalogID).Scan(&data, &at); err != nil {
		return Index{}, time.Time{}, err
	}
	var idx Index
	if err := json.Unmarshal([]byte(data), &idx); err != nil {
		return Index{}, time.Time{}, err
	}
	return idx, time.UnixMilli(at), nil
}

// FetchManifest downloads and validates one manifest.
func (c *CatalogClient) FetchManifest(ctx context.Context, url string) (Manifest, error) {
	body, err := c.fetch(ctx, url)
	if err != nil {
		return Manifest{}, err
	}
	return ParseManifest(body)
}

// FetchFile downloads a package file (compose.yaml).
func (c *CatalogClient) FetchFile(ctx context.Context, url string) ([]byte, error) {
	return c.fetch(ctx, url)
}

func (c *CatalogClient) fetch(ctx context.Context, url string) ([]byte, error) {
	if !fullURL.MatchString(url) {
		return nil, bad("not an http(s) URL: %q", url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "yubeos/addons")
	res, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, bad("%s answered %s", url, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 256<<10))
}

// DemoIndex is the built-in catalogue used by --demo and tests.
func DemoIndex() Index {
	return Index{Version: 1, Addons: []CatalogEntry{
		{ID: "jellyfin", Name: "Jellyfin", Version: "10.10.3-1", Description: "Media server", Categories: []string{"media"},
			Manifest: "https://example.invalid/addons/jellyfin/addon.yaml", Compose: "https://example.invalid/addons/jellyfin/compose.yaml"},
		{ID: "filebrowser", Name: "File Browser", Version: "2.31.2-1", Description: "Web file manager", Categories: []string{"files"},
			Manifest: "https://example.invalid/addons/filebrowser/addon.yaml", Compose: "https://example.invalid/addons/filebrowser/compose.yaml"},
		{ID: "uptime-kuma", Name: "Uptime Kuma", Version: "1.23.15-1", Description: "Monitoring", Categories: []string{"monitoring"},
			Manifest: "https://example.invalid/addons/uptime-kuma/addon.yaml", Compose: "https://example.invalid/addons/uptime-kuma/compose.yaml"},
	}}
}

// DemoManifest returns a valid manifest for the demo catalogue entry.
func DemoManifest(id string) Manifest {
	m := Manifest{APIVersion: "yubeos.dev/v1", Kind: "Addon"}
	m.Metadata = Metadata{ID: id, Name: id, Version: "1.0.0-1", Categories: []string{"demo"}}
	m.Spec = Spec{Runtime: "compose", Compose: "compose.yaml",
		UI:      UI{Port: 8080, Path: "/", Embed: "link", Sidebar: true},
		Network: Network{Expose: "lan", Ports: []Port{{Container: 8080, Host: "auto", Proto: "tcp"}}}}
	return m
}
