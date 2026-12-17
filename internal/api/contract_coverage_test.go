package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"
)

// A-I17: the OpenAPI document is checked against live responses for the whole API test suite, not only one fixture.
// TestMain wraps every handler New() builds with a contract checker; a response that misses a required field or uses
// the wrong type panics (and fails the run) even when the test that triggered it is not a contract test. After the run
// it prints how many documented 2xx JSON operations were validated and fails when one is neither covered by a test
// nor listed in contractAllowlist with a reason.

var (
	contractMu       sync.Mutex
	contractChecked  = map[string]int{}
	contractProblems []string
	contractSpec     *openAPI
)

// contractAllowlist names documented 2xx JSON responses that no test exercises yet. Every entry carries the reason;
// a route leaves the list when a fixture covers it. Covered responses must be at least documented minus this list.
var contractAllowlist = map[string]string{
	// Account and access management: the suite drives these handlers with fixtures that do not return a 2xx JSON body.
	"GET /access 200":             "no seeded access-rule fixture answers a 2xx JSON list yet",
	"GET /users 200":              "no seeded account fixture answers a 2xx JSON list yet",
	"PATCH /users/{username} 200": "no seeded account fixture answers a 2xx JSON body yet",
	"POST /access/groups 201":     "the access-group fixture does not return the created group",
	"POST /users 201":             "the account fixture does not return the created user",
	"PUT /access/rules 200":       "the access-rule fixture does not return the saved rules",
	// Storage datasets and snapshots need a ZFS-capable backend (VM lab).
	"GET /storage/policies 200":            "needs the ZFS snapshot-policy fixture (VM lab)",
	"PATCH /storage/datasets 200":          "needs the ZFS dataset provider (VM lab)",
	"POST /storage/datasets 201":           "needs the ZFS dataset provider (VM lab)",
	"POST /storage/datasets/rename 200":    "needs the ZFS dataset provider (VM lab)",
	"POST /storage/snapshots/rollback 200": "needs the ZFS snapshot provider (VM lab)",
	// Virtual machines need KVM/libvirt (VM lab).
	"GET /vms 200":                 "needs the libvirt provider (VM lab)",
	"GET /vms/host 200":            "needs the libvirt host probe (VM lab)",
	"POST /vms 201":                "needs the libvirt provider (VM lab)",
	"POST /vms/{name}/action 202":  "needs a created VM (VM lab)",
	"POST /vms/{name}/console 201": "needs a created VM (VM lab)",
	// Sessions that need a host resource or a dedicated fixture.
	"GET /terminal/recordings 200":  "needs a terminal manager with recorded sessions",
	"GET /terminal/sessions 200":    "needs a live PTY (terminal tests use the WebSocket path)",
	"POST /terminal/sessions 201":   "needs a live PTY host",
	"GET /shares 200":               "the sharing fixture does not list shares through the API",
	"PUT /shares/{id} 200":          "the sharing fixture does not update a stored share",
	"POST /backups 202":             "needs the backup scheduler fixture",
	"POST /jobs/{id}/cancel 200":    "needs a queued job owned by the registry",
	"GET /addons/catalog 200":       "needs the catalogue HTTP fixture",
	"GET /addons/{id}/manifest 200": "needs the catalogue HTTP fixture",
	"GET /auth/tokens 200":          "needs an interactive step-up session fixture",
	"POST /auth/tokens 201":         "needs an interactive step-up session fixture",
}

func TestMain(m *testing.M) {
	if spec := loadOpenAPINoFail(); spec != nil {
		contractSpec = spec
		testContractHook = func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tmpl, op := contractSpec.operation(r.Method, r.URL.Path)
				if op == nil || strings.HasPrefix(r.URL.Path, "/ws/") {
					next.ServeHTTP(w, r)
					return
				}
				rec := &contractWriter{ResponseWriter: w, status: http.StatusOK}
				next.ServeHTTP(rec, r)
				if rec.Header().Get("Content-Encoding") != "" {
					return
				}
				media, _, _ := strings.Cut(rec.Header().Get("Content-Type"), ";")
				media = strings.TrimSpace(media)
				if media != "application/json" && media != "application/problem+json" {
					return
				}
				schema, code := contractSpec.responseSchema(op, rec.status)
				if schema == nil {
					return
				}
				var body any
				if err := json.Unmarshal(rec.body.Bytes(), &body); err != nil {
					contractMu.Lock()
					contractProblems = append(contractProblems, fmt.Sprintf("%s %s answered invalid JSON: %v", r.Method, r.URL.Path, err))
					contractMu.Unlock()
					return
				}
				var errs []string
				contractSpec.validate("$", body, schema, &errs)
				if len(errs) > 0 {
					contractMu.Lock()
					contractProblems = append(contractProblems, fmt.Sprintf("%s %s (%d, schema %s): %s", r.Method, r.URL.Path, rec.status, code, strings.Join(errs, "; ")))
					contractMu.Unlock()
					return
				}
				contractMu.Lock()
				contractChecked[r.Method+" "+tmpl+" "+code]++
				contractMu.Unlock()
			})
		}
	}
	code := m.Run()
	if contractSpec != nil && code == 0 && !reportContractCoverage() {
		code = 1
	}
	os.Exit(code)
}

func loadOpenAPINoFail() *openAPI {
	raw, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		return nil
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	return &openAPI{doc: doc}
}

// documentedJSONOperations lists "METHOD path status" for every 2xx response that declares a JSON schema.
func documentedJSONOperations(spec *openAPI) map[string]bool {
	out := map[string]bool{}
	paths, _ := asMap(spec.doc["paths"])
	for tmpl, item := range paths {
		im, _ := asMap(item)
		for _, method := range []string{"get", "post", "put", "patch", "delete"} {
			op, ok := asMap(im[method])
			if !ok {
				continue
			}
			responses, _ := asMap(op["responses"])
			for code, rawResp := range responses {
				if !strings.HasPrefix(code, "2") {
					continue
				}
				resp, _ := asMap(rawResp)
				content, _ := asMap(resp["content"])
				if _, ok := asMap(content["application/json"]); ok {
					out[strings.ToUpper(method)+" "+tmpl+" "+code] = true
				}
			}
		}
	}
	return out
}

func reportContractCoverage() bool {
	docs := documentedJSONOperations(contractSpec)
	contractMu.Lock()
	checked := make(map[string]int, len(contractChecked))
	for k, v := range contractChecked {
		checked[k] = v
	}
	problems := append([]string(nil), contractProblems...)
	contractMu.Unlock()
	if len(problems) > 0 {
		sort.Strings(problems)
		unique := problems[:0]
		for i, p := range problems {
			if i == 0 || p != problems[i-1] {
				unique = append(unique, p)
			}
		}
		fmt.Printf("contract: %d responses do not match api/openapi.yaml:\n  %s\n", len(unique), strings.Join(unique, "\n  "))
		return false
	}

	covered := 0
	var missing []string
	for op := range docs {
		if checked[op] > 0 {
			covered++
			continue
		}
		if _, ok := contractAllowlist[op]; ok {
			continue
		}
		missing = append(missing, op)
	}
	allowlisted := 0
	for op := range contractAllowlist {
		if docs[op] {
			allowlisted++
		}
	}
	fmt.Printf("contract: %d/%d documented JSON 2xx operations validated, %d allowlisted\n", covered, len(docs), allowlisted)
	if len(missing) > 0 {
		sort.Strings(missing)
		fmt.Printf("contract: %d operations are neither tested nor allowlisted:\n  %s\n", len(missing), strings.Join(missing, "\n  "))
		return false
	}
	if covered+allowlisted < len(docs) {
		fmt.Printf("contract: coverage below documented minus allowlist (%d+%d < %d)\n", covered, allowlisted, len(docs))
		return false
	}
	return true
}
