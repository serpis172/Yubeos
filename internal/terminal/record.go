package terminal

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// recorder writes one asciicast v2 file per session when terminal.recordSessions is enabled
// (docs/modules/terminal.md §6, TD-034). Output and keystrokes are stored as timestamped events, which is what
// `asciinema play <file>` reads; the file is opened 0600 inside a 0700 directory because a terminal transcript
// carries everything that appeared on screen, secrets included.
//
// A nil *recorder is valid and does nothing: the manager keeps one even when recording is off, so the hot paths
// (publish, pumpInput) need no branch.
type recorder struct {
	mu     sync.Mutex
	f      *os.File
	start  time.Time
	closed bool
}

// asciicastHeader is the first line of an asciicast v2 file.
type asciicastHeader struct {
	Version   int               `json:"version"`
	Width     uint16            `json:"width"`
	Height    uint16            `json:"height"`
	Timestamp int64             `json:"timestamp"`
	Env       map[string]string `json:"env,omitempty"`
}

// newRecorder creates <dir>/<utc>-<session>.cast and writes the header. The directory is created 0700 on first use;
// a recording failure is reported to the caller, which logs it and keeps the session running.
func newRecorder(dir, id string, cols, rows uint16) (*recorder, string, error) {
	if dir == "" {
		return nil, "", fmt.Errorf("terminal: no recording directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", err
	}
	name := time.Now().UTC().Format("20060102T150405Z") + "-" + id + ".cast"
	full := filepath.Join(dir, name)
	f, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, "", err
	}
	r := &recorder{f: f, start: time.Now()}
	hdr, err := json.Marshal(asciicastHeader{
		Version: 2, Width: cols, Height: rows, Timestamp: r.start.Unix(),
		Env: map[string]string{"TERM": "xterm-256color"},
	})
	if err == nil {
		_, err = f.Write(append(hdr, '\n'))
	}
	if err != nil {
		_ = f.Close()
		_ = os.Remove(full)
		return nil, "", err
	}
	return r, full, nil
}

// write appends one [seconds, "o"|"i", data] event. Writes are unbuffered so a crash loses at most the event in
// flight, and a disk error never breaks the terminal: the session keeps running without its transcript.
func (r *recorder) write(kind string, p []byte) {
	if r == nil || len(p) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	line, err := json.Marshal([]any{time.Since(r.start).Seconds(), kind, string(p)})
	if err != nil {
		return
	}
	_, _ = r.f.Write(append(line, '\n'))
}

func (r *recorder) output(p []byte) { r.write("o", p) }
func (r *recorder) input(p []byte)  { r.write("i", p) }

// ErrRecordingNotFound is returned for an unknown or invalid recording name.
var ErrRecordingNotFound = errors.New("terminal: recording not found")

// Recording is one stored transcript, as the playback list shows it.
type Recording struct {
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

// MaxRecordingBytes bounds what the playback route reads; a transcript is small, and a huge file is not one.
const MaxRecordingBytes = 32 << 20

// validRecordingName accepts the names newRecorder writes: <utc>-<session>.cast, no separators.
func validRecordingName(name string) bool {
	if name == "" || len(name) > 160 || !strings.HasSuffix(name, ".cast") {
		return false
	}
	if strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") || strings.HasPrefix(name, ".") {
		return false
	}
	return true
}

// Recordings lists the transcripts in the recording directory (newest first). A missing directory means recording is
// off: an empty list, not an error.
func (m *Manager) Recordings() ([]Recording, error) {
	out := []Recording{}
	dir := m.cfg.RecordDir
	if dir == "" {
		return out, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() || !validRecordingName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Recording{Name: e.Name(), Size: info.Size(), ModifiedAt: info.ModTime()})
	}
	// os.ReadDir sorts by name; the timestamp prefix makes that the newest-last order.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// OpenRecording opens one transcript for playback. The name is a base name from Recordings(), never a client path.
func (m *Manager) OpenRecording(name string) (*os.File, os.FileInfo, error) {
	if m.cfg.RecordDir == "" || !validRecordingName(name) {
		return nil, nil, ErrRecordingNotFound
	}
	f, err := os.Open(filepath.Join(m.cfg.RecordDir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, ErrRecordingNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		f.Close()
		return nil, nil, ErrRecordingNotFound
	}
	return f, info, nil
}

// WriteOutputOnly copies an asciicast transcript to w with the header and the output events only. Keystrokes are
// dropped: a playback page must not hand secrets back that the screen never showed.
func WriteOutputOnly(w io.Writer, r io.Reader, max int64) error {
	sc := bufio.NewScanner(io.LimitReader(r, max))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	first := true
	for sc.Scan() {
		line := sc.Bytes()
		if first {
			first = false
			if _, err := w.Write(append(line, '\n')); err != nil {
				return err
			}
			continue
		}
		var ev []json.RawMessage
		if json.Unmarshal(line, &ev) != nil || len(ev) != 3 {
			continue
		}
		var kind string
		if json.Unmarshal(ev[1], &kind) != nil || kind != "o" {
			continue
		}
		if _, err := w.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	return sc.Err()
}

// Close flushes nothing (writes are direct) and makes later events no-ops.
func (r *recorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	_ = r.f.Close()
}
