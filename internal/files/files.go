// Package files implements the File Explorer backend (docs/modules/files.md, Phase 4). Every path is relative to a
// configured root and resolved through os.Root, so ".." and symbolic links cannot leave the root; the kernel still
// enforces the permissions of the account yubeosd runs as, which is the primary control.
package files

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Errors returned to the API layer (mapped to problem documents).
var (
	ErrRootNotFound = errors.New("files: unknown root")
	ErrNotFound     = errors.New("files: not found")
	ErrExists       = errors.New("files: already exists")
	ErrInvalidPath  = errors.New("files: invalid path")
	ErrIsDir        = errors.New("files: is a directory")
	ErrNotDir       = errors.New("files: not a directory")
	ErrTooLarge     = errors.New("files: name too long")
)

// MaxNameBytes is the Linux NAME_MAX; longer names are refused before the filesystem returns ENAMETOOLONG.
const MaxNameBytes = 255

// Root is one visible top-level directory.
type Root struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

// Entry is one directory row.
type Entry struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"` // relative to the root
	Dir        bool      `json:"dir"`
	Link       bool      `json:"link"`
	Size       int64     `json:"size"`
	Mode       string    `json:"mode"`
	ModifiedAt time.Time `json:"modifiedAt"`
	MIME       string    `json:"mime,omitempty"`
}

// ListResult is a page of a directory.
type ListResult struct {
	Root    Root    `json:"root"`
	Path    string  `json:"path"`
	Entries []Entry `json:"entries"`
	// Next is the name to pass as `after` for the next page ("" when this is the last page).
	Next string `json:"next,omitempty"`
}

// Service serves the configured roots.
type Service struct {
	roots  []Root
	follow bool
}

// New builds a Service from absolute root paths. IDs are stable for a given configuration order (r1, r2, …).
func New(rootPaths []string, followSymlinks bool) *Service {
	s := &Service{follow: followSymlinks}
	seen := map[string]bool{}
	for i, p := range rootPaths {
		clean := filepath.Clean(p)
		if !filepath.IsAbs(clean) || clean == "/" || seen[clean] {
			continue
		}
		seen[clean] = true
		label := filepath.Base(clean)
		if label == "." || label == string(filepath.Separator) || label == "" {
			label = clean
		}
		s.roots = append(s.roots, Root{ID: "r" + strconv.Itoa(i+1), Label: label, Path: clean})
	}
	return s
}

// Roots lists the visible top-level directories.
func (s *Service) Roots() []Root { return append([]Root(nil), s.roots...) }

func (s *Service) root(id string) (Root, error) {
	for _, r := range s.roots {
		if r.ID == id {
			return r, nil
		}
	}
	return Root{}, ErrRootNotFound
}

// open resolves rootID and returns the os.Root plus the cleaned relative path.
func (s *Service) open(rootID, rel string) (*os.Root, string, Root, error) {
	r, err := s.root(rootID)
	if err != nil {
		return nil, "", Root{}, err
	}
	clean, err := CleanPath(rel)
	if err != nil {
		return nil, "", Root{}, err
	}
	or, err := os.OpenRoot(r.Path)
	if err != nil {
		return nil, "", Root{}, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return or, clean, r, nil
}

// CleanPath normalises a client-supplied path. It refuses NUL bytes and ".." segments; a leading slash is accepted
// and treated as the root, so URLs and JSON can both use absolute-looking paths.
func CleanPath(p string) (string, error) {
	if strings.ContainsRune(p, 0) {
		return "", ErrInvalidPath
	}
	if len(p) > 4096 {
		return "", ErrInvalidPath
	}
	p = strings.ReplaceAll(p, "\\", "/")
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", ErrInvalidPath
		}
	}
	clean := strings.TrimPrefix(path.Clean("/"+p), "/")
	if clean == "" {
		return ".", nil
	}
	return clean, nil
}

// ValidateName checks a single new file/folder name.
func ValidateName(name string) error {
	switch {
	case name == "", name == ".", name == "..":
		return ErrInvalidPath
	case strings.ContainsAny(name, "/\x00"):
		return ErrInvalidPath
	case len(name) > MaxNameBytes:
		return ErrTooLarge
	}
	return nil
}

// List returns one page of dir (sorted by name, folders are not separated: the UI sorts).
func (s *Service) List(rootID, dir string, limit int, after, sortBy string) (ListResult, error) {
	or, clean, root, err := s.open(rootID, dir)
	if err != nil {
		return ListResult{}, err
	}
	defer or.Close()
	f, err := or.Open(clean)
	if err != nil {
		return ListResult{}, mapErr(err)
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if err != nil {
		return ListResult{}, mapErr(err)
	}
	entries := make([]Entry, 0, len(des))
	base := ""
	if clean != "." {
		base = clean + "/"
	}
	for _, de := range des {
		info, ierr := de.Info()
		if ierr != nil { // vanished between readdir and stat: skip rather than fail the whole page
			continue
		}
		e := Entry{Name: de.Name(), Path: base + de.Name(), Dir: info.IsDir(), Link: info.Mode()&fs.ModeSymlink != 0,
			Size: info.Size(), Mode: info.Mode().String(), ModifiedAt: info.ModTime()}
		if !e.Dir && !e.Link {
			e.MIME = mimeOf(e.Name)
		}
		entries = append(entries, e)
	}
	sortEntries(entries, sortBy)
	if after != "" {
		entries = entries[afterIndex(entries, after, sortBy):]
	}
	res := ListResult{Root: root, Path: clean, Entries: entries}
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	if len(entries) > limit {
		res.Entries = entries[:limit]
		res.Next = res.Entries[len(res.Entries)-1].Name
	}
	return res, nil
}

// nameLess is the display order of names: case-insensitive, with the raw name as a tie-break so the order is total
// and identical on every request (pagination depends on that).
func nameLess(a, b string) bool {
	if la, lb := strings.ToLower(a), strings.ToLower(b); la != lb {
		return la < lb
	}
	return a < b
}

func sortEntries(entries []Entry, by string) {
	less := func(i, j int) bool { return nameLess(entries[i].Name, entries[j].Name) }
	switch by {
	case "size":
		less = func(i, j int) bool {
			if a, b := entries[i], entries[j]; a.Dir != b.Dir {
				return a.Dir
			} else if a.Size != b.Size {
				return a.Size > b.Size
			}
			return nameLess(entries[i].Name, entries[j].Name)
		}
	case "date":
		less = func(i, j int) bool {
			if a, b := entries[i], entries[j]; a.Dir != b.Dir {
				return a.Dir
			} else if !a.ModifiedAt.Equal(b.ModifiedAt) {
				return a.ModifiedAt.After(b.ModifiedAt)
			}
			return nameLess(entries[i].Name, entries[j].Name)
		}
	}
	sort.SliceStable(entries, less)
}

// afterIndex returns the index of the first entry that follows the cursor `after` (the last name of the previous
// page) in the already sorted list. If that entry vanished meanwhile, name order still gives an exact answer; for
// the other orders the page restarts from the top rather than skipping entries.
func afterIndex(entries []Entry, after, by string) int {
	for i, e := range entries {
		if e.Name == after {
			return i + 1
		}
	}
	if by == "" || by == "name" {
		return sort.Search(len(entries), func(i int) bool { return nameLess(after, entries[i].Name) })
	}
	return 0
}

// Stat describes one path.
func (s *Service) Stat(rootID, p string) (Entry, error) {
	or, clean, _, err := s.open(rootID, p)
	if err != nil {
		return Entry{}, err
	}
	defer or.Close()
	info, err := or.Lstat(clean)
	if err != nil {
		return Entry{}, mapErr(err)
	}
	e := Entry{Name: path.Base(strings.TrimSuffix(clean, "/")), Path: clean, Dir: info.IsDir(),
		Link: info.Mode()&fs.ModeSymlink != 0, Size: info.Size(), Mode: info.Mode().String(), ModifiedAt: info.ModTime()}
	if !e.Dir && !e.Link {
		e.MIME = mimeOf(e.Name)
	}
	return e, nil
}

// OpenFile opens a file for download (Range requests are handled by the HTTP layer).
func (s *Service) OpenFile(rootID, p string) (*os.File, fs.FileInfo, error) {
	or, clean, _, err := s.open(rootID, p)
	if err != nil {
		return nil, nil, err
	}
	f, err := or.Open(clean)
	if err != nil {
		or.Close()
		return nil, nil, mapErr(err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		or.Close()
		return nil, nil, mapErr(err)
	}
	if info.IsDir() {
		f.Close()
		or.Close()
		return nil, nil, ErrIsDir
	}
	or.Close() // the open file descriptor is independent of the root handle
	return f, info, nil
}

// Upload streams r into dir/name atomically: a hidden temporary file in the same directory is fsynced and renamed,
// so a killed upload never leaves a visible partial file.
func (s *Service) Upload(rootID, dir, name string, r io.Reader, overwrite bool) (Entry, error) {
	if err := ValidateName(name); err != nil {
		return Entry{}, err
	}
	or, cleanDir, _, err := s.open(rootID, dir)
	if err != nil {
		return Entry{}, err
	}
	defer or.Close()
	target := name
	if cleanDir != "." {
		target = cleanDir + "/" + name
	}
	if _, err := or.Lstat(target); err == nil && !overwrite {
		return Entry{}, ErrExists
	}
	if _, err := or.Lstat(cleanDir); err != nil {
		return Entry{}, mapErr(err)
	}
	tmpName := cleanDir + "/.yubeos-upload-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	tmp, err := or.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Entry{}, mapErr(err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			_ = or.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		return Entry{}, err
	}
	if err := tmp.Sync(); err != nil {
		return Entry{}, err
	}
	if err := tmp.Close(); err != nil {
		return Entry{}, err
	}
	if err := or.Rename(tmpName, target); err != nil {
		return Entry{}, mapErr(err)
	}
	ok = true
	info, err := or.Lstat(target)
	if err != nil {
		return Entry{}, mapErr(err)
	}
	return Entry{Name: name, Path: target, Size: info.Size(), Mode: info.Mode().String(), ModifiedAt: info.ModTime(),
		Dir: false, MIME: mimeOf(name)}, nil
}

// Mkdir creates a folder.
func (s *Service) Mkdir(rootID, dir, name string) (Entry, error) {
	if err := ValidateName(name); err != nil {
		return Entry{}, err
	}
	or, cleanDir, _, err := s.open(rootID, dir)
	if err != nil {
		return Entry{}, err
	}
	defer or.Close()
	target := name
	if cleanDir != "." {
		target = cleanDir + "/" + name
	}
	if err := or.Mkdir(target, 0o755); err != nil {
		return Entry{}, mapErr(err)
	}
	return Entry{Name: name, Path: target, Dir: true, ModifiedAt: time.Now()}, nil
}

// Rename renames a file or folder inside its directory (cross-directory moves are Phase 4 v1.1).
func (s *Service) Rename(rootID, p, newName string) (Entry, error) {
	if err := ValidateName(newName); err != nil {
		return Entry{}, err
	}
	or, clean, _, err := s.open(rootID, p)
	if err != nil {
		return Entry{}, err
	}
	defer or.Close()
	if clean == "." {
		return Entry{}, ErrInvalidPath
	}
	target := path.Join(path.Dir(clean), newName)
	if target == clean {
		return s.Stat(rootID, clean)
	}
	if err := or.Rename(clean, target); err != nil {
		return Entry{}, mapErr(err)
	}
	return s.Stat(rootID, target)
}

// Delete removes a file, a symlink or an empty folder. recursive also removes a non-empty folder tree.
func (s *Service) Delete(rootID, p string, recursive bool) error {
	or, clean, _, err := s.open(rootID, p)
	if err != nil {
		return err
	}
	defer or.Close()
	if clean == "." {
		return ErrInvalidPath // never delete the root itself
	}
	info, err := or.Lstat(clean)
	if err != nil {
		return mapErr(err)
	}
	if info.IsDir() && recursive {
		return mapErr(or.RemoveAll(clean))
	}
	return mapErr(or.Remove(clean))
}

// Archive writes a ZIP of the selected paths to w. It streams (constant memory) and never follows selected symlinks.
func (s *Service) Archive(rootID string, paths []string, w io.Writer) error {
	or, _, _, err := s.open(rootID, ".")
	if err != nil {
		return err
	}
	defer or.Close()
	zw := zip.NewWriter(w)
	for _, p := range paths {
		clean, err := CleanPath(p)
		if err != nil {
			return err
		}
		if clean == "." {
			continue
		}
		info, err := or.Lstat(clean)
		if err != nil {
			continue // vanished: skip instead of failing the whole archive
		}
		if err := addToZip(zw, or, clean, info); err != nil {
			_ = zw.Close()
			return err
		}
	}
	return zw.Close()
}

func addToZip(zw *zip.Writer, or *os.Root, clean string, info fs.FileInfo) error {
	if info.IsDir() {
		des, err := readDir(or, clean)
		if err != nil {
			return err
		}
		hdr := &zip.FileHeader{Name: clean + "/", Method: zip.Store, Modified: info.ModTime()}
		if _, err := zw.CreateHeader(hdr); err != nil {
			return err
		}
		for _, de := range des {
			childInfo, err := de.Info()
			if err != nil {
				continue
			}
			if err := addToZip(zw, or, clean+"/"+de.Name(), childInfo); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return nil // sockets, FIFOs, devices and symlinks are not archived
	}
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = clean
	hdr.Method = zip.Deflate
	out, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	f, err := or.Open(clean)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(out, f)
	return err
}

func readDir(or *os.Root, clean string) ([]fs.DirEntry, error) {
	f, err := or.Open(clean)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

func mapErr(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, fs.ErrExist):
		return ErrExists
	case errors.Is(err, fs.ErrPermission):
		return fs.ErrPermission
	case errors.Is(err, fs.ErrInvalid):
		return ErrInvalidPath
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		msg := pe.Err.Error()
		switch {
		case strings.Contains(msg, "not a directory"):
			return ErrNotDir
		case strings.Contains(msg, "is a directory"):
			return ErrIsDir
		case strings.Contains(msg, "invalid argument"), strings.Contains(msg, "no such file"):
			if strings.Contains(msg, "no such file") {
				return ErrNotFound
			}
			return ErrInvalidPath
		}
	}
	return err
}

var mimeTypes = map[string]string{
	".txt": "text/plain", ".md": "text/markdown", ".json": "application/json", ".yaml": "application/yaml",
	".yml": "application/yaml", ".pdf": "application/pdf", ".png": "image/png", ".jpg": "image/jpeg",
	".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml",
	".mp4": "video/mp4", ".mkv": "video/x-matroska", ".mp3": "audio/mpeg", ".flac": "audio/flac",
	".zip": "application/zip", ".gz": "application/gzip", ".tar": "application/x-tar", ".iso": "application/x-iso9660-image",
	".csv": "text/csv", ".log": "text/plain", ".go": "text/plain", ".ts": "text/plain", ".tsx": "text/plain",
}

func mimeOf(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if m, ok := mimeTypes[ext]; ok {
		return m
	}
	if m := mime.TypeByExtension(ext); m != "" {
		return m
	}
	return "application/octet-stream"
}

// Demo seeds a temporary root with deterministic content so --demo shows a real file tree.
func Demo(dir string) (*Service, error) {
	files := map[string]string{
		"Media/Films/readme.txt":            "Sample film folder.\n",
		"Media/Music/playlist.m3u":          "#EXTM3U\n",
		"Documents/notes.md":                "# Notes\n\nDemo content for the File Explorer.\n",
		"Documents/archive/2025/report.csv": "month,total\njan,42\n",
		"Backups/config.json":               "{\"demo\": true}\n",
	}
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			return nil, err
		}
	}
	return New([]string{dir}, false), nil
}
