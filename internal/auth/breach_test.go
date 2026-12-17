package auth

import (
	"context"
	"crypto/sha1" // #nosec G505 -- the test computes the SHA-1 prefix the HIBP API expects
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHIBPChecksOnlyTheHashPrefix(t *testing.T) {
	const password = "correct horse battery staple"
	sum := sha1.Sum([]byte(password))
	hexSum := strings.ToUpper(hex.EncodeToString(sum[:]))
	wantPrefix, wantSuffix := hexSum[:5], hexSum[5:]

	var gotPath, gotPadding string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotPadding = r.Header.Get("Add-Padding")
		_, _ = io.WriteString(w, "0018A45C4D1BU6H567IJ7563IMOS1IMLI7:3\r\n"+wantSuffix+":12\r\n")
	}))
	defer srv.Close()
	client := &HIBP{Client: srv.Client(), BaseURL: srv.URL}
	bad, err := client.Breached(context.Background(), password)
	if err != nil || !bad {
		t.Fatalf("breached = %v, %v", bad, err)
	}
	if gotPath != "/range/"+wantPrefix {
		t.Fatalf("prefix request = %q, want /range/%s", gotPath, wantPrefix)
	}
	if gotPadding != "true" {
		t.Fatalf("Add-Padding = %q", gotPadding)
	}
	// The full password and the full hash never go over the wire: the request path is five hex digits only.
	if strings.Contains(gotPath, wantSuffix) || strings.Contains(gotPath, password) {
		t.Fatalf("the request leaked more than the prefix: %q", gotPath)
	}

	// A response with only padding lines means the password is not in the corpus.
	clean := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "0000000000000000000000000000000000:0\r\n")
	}))
	defer clean.Close()
	ok, err := (&HIBP{Client: clean.Client(), BaseURL: clean.URL}).Breached(context.Background(), password)
	if err != nil || ok {
		t.Fatalf("clean = %v, %v", ok, err)
	}
}

type errReadCloser struct{}

func (errReadCloser) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (errReadCloser) Close() error             { return nil }

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("network down")
}

func TestHIBPEdgeCases(t *testing.T) {
	ctx := context.Background()
	// Empty password never leaves the process.
	if bad, err := (&HIBP{BaseURL: "http://127.0.0.1:1"}).Breached(ctx, ""); bad || err != nil {
		t.Fatalf("empty = %v, %v", bad, err)
	}
	// An invalid base URL fails while building the request.
	if _, err := (&HIBP{BaseURL: "http://bad host"}).Breached(ctx, "x"); err == nil {
		t.Fatal("expected an error for an invalid base URL")
	}
	// A transport failure is returned to the caller (the service then fails open).
	if _, err := (&HIBP{Client: &http.Client{Transport: failingTransport{}}}).Breached(ctx, "x"); err == nil {
		t.Fatal("expected an error for a transport failure")
	}
	// A body that fails mid-read is an error too.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: errReadCloser{}, Header: make(http.Header), Request: req}, nil
	})}
	if _, err := (&HIBP{Client: client, BaseURL: srv.URL}).Breached(ctx, "x"); err == nil {
		t.Fatal("expected an error for a failing body")
	}

	// Blank lines, lines without a colon and zero counts are ignored; a later matching suffix wins.
	sum := sha1.Sum([]byte("edge"))
	hexSum := strings.ToUpper(hex.EncodeToString(sum[:]))
	wantSuffix := hexSum[5:]
	body := "\n\nmalformed\r\n" + wantSuffix + ":0\r\n  " + strings.ToLower(wantSuffix) + " : 7 \r\n"
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer srv2.Close()
	// A nil Client uses the default HTTP client, and a trailing slash on BaseURL is trimmed.
	bad, err := (&HIBP{BaseURL: srv2.URL + "/"}).Breached(ctx, "edge")
	if err != nil || !bad {
		t.Fatalf("edge response = %v, %v", bad, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHIBPErrorsOnBadStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	if _, err := (&HIBP{Client: srv.Client(), BaseURL: srv.URL}).Breached(context.Background(), "x"); err == nil {
		t.Fatal("expected an error on 503")
	}
}

type fakeBreach bool

func (f fakeBreach) Breached(context.Context, string) (bool, error) { return bool(f), nil }

type errBreach struct{}

func (errBreach) Breached(context.Context, string) (bool, error) { return false, errors.New("offline") }

func TestServiceBreachCheck(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := &Service{breach: fakeBreach(true), log: log}
	if err := svc.CheckNewPassword(ctx, "hunter2correct"); !errors.Is(err, ErrBreachedPassword) {
		t.Fatalf("breached password = %v, want ErrBreachedPassword", err)
	}
	svc.breach = fakeBreach(false)
	if err := svc.CheckNewPassword(ctx, "a unique long phrase"); err != nil {
		t.Fatalf("clean password = %v", err)
	}
	// A lookup failure allows the password: an offline NAS must not lock users out.
	svc.breach = errBreach{}
	if err := svc.CheckNewPassword(ctx, "a unique long phrase"); err != nil {
		t.Fatalf("offline lookup = %v", err)
	}
	// Off by default.
	var off Service
	if err := off.CheckNewPassword(ctx, "anything"); err != nil {
		t.Fatalf("disabled check = %v", err)
	}
	var nilSvc *Service
	if err := nilSvc.CheckNewPassword(ctx, "anything"); err != nil {
		t.Fatalf("nil service = %v", err)
	}
}
