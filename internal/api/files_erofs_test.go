package api

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
)

// A packaged install without the files.roots drop-in fails every write with EROFS; the person must be told what to do
// rather than get "internal error".
func TestReadOnlyFilesystemIsExplained(t *testing.T) {
	s := &Server{opts: Options{Log: slog.Default()}}
	for name, err := range map[string]error{
		"bare":    syscall.EROFS,
		"wrapped": fmt.Errorf("upload: %w", &fs.PathError{Op: "openat", Path: "/mnt/x", Err: syscall.EROFS}),
		"os":      &os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.EROFS},
	} {
		rec := httptest.NewRecorder()
		s.writeFilesError(rec, httptest.NewRequest(http.MethodPost, "/api/v1/files/upload", nil), err)
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s: status %d, want 409", name, rec.Code)
		}
		var p struct{ Type, Title, Detail string }
		if e := json.Unmarshal(rec.Body.Bytes(), &p); e != nil {
			t.Fatal(e)
		}
		if !strings.HasSuffix(p.Type, "/read-only") || !strings.Contains(p.Detail, "yubeosctl dropin") {
			t.Fatalf("%s: %+v", name, p)
		}
	}
}
