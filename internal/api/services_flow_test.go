package api

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/serpis172/Yubeos/internal/files"
	"github.com/serpis172/Yubeos/internal/repopapers"
	"github.com/serpis172/Yubeos/internal/storage"
)

// serviceFlow is a signed-in-capable flow with the Disk Manager, Repo-Papers and File Explorer services wired in.
func serviceFlow(t *testing.T) (*flow, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "image.bin"), []byte{0, 1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("inside.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("zipped"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bundle.zip"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	filesSvc := files.NewSpecs([]files.Spec{{Path: root, Label: "Data"}}, false)
	st := &storage.Service{B: storage.NewMock(), Meta: &storage.MetaMem{}, Plans: storage.NewPlans()}
	rp := &repopapers.Service{Store: repopapers.NewMem(), Src: repopapers.Demo{}}
	fl := newFlow(t, "none", nil, func(o *Options) {
		o.Storage = st
		o.RepoPapers = rp
		o.Files = filesSvc
	})
	return fl, root
}

// stepUp opens the re-authentication window of a session that has no second factor (password step-up).
func (f *flow) stepUp(s sessn) {
	f.t.Helper()
	w := f.as(s, "POST", "/api/v1/auth/stepup/begin", nil)
	b := decode[struct {
		ChallengeID string `json:"challengeId"`
	}](f.t, w)
	if w.Code != 200 || b.ChallengeID == "" {
		f.t.Fatalf("stepup begin: %d %s", w.Code, w.Body)
	}
	if w := f.as(s, "POST", "/api/v1/auth/stepup", map[string]any{"challengeId": b.ChallengeID, "method": "password", "password": flowPW}); w.Code != 204 {
		f.t.Fatalf("stepup: %d %s", w.Code, w.Body)
	}
}

func TestStorageRoutes(t *testing.T) {
	f, _ := serviceFlow(t)
	f.enrol("alice", flowPW)
	f.enrol("bob", flowPW)
	alice, bob := f.mustSignIn("alice"), f.mustSignIn("bob")

	if w := f.do("GET", "/api/v1/storage/capabilities", nil, withCookie(alice.ck)); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"mock"`)) {
		t.Fatalf("capabilities: %d %s", w.Code, w.Body)
	}
	w := f.do("GET", "/api/v1/storage/disks", nil, withCookie(alice.ck))
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("ata-DEMO-OS-1")) {
		t.Fatalf("disks: %d %s", w.Code, w.Body)
	}
	// disk metadata: valid, unknown disk, invalid alias
	if w := f.as(alice, "PUT", "/api/v1/storage/disks/ata-DEMO-SPARE-5", map[string]any{"alias": "Spare", "tags": []string{"cold"}}); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("Spare")) {
		t.Fatalf("set meta: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "PUT", "/api/v1/storage/disks/nope", map[string]any{"alias": "x"}); w.Code != 404 {
		t.Fatalf("unknown disk: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "PUT", "/api/v1/storage/disks/ata-DEMO-SPARE-5", map[string]any{"alias": string(bytes.Repeat([]byte("x"), 41))}); w.Code != 422 {
		t.Fatalf("long alias: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "PUT", "/api/v1/storage/disks/ata-DEMO-SPARE-5", map[string]any{"alias": "x"}); w.Code != 403 {
		t.Fatalf("non-admin metadata: %d", w.Code)
	}

	// pools and datasets
	if w := f.do("GET", "/api/v1/storage/pools", nil, withCookie(alice.ck)); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("tank")) {
		t.Fatalf("pools: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/storage/pools/tank/datasets", nil, withCookie(alice.ck)); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("tank/media")) {
		t.Fatalf("datasets: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/storage/pools/nope/datasets", nil, withCookie(alice.ck)); w.Code != 404 {
		t.Fatalf("unknown pool: %d %s", w.Code, w.Body)
	}

	// plan: validation, non-admin, then a plan
	if w := f.as(alice, "POST", "/api/v1/storage/pools/plan", map[string]any{"name": "newpool", "layout": "mirror", "disks": []string{"ata-DEMO-SPARE-5"}}); w.Code != 422 {
		t.Fatalf("bad plan: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "POST", "/api/v1/storage/pools/plan", map[string]any{"name": "newpool", "layout": "mirror", "disks": []string{"ata-DEMO-SPARE-5", "ata-DEMO-SPARE-6"}}); w.Code != 403 {
		t.Fatalf("non-admin plan: %d", w.Code)
	}
	w = f.as(alice, "POST", "/api/v1/storage/pools/plan", map[string]any{"name": "newpool", "layout": "mirror", "disks": []string{"ata-DEMO-SPARE-5", "ata-DEMO-SPARE-6"}})
	if w.Code != 200 {
		t.Fatalf("plan: %d %s", w.Code, w.Body)
	}
	plan := decode[struct {
		ID       string `json:"id"`
		PoolName string `json:"poolName"`
	}](t, w)
	if plan.ID == "" || plan.PoolName != "newpool" {
		t.Fatalf("plan body: %s", w.Body)
	}

	// create needs a step-up, then the typed name
	if w := f.as(alice, "POST", "/api/v1/storage/pools", map[string]any{"planId": plan.ID, "name": "newpool"}); w.Code != 403 || problemType(t, w) != "step-up-required" {
		t.Fatalf("create without step-up: %d %s", w.Code, w.Body)
	}
	f.stepUp(alice)
	if w := f.as(alice, "POST", "/api/v1/storage/pools", map[string]any{"planId": plan.ID, "name": "wrong"}); w.Code != 422 {
		t.Fatalf("wrong typed name: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "POST", "/api/v1/storage/pools", map[string]any{"planId": plan.ID, "name": "newpool"}); w.Code != 201 || !bytes.Contains(w.Body.Bytes(), []byte("newpool")) {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	// the plan is single use
	if w := f.as(alice, "POST", "/api/v1/storage/pools", map[string]any{"planId": plan.ID, "name": "newpool"}); w.Code != 409 || problemType(t, w) != "plan-expired" {
		t.Fatalf("reused plan: %d %s", w.Code, w.Body)
	}

	// scrub
	if w := f.as(alice, "POST", "/api/v1/storage/pools/tank/scrub", map[string]any{"op": "start"}); w.Code != 202 {
		t.Fatalf("scrub: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "POST", "/api/v1/storage/pools/bad%20name/scrub", map[string]any{}); w.Code != 422 {
		t.Fatalf("scrub bad pool: %d %s", w.Code, w.Body)
	}

	// export and destroy need the typed name
	if w := f.as(alice, "POST", "/api/v1/storage/pools/tank/export", map[string]any{"name": "wrong"}); w.Code != 422 {
		t.Fatalf("export wrong name: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "POST", "/api/v1/storage/pools/tank/export", map[string]any{"name": "tank"}); w.Code != 202 {
		t.Fatalf("export: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "DELETE", "/api/v1/storage/pools/backup?name=wrong", nil); w.Code != 422 {
		t.Fatalf("destroy wrong name: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "DELETE", "/api/v1/storage/pools/backup?name=backup", nil); w.Code != 204 {
		t.Fatalf("destroy: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "DELETE", "/api/v1/storage/pools/backup?name=backup", nil); w.Code != 404 {
		t.Fatalf("destroy missing: %d %s", w.Code, w.Body)
	}

	// without the service every route answers 503
	bare := newFlow(t, "none", nil)
	bare.enrol("alice", flowPW)
	s := bare.mustSignIn("alice")
	for _, path := range []string{"/api/v1/storage/capabilities", "/api/v1/storage/disks", "/api/v1/storage/pools"} {
		if w := bare.do("GET", path, nil, withCookie(s.ck)); w.Code != 503 || problemType(t, w) != "storage-unavailable" {
			t.Errorf("%s without the service: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestRepoPapersRoutes(t *testing.T) {
	f, _ := serviceFlow(t)
	f.enrol("alice", flowPW)
	f.enrol("bob", flowPW)
	alice, bob := f.mustSignIn("alice"), f.mustSignIn("bob")

	for _, path := range []string{"/api/v1/repopapers/repos", "/api/v1/repopapers/papers", "/api/v1/repopapers/topics", "/api/v1/repopapers/state"} {
		if w := f.do("GET", path, nil, withCookie(bob.ck)); w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := f.do("GET", "/api/v1/repopapers/repos?window=1d", nil, withCookie(bob.ck)); w.Code != 422 {
		t.Fatalf("bad window: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/repopapers/repos?topic=no-such-topic", nil, withCookie(bob.ck)); w.Code != 404 {
		t.Fatalf("unknown topic: %d %s", w.Code, w.Body)
	}

	// topics are admin-only
	if w := f.as(bob, "POST", "/api/v1/repopapers/topics", map[string]any{"id": "rust", "name": "Rust"}); w.Code != 403 {
		t.Fatalf("non-admin topic: %d", w.Code)
	}
	if w := f.as(alice, "POST", "/api/v1/repopapers/topics", map[string]any{"id": "Bad Id", "name": "x"}); w.Code != 422 {
		t.Fatalf("bad topic id: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "POST", "/api/v1/repopapers/topics", map[string]any{"id": "rust", "name": "Rust"}); w.Code != 201 {
		t.Fatalf("create topic: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "PUT", "/api/v1/repopapers/topics/rust", map[string]any{"name": "Rust lang"}); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("Rust lang")) {
		t.Fatalf("update topic: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "DELETE", "/api/v1/repopapers/topics/rust", nil); w.Code != 204 {
		t.Fatalf("delete topic: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "DELETE", "/api/v1/repopapers/topics/rust", nil); w.Code != 404 {
		t.Fatalf("delete missing topic: %d %s", w.Code, w.Body)
	}

	// per-user state
	if w := f.as(bob, "PUT", "/api/v1/repopapers/state", map[string]any{"itemId": "repo-1", "state": "saved"}); w.Code != 204 {
		t.Fatalf("set state: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/repopapers/state", nil, withCookie(bob.ck)); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("saved")) {
		t.Fatalf("state: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "PUT", "/api/v1/repopapers/state", map[string]any{"itemId": "repo-1", "state": "bogus"}); w.Code != 422 {
		t.Fatalf("bad state: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "PUT", "/api/v1/repopapers/state", map[string]any{"itemId": "", "state": "saved"}); w.Code != 422 {
		t.Fatalf("empty item id: %d %s", w.Code, w.Body)
	}

	// sources and refresh
	if w := f.do("GET", "/api/v1/repopapers/sources", nil, withCookie(bob.ck)); w.Code != 403 {
		t.Fatalf("non-admin sources: %d", w.Code)
	}
	if w := f.do("GET", "/api/v1/repopapers/sources", nil, withCookie(alice.ck)); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("demo")) {
		t.Fatalf("sources: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "PATCH", "/api/v1/repopapers/sources", map[string]any{"name": "demo", "enabled": false}); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"enabled":false`)) {
		t.Fatalf("disable source: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "PATCH", "/api/v1/repopapers/sources", map[string]any{"name": "nope", "enabled": true}); w.Code != 422 {
		t.Fatalf("unknown source: %d %s", w.Code, w.Body)
	}
	if w := f.as(alice, "POST", "/api/v1/repopapers/refresh", nil); w.Code != 202 || !bytes.Contains(w.Body.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("refresh: %d %s", w.Code, w.Body)
	}

	// the personal library
	if w := f.do("GET", "/api/v1/repopapers/library", nil, withCookie(bob.ck)); w.Code != 200 {
		t.Fatalf("library: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "POST", "/api/v1/repopapers/library", map[string]any{"title": ""}); w.Code != 422 {
		t.Fatalf("library without a title: %d %s", w.Code, w.Body)
	}
	w := f.as(bob, "POST", "/api/v1/repopapers/library", map[string]any{"title": "A paper", "url": "https://example.com/a", "kind": "paper", "tags": []string{"ml"}})
	if w.Code != 201 {
		t.Fatalf("add library item: %d %s", w.Code, w.Body)
	}
	item := decode[struct {
		ID int64 `json:"id"`
	}](t, w)
	if w := f.as(bob, "PUT", "/api/v1/repopapers/library/abc", map[string]any{"title": "x", "url": "https://example.com/a"}); w.Code != 422 {
		t.Fatalf("bad library id: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "PUT", "/api/v1/repopapers/library/"+strconv.FormatInt(item.ID, 10), map[string]any{"title": "Renamed", "url": "https://example.com/a"}); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("Renamed")) {
		t.Fatalf("update library item: %d %s", w.Code, w.Body)
	}
	// another account cannot touch it
	if w := f.as(alice, "PUT", "/api/v1/repopapers/library/"+strconv.FormatInt(item.ID, 10), map[string]any{"title": "Stolen", "url": "https://example.com/a"}); w.Code != 404 {
		t.Fatalf("another user's item: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "DELETE", "/api/v1/repopapers/library/"+strconv.FormatInt(item.ID, 10), nil); w.Code != 204 {
		t.Fatalf("delete library item: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "DELETE", "/api/v1/repopapers/library/"+strconv.FormatInt(item.ID, 10), nil); w.Code != 404 {
		t.Fatalf("delete missing item: %d %s", w.Code, w.Body)
	}

	// without the service every route answers 503
	bare := newFlow(t, "none", nil)
	bare.enrol("alice", flowPW)
	s := bare.mustSignIn("alice")
	if w := bare.do("GET", "/api/v1/repopapers/repos", nil, withCookie(s.ck)); w.Code != 503 || problemType(t, w) != "repopapers-unavailable" {
		t.Fatalf("repos without the service: %d %s", w.Code, w.Body)
	}
}

func TestFileRoutes(t *testing.T) {
	f, root := serviceFlow(t)
	f.enrol("bob", flowPW)
	bob := f.mustSignIn("bob")

	if w := f.do("GET", "/api/v1/files/roots", nil, withCookie(bob.ck)); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"r1"`)) {
		t.Fatalf("roots: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/files/list?root=r1&path=.", nil, withCookie(bob.ck)); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("notes.txt")) {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/files/list?root=nope&path=.", nil, withCookie(bob.ck)); w.Code != 404 {
		t.Fatalf("unknown root: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/files/stat?root=r1&path=notes.txt", nil, withCookie(bob.ck)); w.Code != 200 {
		t.Fatalf("stat: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/files/stat?root=r1&path=../etc/passwd", nil, withCookie(bob.ck)); w.Code != 422 {
		t.Fatalf("traversal: %d %s", w.Code, w.Body)
	}

	// content and save with the ETag
	w := f.do("GET", "/api/v1/files/content?root=r1&path=notes.txt", nil, withCookie(bob.ck))
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("hello")) {
		t.Fatalf("content: %d %s", w.Code, w.Body)
	}
	etag := decode[struct {
		ETag string `json:"etag"`
	}](t, w).ETag
	if etag == "" {
		t.Fatal("no etag")
	}
	if w := f.as(bob, "PUT", "/api/v1/files/content", map[string]any{"root": "r1", "path": "notes.txt", "content": "bye", "etag": etag}); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("bye")) {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "PUT", "/api/v1/files/content", map[string]any{"root": "r1", "path": "notes.txt", "content": "again", "etag": etag}); w.Code != 409 || problemType(t, w) != "stale" {
		t.Fatalf("stale save: %d %s", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/files/content?root=r1&path=image.bin", nil, withCookie(bob.ck)); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"binary":true`)) {
		t.Fatalf("binary content: %d %s", w.Code, w.Body)
	}

	// download
	if w := f.do("GET", "/api/v1/files/download?root=r1&path=notes.txt", nil, withCookie(bob.ck)); w.Code != 200 || w.Body.String() != "bye" || w.Header().Get("ETag") == "" {
		t.Fatalf("download: %d %q", w.Code, w.Body)
	}
	if w := f.do("GET", "/api/v1/files/download?root=r1&path=sub", nil, withCookie(bob.ck)); w.Code != 400 || problemType(t, w) != "is-a-directory" {
		t.Fatalf("download a folder: %d %s", w.Code, w.Body)
	}

	// archive
	if w := f.as(bob, "POST", "/api/v1/files/archive", map[string]any{"root": "r1", "paths": []string{"notes.txt", "sub"}}); w.Code != 200 || w.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("archive: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "POST", "/api/v1/files/archive", map[string]any{"root": "r1", "paths": []string{}}); w.Code != 422 {
		t.Fatalf("empty archive: %d %s", w.Code, w.Body)
	}

	// extract
	if w := f.as(bob, "POST", "/api/v1/files/extract", map[string]any{"root": "r1", "path": "bundle.zip"}); w.Code != 422 {
		t.Fatalf("extract without dest: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "POST", "/api/v1/files/extract", map[string]any{"root": "r1", "path": "notes.txt", "dest": "out"}); w.Code != 422 || problemType(t, w) != "invalid-archive" {
		t.Fatalf("extract a text file: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "POST", "/api/v1/files/extract", map[string]any{"root": "r1", "path": "bundle.zip", "dest": "out"}); w.Code != 201 {
		t.Fatalf("extract: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(root, "out", "inside.txt")); err != nil {
		t.Fatalf("extracted file missing: %v", err)
	}

	// upload, mkdir, rename, delete
	if w := f.as(bob, "PUT", "/api/v1/files/upload?root=r1&path=.", "data"); w.Code != 422 {
		t.Fatalf("upload without a name: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "PUT", "/api/v1/files/upload?root=r1&path=.&name=new.txt", "data"); w.Code != 201 {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "PUT", "/api/v1/files/upload?root=r1&path=.&name=new.txt", "data"); w.Code != 409 {
		t.Fatalf("upload over an existing file: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "PUT", "/api/v1/files/upload?root=r1&path=.&name=new.txt&overwrite=1", "data2"); w.Code != 201 {
		t.Fatalf("upload with overwrite: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "POST", "/api/v1/files/mkdir", map[string]any{"root": "r1", "path": ".", "name": "dir2"}); w.Code != 201 {
		t.Fatalf("mkdir: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "POST", "/api/v1/files/mkdir", map[string]any{"root": "r1", "path": ".", "name": "dir2"}); w.Code != 409 {
		t.Fatalf("mkdir twice: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "POST", "/api/v1/files/rename", map[string]any{"root": "r1", "path": "new.txt", "name": "renamed.txt"}); w.Code != 200 {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "POST", "/api/v1/files/rename", map[string]any{"root": "r1", "path": "missing.txt", "name": "x.txt"}); w.Code != 404 {
		t.Fatalf("rename missing: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "PUT", "/api/v1/files/upload?root=r1&path=dir2&name=inside.txt", "x"); w.Code != 201 {
		t.Fatalf("upload into the new folder: %d %s", w.Code, w.Body)
	}
	// a non-empty folder needs recursive=1
	if w := f.as(bob, "DELETE", "/api/v1/files?root=r1&path=dir2", nil); w.Code != 409 && w.Code != 400 {
		t.Fatalf("delete a non-empty folder without recursive: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "DELETE", "/api/v1/files?root=r1&path=dir2&recursive=1", nil); w.Code != 204 {
		t.Fatalf("delete folder: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "DELETE", "/api/v1/files?root=r1&path=renamed.txt", nil); w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := f.as(bob, "DELETE", "/api/v1/files?root=r1&path=renamed.txt", nil); w.Code != 404 {
		t.Fatalf("delete twice: %d %s", w.Code, w.Body)
	}

	// without the service every route answers 503
	bare := newFlow(t, "none", nil)
	bare.enrol("bob", flowPW)
	s := bare.mustSignIn("bob")
	if w := bare.do("GET", "/api/v1/files/roots", nil, withCookie(s.ck)); w.Code != 503 || problemType(t, w) != "files-unavailable" {
		t.Fatalf("roots without the service: %d %s", w.Code, w.Body)
	}
}
