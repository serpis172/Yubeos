package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/serpis172/Yubeos/internal/audit"
	"github.com/serpis172/Yubeos/internal/clock"
	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/health"
	"github.com/serpis172/Yubeos/internal/jobs"
	"github.com/serpis172/Yubeos/internal/journal"
)

// Contract tests (docs/ROADMAP.md A-21, A-M10). The OpenAPI document in api/openapi.yaml is the contract the web client
// is generated from, but until now nothing checked that a handler still answers with the shape the document describes.
// contractCheck wraps the real router in a test and validates every JSON body it sees against the response schema of
// that method and path. A handler that drops a required field, renames a property or changes a type fails the suite
// instead of breaking the browser.
//
// It runs in the same suite as the handler tests, with the real middleware chain (auth, CSRF, gzip, headers) and the
// demo/provider fixtures those tests already use.

type openAPI struct {
	doc map[string]any
}

type contractWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *contractWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *contractWriter) Write(b []byte) (int, error) {
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController (and handlers that need Flush or Hijack) reach the real writer.
func (w *contractWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func loadOpenAPI(t *testing.T) *openAPI {
	t.Helper()
	raw, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatalf("read api/openapi.yaml: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse api/openapi.yaml: %v", err)
	}
	if doc["openapi"] == nil {
		t.Fatal("api/openapi.yaml: no openapi version")
	}
	return &openAPI{doc: doc}
}

// pointer resolves a local JSON pointer ("#/components/schemas/Me"). External references are not used by this spec.
func (o *openAPI) pointer(ref string) (any, bool) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, false
	}
	var cur any = o.doc
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[part]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// apiPrefix is the server base path of the document (`servers[0].url`): the paths inside it are relative to it.
const apiPrefix = "/api/v1"

// operation finds the path item and the operation for a request. The document describes paths relative to the server
// base path (so "/system/info", served at "/api/v1/system/info"), and matches templates such as "/jobs/{id}".
func (o *openAPI) operation(method, path string) (string, map[string]any) {
	if tmpl, op := o.operationIn(method, path); op != nil {
		return tmpl, op
	}
	if trimmed := strings.TrimPrefix(path, apiPrefix); trimmed != path {
		return o.operationIn(method, trimmed)
	}
	return "", nil
}

func (o *openAPI) operationIn(method, path string) (string, map[string]any) {
	paths, ok := asMap(o.doc["paths"])
	if !ok {
		return "", nil
	}
	names := make([]string, 0, len(paths))
	for p := range paths {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, tmpl := range names {
		if !pathMatches(tmpl, path) {
			continue
		}
		item, _ := asMap(paths[tmpl])
		op, _ := asMap(item[strings.ToLower(method)])
		if op != nil {
			return tmpl, op
		}
	}
	return "", nil
}

func pathMatches(tmpl, path string) bool {
	if !strings.Contains(tmpl, "{") {
		return tmpl == path
	}
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, loc := range regexp.MustCompile(`\{[^}]+\}`).FindAllStringIndex(tmpl, -1) {
		b.WriteString(regexp.QuoteMeta(tmpl[last:loc[0]]))
		b.WriteString(`[^/]+`)
		last = loc[1]
	}
	b.WriteString(regexp.QuoteMeta(tmpl[last:]))
	b.WriteString("$")
	return regexp.MustCompile(b.String()).MatchString(path)
}

// responseSchema returns the JSON schema the document declares for a status code: the exact code first, then the
// "4XX"/"5XX" family, then "default".
func (o *openAPI) responseSchema(op map[string]any, status int) (map[string]any, string) {
	responses, ok := asMap(op["responses"])
	if !ok {
		return nil, ""
	}
	keys := []string{strconv.Itoa(status), strconv.Itoa(status/100) + "XX", "default"}
	for _, k := range keys {
		resp, ok := asMap(responses[k])
		if !ok {
			continue
		}
		content, ok := asMap(resp["content"])
		if !ok {
			return nil, ""
		}
		for _, media := range []string{"application/json", "application/problem+json"} {
			if c, ok := asMap(content[media]); ok {
				if schema, ok := asMap(c["schema"]); ok {
					return schema, k
				}
			}
		}
	}
	return nil, ""
}

// validate checks a decoded JSON value against one schema of the document. It implements the subset the contract uses
// — $ref, type (string or list), required, properties, items, additionalProperties: false, enum, oneOf/anyOf/allOf —
// and ignores the annotations (description, format, example) that do not change the shape.
func (o *openAPI) validate(where string, v any, schema map[string]any, errs *[]string) {
	add := func(format string, args ...any) { *errs = append(*errs, where+": "+fmt.Sprintf(format, args...)) }

	if ref, ok := schema["$ref"].(string); ok {
		target, ok := o.pointer(ref)
		if !ok {
			add("unresolved $ref %s", ref)
			return
		}
		if m, ok := asMap(target); ok {
			o.validate(where, v, m, errs)
		}
		return
	}
	if v == nil {
		if nullable, _ := schema["nullable"].(bool); !nullable {
			if _, hasType := schema["type"]; hasType {
				add("null is not allowed")
			}
		}
		return
	}
	if subs, ok := schema["allOf"].([]any); ok {
		for _, s := range subs {
			if m, ok := asMap(s); ok {
				o.validate(where, v, m, errs)
			}
		}
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		subs, ok := schema[key].([]any)
		if !ok {
			continue
		}
		matched := 0
		for _, s := range subs {
			m, ok := asMap(s)
			if !ok {
				continue
			}
			var inner []string
			o.validate(where, v, m, &inner)
			if len(inner) == 0 {
				matched++
			}
		}
		if matched == 0 {
			add("%s: matches none of %d alternatives", key, len(subs))
		}
		return
	}
	if want, ok := schema["type"]; ok {
		allowed := []string{}
		switch t := want.(type) {
		case string:
			allowed = append(allowed, t)
		case []any:
			for _, x := range t {
				if s, ok := x.(string); ok {
					allowed = append(allowed, s)
				}
			}
		}
		if len(allowed) > 0 && !matchesType(allowed, v) {
			add("type is %T, want %s", v, strings.Join(allowed, "|"))
			return
		}
	}
	if enum, ok := schema["enum"].([]any); ok {
		found := false
		for _, want := range enum {
			if jsonEqual(want, v) {
				found = true
				break
			}
		}
		if !found {
			add("value %v is not one of %v", v, enum)
		}
	}
	switch got := v.(type) {
	case map[string]any:
		props, _ := asMap(schema["properties"])
		if req, ok := schema["required"].([]any); ok {
			for _, r := range req {
				name, _ := r.(string)
				if _, present := got[name]; !present {
					add("required property %q is missing", name)
				}
			}
		}
		for name, val := range got {
			if sub, ok := asMap(props[name]); ok {
				o.validate(where+"."+name, val, sub, errs)
				continue
			}
			if ap, ok := schema["additionalProperties"].(bool); ok && !ap {
				add("unexpected property %q", name)
			}
		}
	case []any:
		items, ok := asMap(schema["items"])
		if !ok {
			return
		}
		for i, val := range got {
			o.validate(fmt.Sprintf("%s[%d]", where, i), val, items, errs)
		}
	}
}

func matchesType(allowed []string, v any) bool {
	for _, want := range allowed {
		switch want {
		case "object":
			if _, ok := v.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := v.([]any); ok {
				return true
			}
		case "string":
			if _, ok := v.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := v.(bool); ok {
				return true
			}
		case "integer":
			if f, ok := v.(float64); ok && f == math.Trunc(f) {
				return true
			}
		case "number":
			if _, ok := v.(float64); ok {
				return true
			}
		case "null":
			if v == nil {
				return true
			}
		}
	}
	return false
}

func jsonEqual(want, got any) bool {
	a, err := json.Marshal(want)
	if err != nil {
		return false
	}
	b, err := json.Marshal(got)
	if err != nil {
		return false
	}
	return bytes.Equal(a, b)
}

// contractCheck records what it validated and every violation it saw, so one test can check a run of requests and
// report the failing method and path at the end.
type contractCheck struct {
	spec     *openAPI
	checked  map[string]int
	problems []string
}

func (c *contractCheck) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &contractWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		tmpl, op := c.spec.operation(r.Method, r.URL.Path)
		media, _, _ := strings.Cut(rec.Header().Get("Content-Type"), ";")
		media = strings.TrimSpace(media)
		if op == nil || (media != "application/json" && media != "application/problem+json") {
			return
		}
		schema, code := c.spec.responseSchema(op, rec.status)
		if schema == nil {
			return
		}
		var body any
		if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
			c.problems = append(c.problems, fmt.Sprintf("%s %s: response is not JSON: %v", r.Method, r.URL.Path, err))
			return
		}
		var errs []string
		c.spec.validate("$", body, schema, &errs)
		if len(errs) > 0 {
			c.problems = append(c.problems, fmt.Sprintf("%s %s (%d, schema %s): %s", r.Method, r.URL.Path, rec.status, code, strings.Join(errs, "; ")))
			return
		}
		if c.checked == nil {
			c.checked = map[string]int{}
		}
		c.checked[r.Method+" "+tmpl+" "+code]++
	})
}

// TestResponsesMatchOpenAPIContracts drives the real router with a signed-in session and validates every JSON body
// against api/openapi.yaml. It is the enforcement of A-M10/A-I17: the document is no longer descriptive only. The
// full-suite hook in TestMain validates the responses of every handler fixture too, so this case focuses on the
// routes that need the richer fixture (alerts, audit, SMTP settings, jobs).
func TestResponsesMatchOpenAPIContracts(t *testing.T) {
	qlog := quietLogger()
	ctx := context.Background()
	cdb, err := db.Open(ctx, filepath.Join(t.TempDir(), "contract.db"), db.Migrations(), qlog)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cdb.Close() })
	clk := clock.NewFake(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))
	al := audit.New(cdb, clk, qlog)
	if err := al.Append(ctx, audit.Entry{Actor: "contract", Role: "admin", Action: "contract.seed", Result: audit.OK}); err != nil {
		t.Fatal(err)
	}
	jobSvc := &jobs.Service{DB: cdb.DB, Log: qlog}
	if _, err := cdb.Exec(`INSERT INTO jobs(id,kind,actor,state,progress,created_at,finished_at) VALUES('job_contract','contract.seed','alice','succeeded',1,1,2)`); err != nil {
		t.Fatal(err)
	}
	alerts := &health.Service{Store: &health.SQLStore{SQL: cdb.DB}, Settings: health.SQLSettings{SQL: cdb.DB},
		SMTP: health.SQLSMTP{SQL: cdb.DB}, Log: qlog}
	collect := func(context.Context) ([]health.Observation, error) {
		return []health.Observation{{Kind: "pool", Subject: "tank", Health: "DEGRADED", CapacityPct: 97}}, nil
	}
	f := newFlow(t, "none", nil, func(o *Options) {
		o.Audit = al
		o.Jobs = jobSvc
		o.Alerts = alerts
		o.AlertsCollect = collect
		o.Logs = journal.Demo{}
	})
	f.enrol("alice", flowPW)
	w, m := f.login("alice", flowPW)
	if w.Code != http.StatusOK {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	ck := cookieOf(w).Value

	check := &contractCheck{spec: loadOpenAPI(t)}
	f.h = check.middleware(f.h)

	requests := []struct {
		method, target string
		opts           []reqOpt
	}{
		{"GET", "/healthz", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/system/info", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/auth/me", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/auth/factors", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/auth/devices", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/security/remote-status", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/me/preferences", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/metrics/catalog", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/metrics/snapshot", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/metrics/history?series=cpu.*&range=5m", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/alerts", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/audit?limit=5", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/settings/notifications", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/settings/smtp", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/addons", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/jobs", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/jobs/job_contract", []reqOpt{withCookie(ck)}},
		{"GET", "/api/v1/jobs/missing", []reqOpt{withCookie(ck)}},
		{"POST", "/api/v1/alerts/check", []reqOpt{withCookie(ck), withCSRF(m.CSRF)}},
		{"GET", "/api/v1/nope", []reqOpt{withCookie(ck)}},
	}
	for _, q := range requests {
		f.do(q.method, q.target, nil, q.opts...)
	}

	if len(check.problems) > 0 {
		sort.Strings(check.problems)
		t.Fatalf("responses do not match api/openapi.yaml:\n%s", strings.Join(check.problems, "\n"))
	}
	// A silent pass is worse than a failure: the document must have covered what we called. Every 2xx JSON answer of
	// this fixture must be validated (18 of the 20 targets; the two 404 problems are checked by their handler tests).
	if len(check.checked) < 18 {
		t.Fatalf("only %d responses were validated against the contract (want >= 18): %v", len(check.checked), check.checked)
	}
	for _, want := range []string{"GET /system/info 200", "GET /auth/me 200", "GET /metrics/snapshot 200", "GET /alerts 200",
		"GET /audit 200", "GET /settings/notifications 200", "GET /settings/smtp 200", "GET /jobs 200", "GET /jobs/{id} 200",
		"POST /alerts/check 200"} {
		if check.checked[want] == 0 {
			t.Errorf("%s was never validated: %v", want, check.checked)
		}
	}
}

// TestContractRejectsAnIncompleteBody proves the check has teeth: the same schema accepts a complete body and rejects
// the same body with one required field removed. Without this, a broken validator could pass everything.
func TestContractRejectsAnIncompleteBody(t *testing.T) {
	spec := loadOpenAPI(t)
	schema, ok := spec.pointer("#/components/schemas/SystemInfo")
	if !ok {
		t.Fatal("components/schemas/SystemInfo is missing from api/openapi.yaml")
	}
	m, _ := asMap(schema)

	full := map[string]any{"hostname": "nas", "version": "1.0.0", "demoMode": false, "capabilities": map[string]any{}}
	var errs []string
	spec.validate("$", full, m, &errs)
	if len(errs) != 0 {
		t.Fatalf("a complete SystemInfo was rejected: %v", errs)
	}

	for _, drop := range []string{"hostname", "version", "demoMode", "capabilities"} {
		broken := map[string]any{}
		for k, v := range full {
			if k != drop {
				broken[k] = v
			}
		}
		errs = nil
		spec.validate("$", broken, m, &errs)
		if len(errs) == 0 {
			t.Errorf("SystemInfo without %q was accepted", drop)
		}
	}

	// A wrong type must be caught too, not just a missing key.
	errs = nil
	spec.validate("$", map[string]any{"hostname": 42, "version": "1", "demoMode": false, "capabilities": map[string]any{}}, m, &errs)
	if len(errs) == 0 {
		t.Error("SystemInfo with a numeric hostname was accepted")
	}
}

// TestPathTemplateMatching keeps the router-matching helper honest: "/jobs/{id}" must not match "/jobs".
func TestPathTemplateMatching(t *testing.T) {
	cases := []struct {
		tmpl, path string
		want       bool
	}{
		{"/api/v1/jobs/{id}", "/api/v1/jobs/abc", true},
		{"/api/v1/jobs/{id}", "/api/v1/jobs", false},
		{"/api/v1/jobs/{id}", "/api/v1/jobs/a/b", false},
		{"/api/v1/storage/pools/{name}/export", "/api/v1/storage/pools/tank/export", true},
		{"/healthz", "/healthz", true},
		{"/healthz", "/health", false},
	}
	for _, c := range cases {
		if got := pathMatches(c.tmpl, c.path); got != c.want {
			t.Errorf("pathMatches(%q, %q) = %v, want %v", c.tmpl, c.path, got, c.want)
		}
	}
}
