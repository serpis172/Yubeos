package terminal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordingsListsAndOpensTranscripts(t *testing.T) {
	dir := t.TempDir()
	older := filepath.Join(dir, "20260101T000000Z-abc.cast")
	newer := filepath.Join(dir, "20260201T000000Z-def.cast")
	for _, p := range []string{older, newer} {
		if err := os.WriteFile(p, []byte(`{"version":2}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(nil, nil, Config{RecordDir: dir})
	list, err := m.Recordings()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("recordings = %v, want 2", list)
	}
	if list[0].Name != "20260201T000000Z-def.cast" {
		t.Fatalf("newest first, got %v", list)
	}
	f, info, err := m.OpenRecording(list[1].Name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if info.Size() == 0 {
		t.Fatal("empty recording")
	}
	for _, bad := range []string{"", "../secret.cast", "sub/x.cast", "notes.txt", ".hidden.cast"} {
		if _, _, err := m.OpenRecording(bad); !errors.Is(err, ErrRecordingNotFound) {
			t.Errorf("OpenRecording(%q) = %v, want ErrRecordingNotFound", bad, err)
		}
	}
}

func TestWriteOutputOnlyDropsKeystrokes(t *testing.T) {
	in := strings.Join([]string{
		`{"version":2,"width":80,"height":24}`,
		`[0.1,"o","hello "]`,
		`[0.2,"i","secret-password"]`,
		`[0.3,"o","world"]`,
		`not json`,
	}, "\n")
	var out bytes.Buffer
	if err := WriteOutputOnly(&out, strings.NewReader(in), 1<<20); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Contains(got, "secret-password") {
		t.Fatalf("keystroke leaked: %q", got)
	}
	if !strings.Contains(got, `"o"`) || !strings.Contains(got, `{"version":2`) {
		t.Fatalf("header or output missing: %q", got)
	}
	if strings.Count(got, "\n") != 3 {
		t.Fatalf("lines = %q", got)
	}
}
