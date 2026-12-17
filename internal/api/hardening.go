package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/serpis172/Yubeos/internal/problem"
)

// API hardening (docs/API.md §1, docs/ROADMAP.md A-M18).
//
// Idempotency-Key: a retryable POST that carries an `Idempotency-Key` header is executed once. The daemon keeps the
// first response (status, content type, body) under a fingerprint of actor + method + URL + key for 24 hours and
// replays it on a retry; the same key with a different body answers 409 instead of silently doing something else.
//
// ETag / If-Match: the three mutable JSON resources that have a GET representation (preferences, notification
// settings, SMTP settings) answer with a strong ETag; a PUT that sends `If-Match` is compared with the current
// representation and refused with 412 when the resource changed since it was read, so a stale page cannot overwrite
// a newer value. The file save path keeps its own ETag implementation.

const (
	idempotencyTTL     = 24 * time.Hour
	idempotencyMax     = 1024
	idempotencyMaxBody = 1 << 20
)

type idemEntry struct {
	fingerprint string
	status      int
	contentType string
	body        []byte
	expires     time.Time
}

type idempotencyStore struct {
	mu      sync.Mutex
	entries map[string]*idemEntry
	locks   map[string]*sync.Mutex
	now     func() time.Time
}

func newIdempotencyStore() *idempotencyStore {
	return &idempotencyStore{entries: map[string]*idemEntry{}, locks: map[string]*sync.Mutex{}, now: time.Now}
}

// bufferedResponse forwards to the real writer while keeping a copy of the status, body and content type.
type bufferedResponse struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (b *bufferedResponse) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
	b.ResponseWriter.WriteHeader(code)
}

func (b *bufferedResponse) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	b.body.Write(p)
	return b.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the real writer.
func (b *bufferedResponse) Unwrap() http.ResponseWriter { return b.ResponseWriter }

func fingerprint(parts ...[]byte) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write(p)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// clientScope ties a key to the caller so one user cannot replay (or poison) another user's key.
func clientScope(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); auth != "" {
		return "bearer:" + fingerprint([]byte(auth))
	}
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		return "session:" + fingerprint([]byte(c.Value))
	}
	return "remote:" + r.RemoteAddr
}

func (s *idempotencyStore) keyLock(key string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	lk := s.locks[key]
	if lk == nil {
		lk = &sync.Mutex{}
		s.locks[key] = lk
	}
	return lk
}

func (s *idempotencyStore) lookup(key, fp string) (*idemEntry, bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok || !s.now().Before(e.expires) {
		delete(s.entries, key)
		return nil, false, false
	}
	if e.fingerprint != fp {
		return nil, true, true // exists but belongs to another request body
	}
	return e, true, false
}

func replayIdempotent(w http.ResponseWriter, e *idemEntry) {
	w.Header().Set("Content-Type", e.contentType)
	w.Header().Set("Idempotency-Replayed", "true")
	w.WriteHeader(e.status)
	_, _ = w.Write(e.body)
}

func (s *idempotencyStore) record(key, fp string, status int, contentType string, body []byte) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= idempotencyMax {
		for k, e := range s.entries {
			if !now.Before(e.expires) {
				delete(s.entries, k)
			}
		}
	}
	s.entries[key] = &idemEntry{fingerprint: fp, status: status, contentType: contentType, body: append([]byte(nil), body...), expires: now.Add(idempotencyTTL)}
}

// middleware applies Idempotency-Key to retryable POST actions under /api/v1 (authentication routes are excluded:
// login is already protected by the lockout and 2FA challenge flow).
func (s *idempotencyStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" || r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/api/v1/") || strings.HasPrefix(r.URL.Path, "/api/v1/auth/") {
			next.ServeHTTP(w, r)
			return
		}
		if len(key) < 8 || len(key) > 128 {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid Idempotency-Key",
				"the key must be 8 to 128 characters")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, idempotencyMaxBody+1))
		if err != nil {
			problem.Write(w, r, http.StatusBadRequest, "invalid-json", "Could not read the request body", "")
			return
		}
		if len(body) > idempotencyMaxBody {
			problem.Write(w, r, http.StatusRequestEntityTooLarge, "payload-too-large", "The request body is too large", "")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		fp := fingerprint([]byte(r.Method), []byte(r.URL.RequestURI()), body)
		scope := clientScope(r) + "|" + r.Method + " " + r.URL.RequestURI() + "|" + key

		if e, exists, conflict := s.lookup(scope, fp); exists {
			if conflict {
				problem.Write(w, r, http.StatusConflict, "idempotency-conflict", "Idempotency-Key reused with a different request",
					"use a new key for a different request")
				return
			}
			replayIdempotent(w, e)
			return
		}

		// Serialize concurrent retries with the same key: the second waits and then replays the first result.
		lk := s.keyLock(scope)
		lk.Lock()
		defer lk.Unlock()
		if e, exists, conflict := s.lookup(scope, fp); exists {
			if conflict {
				problem.Write(w, r, http.StatusConflict, "idempotency-conflict", "Idempotency-Key reused with a different request",
					"use a new key for a different request")
				return
			}
			replayIdempotent(w, e)
			return
		}

		rec := &bufferedResponse{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		// Server errors are not cached: the client may retry the same key once the cause is gone.
		if rec.status < 500 {
			s.record(scope, fp, rec.status, w.Header().Get("Content-Type"), rec.body.Bytes())
		}
	})
}

// etagResources are the mutable JSON resources whose GET representation carries an ETag.
var etagResources = map[string]bool{
	"/api/v1/me/preferences":         true,
	"/api/v1/settings/notifications": true,
	"/api/v1/settings/smtp":          true,
}

func responseETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func etagMatches(header, current string) bool {
	for _, part := range strings.Split(header, ",") {
		tag := strings.TrimSpace(part)
		tag = strings.TrimPrefix(tag, "W/")
		if tag == "*" || tag == current {
			return true
		}
	}
	return false
}

type etagBuffer struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (b *etagBuffer) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}

func (b *etagBuffer) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}

func (b *etagBuffer) Unwrap() http.ResponseWriter { return b.ResponseWriter }

// currentETag runs a side-effect-free GET of the same resource and returns its ETag.
func currentETag(r *http.Request, next http.Handler) (string, bool) {
	req := r.Clone(r.Context())
	req.Method = http.MethodGet
	req.Body = http.NoBody
	req.ContentLength = 0
	req.Header.Del("Content-Type")
	req.Header.Del("If-Match")
	rec := &etagBuffer{ResponseWriter: newDiscardWriter(r)}
	next.ServeHTTP(rec, req)
	if rec.status < 200 || rec.status >= 300 {
		return "", false
	}
	return responseETag(rec.body.Bytes()), true
}

// discardWriter is the sink for the internal GET: headers are irrelevant, only the body and status are read.
type discardWriter struct {
	h http.Header
}

func newDiscardWriter(r *http.Request) http.ResponseWriter {
	return &discardWriter{h: http.Header{}}
}

func (d *discardWriter) Header() http.Header       { return d.h }
func (d *discardWriter) Write([]byte) (int, error) { return 0, nil }
func (d *discardWriter) WriteHeader(int)           {}

// forwardETag writes a buffered response back and adds the ETag of its JSON body when there is one.
func forwardETag(w http.ResponseWriter, rec *etagBuffer) {
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	if status >= 200 && status < 300 && strings.Contains(w.Header().Get("Content-Type"), "json") && rec.body.Len() > 0 {
		w.Header().Set("ETag", responseETag(rec.body.Bytes()))
	}
	w.WriteHeader(status)
	if rec.body.Len() > 0 {
		_, _ = w.Write(rec.body.Bytes())
	}
}

// etagMiddleware adds ETags to the GETs of the mutable JSON resources and enforces If-Match on their writes.
func etagMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !etagResources[r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			rec := &etagBuffer{ResponseWriter: w}
			next.ServeHTTP(rec, r)
			forwardETag(w, rec)
		case http.MethodPut, http.MethodPatch, http.MethodDelete:
			if ifMatch := strings.TrimSpace(r.Header.Get("If-Match")); ifMatch != "" && ifMatch != "*" {
				current, ok := currentETag(r, next)
				if !ok {
					problem.Write(w, r, http.StatusPreconditionFailed, "precondition-failed",
						"The resource has no current representation to compare with", "")
					return
				}
				if !etagMatches(ifMatch, current) {
					problem.Write(w, r, http.StatusPreconditionFailed, "precondition-failed",
						"The resource changed since it was read", "reload the resource and retry with the new ETag")
					return
				}
			}
			rec := &etagBuffer{ResponseWriter: w}
			next.ServeHTTP(rec, r)
			forwardETag(w, rec)
		default:
			next.ServeHTTP(w, r)
		}
	})
}
