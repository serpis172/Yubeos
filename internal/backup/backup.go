// Package backup exports and restores the Yubeos state: the daemon database and, optionally, the configuration.
// User data (file roots) and credentials are deliberately not included: the credential store lives in
// yubeos-priv and a backup that carried password verifiers would be a second copy of everybody's second factor
// (docs/ROADMAP.md Item 8, docs/DEPLOYMENT.md §7).
//
// An archive is a tar.gz with a manifest: format, app and schema version, and one sha256 per member. Restore
// validates every member before it touches the live state and refuses an archive written by a newer schema.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
)

const (
	// Format is the archive format marker; a different value is refused rather than guessed at.
	Format = "yubeos-backup/1"
	// ManifestName is the archive member holding the manifest.
	ManifestName = "manifest.json"
	// DatabaseName is the daemon database member.
	DatabaseName = "yubeos.db"
	// ConfigName is the optional configuration member.
	ConfigName = "config.yaml"
	// PendingName is the upload that `yubeosd` applies on its next start (Settings → System, Item 8).
	PendingName = "pending-restore.tar.gz"

	// maxArchiveBytes bounds one archive so a hostile file cannot exhaust memory or disk.
	maxArchiveBytes = 512 << 20
	// maxManifestBytes bounds the manifest, which is read before any other member is trusted.
	maxManifestBytes = 1 << 20
)

var (
	// ErrInvalidArchive is returned for a corrupt, incomplete or tampered archive.
	ErrInvalidArchive = errors.New("backup: invalid archive")
	// ErrNewerSchema is returned when the archive was written by a newer Yubeos than this binary.
	ErrNewerSchema = errors.New("backup: archive needs a newer Yubeos")
	// ErrDaemonRunning is returned when the caller did not stop yubeosd first.
	ErrDaemonRunning = errors.New("backup: yubeosd is running")
)

// Member is one file in the archive with the checksum written next to it.
type Member struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest describes the archive. SchemaVersion is the highest applied migration at export time.
type Manifest struct {
	Format        string    `json:"format"`
	CreatedAt     time.Time `json:"createdAt"`
	AppVersion    string    `json:"appVersion"`
	SchemaVersion int       `json:"schemaVersion"`
	Members       []Member  `json:"members"`
}

// Export writes a consistent copy of the daemon database (VACUUM INTO), the configuration when configPath is
// readable, and a manifest, as a tar.gz to w. The database is copied while the daemon may be running: SQLite
// guarantees the snapshot.
func Export(ctx context.Context, d *db.DB, configPath string, appVersion string, now time.Time, w io.Writer) error {
	dir, err := os.MkdirTemp("", "yubeos-backup-export-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	dbCopy := filepath.Join(dir, DatabaseName)
	if err := d.Backup(ctx, dbCopy); err != nil {
		return fmt.Errorf("backup: copy database: %w", err)
	}
	var schemaVersion int
	if err := d.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&schemaVersion); err != nil {
		return fmt.Errorf("backup: read schema version: %w", err)
	}

	files := []string{dbCopy}
	if configPath != "" {
		if st, err := os.Stat(configPath); err == nil && st.Mode().IsRegular() {
			dst := filepath.Join(dir, ConfigName)
			if err := copyFile(configPath, dst, 0o600); err != nil {
				return fmt.Errorf("backup: copy configuration: %w", err)
			}
			files = append(files, dst)
		}
	}

	manifest := Manifest{Format: Format, CreatedAt: now.UTC(), AppVersion: appVersion, SchemaVersion: schemaVersion}
	for _, f := range files {
		name := filepath.Base(f)
		sum, size, err := hashFile(f)
		if err != nil {
			return err
		}
		manifest.Members = append(manifest.Members, Member{Name: name, Size: size, SHA256: sum})
	}
	sort.Slice(manifest.Members, func(i, j int) bool { return manifest.Members[i].Name < manifest.Members[j].Name })
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}

	gz := gzip.NewWriter(w)
	gz.Name, gz.ModTime = "yubeos-backup.tar", now.UTC()
	tw := tar.NewWriter(gz)
	if err := writeMember(tw, ManifestName, manifestJSON, now); err != nil {
		return err
	}
	for _, m := range manifest.Members {
		f, err := os.Open(filepath.Join(dir, m.Name))
		if err != nil {
			return err
		}
		hdr := &tar.Header{Name: m.Name, Mode: 0o600, Size: m.Size, ModTime: now.UTC(), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			f.Close()
			return err
		}
		_, err = io.Copy(tw, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func writeMember(tw *tar.Writer, name string, data []byte, now time.Time) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: now.UTC(), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// Options configure Restore. LatestSchema comes from db.LatestMigration(db.Migrations()); DaemonRunning is an
// optional guard the CLI supplies (`systemctl is-active --quiet yubeosd`).
type Options struct {
	StateDir      string
	ConfigPath    string
	RestoreConfig bool
	LatestSchema  int
	DaemonRunning func() bool
	Now           func() time.Time
}

// Result reports what Restore wrote, so the CLI can print the exact paths.
type Result struct {
	Members          []string
	PreRestoreBackup string
	ConfigRestored   string
	ConfigSavedAs    string
}

// Restore validates archivePath completely (format, allow-list, checksums, integrity, schema) before replacing the
// live database. It always writes a pre-restore copy of the current database first.
func Restore(archivePath string, opts Options) (Result, error) {
	if opts.DaemonRunning != nil && opts.DaemonRunning() {
		return Result{}, ErrDaemonRunning
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	if opts.StateDir == "" {
		return Result{}, fmt.Errorf("%w: no state directory", ErrInvalidArchive)
	}
	if opts.RestoreConfig && opts.ConfigPath == "" {
		return Result{}, fmt.Errorf("%w: --restore-config needs a configuration path", ErrInvalidArchive)
	}
	staging, err := os.MkdirTemp("", "yubeos-backup-restore-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(staging)

	manifest, err := validateInto(archivePath, staging, opts.LatestSchema)
	if err != nil {
		return Result{}, err
	}

	if err := os.MkdirAll(opts.StateDir, 0o750); err != nil {
		return Result{}, err
	}
	res := Result{Members: memberNames(manifest)}
	live := filepath.Join(opts.StateDir, DatabaseName)
	stamp := now().UTC().Format("20060102-150405")
	if _, err := os.Stat(live); err == nil {
		bak := fmt.Sprintf("%s.pre-restore-%s.bak", live, stamp)
		if err := copyFile(live, bak, 0o600); err != nil {
			return Result{}, fmt.Errorf("backup: pre-restore copy: %w", err)
		}
		res.PreRestoreBackup = bak
	}
	newDB := live + ".new"
	if err := copyFile(filepath.Join(staging, DatabaseName), newDB, 0o600); err != nil {
		return Result{}, err
	}
	if err := os.Rename(newDB, live); err != nil {
		return Result{}, err
	}
	// A stale WAL from the replaced database would be applied to the restored file.
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(live + suffix)
	}

	archivedConfig := filepath.Join(staging, ConfigName)
	if _, err := os.Stat(archivedConfig); err == nil {
		switch {
		case opts.RestoreConfig:
			if _, err := os.Stat(opts.ConfigPath); err == nil {
				bak := fmt.Sprintf("%s.pre-restore-%s.bak", opts.ConfigPath, stamp)
				if err := copyFile(opts.ConfigPath, bak, 0o600); err != nil {
					return Result{}, fmt.Errorf("backup: configuration backup: %w", err)
				}
			}
			if err := copyFile(archivedConfig, opts.ConfigPath, 0o600); err != nil {
				return Result{}, err
			}
			res.ConfigRestored = opts.ConfigPath
		default:
			dst := opts.ConfigPath + ".from-backup-" + stamp
			if opts.ConfigPath == "" {
				dst = filepath.Join(opts.StateDir, ConfigName+".from-backup-"+stamp)
			}
			if err := copyFile(archivedConfig, dst, 0o600); err != nil {
				return Result{}, err
			}
			res.ConfigSavedAs = dst
		}
	}
	return res, nil
}

// validateInto extracts the archive into staging and checks it completely: format, allow-list, checksums, a database
// that opens with integrity_check "ok", and the schema version the manifest claims. Nothing outside staging is touched.
func validateInto(archivePath, staging string, latestSchema int) (Manifest, error) {
	manifest, err := extract(archivePath, staging)
	if err != nil {
		return Manifest{}, err
	}
	if manifest.SchemaVersion > latestSchema {
		return Manifest{}, fmt.Errorf("%w: archive schema %d, this binary supports %d", ErrNewerSchema, manifest.SchemaVersion, latestSchema)
	}
	probe, err := db.OpenReadOnly(context.Background(), filepath.Join(staging, DatabaseName))
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: cannot open the archived database: %v", ErrInvalidArchive, err)
	}
	defer probe.Close()
	var integrity string
	if err := probe.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		return Manifest{}, fmt.Errorf("%w: integrity_check = %q (%v)", ErrInvalidArchive, integrity, err)
	}
	var stagedVersion sql.NullInt64
	if err := probe.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&stagedVersion); err != nil {
		return Manifest{}, fmt.Errorf("%w: no schema_migrations table: %v", ErrInvalidArchive, err)
	}
	if int(stagedVersion.Int64) != manifest.SchemaVersion {
		return Manifest{}, fmt.Errorf("%w: manifest says schema %d, database has %d", ErrInvalidArchive, manifest.SchemaVersion, stagedVersion.Int64)
	}
	return manifest, nil
}

// Validate checks an archive without replacing anything (the HTTP upload uses it before anything is queued).
func Validate(archivePath string, latestSchema int) (Manifest, error) {
	staging, err := os.MkdirTemp("", "yubeos-backup-validate-")
	if err != nil {
		return Manifest{}, err
	}
	defer os.RemoveAll(staging)
	return validateInto(archivePath, staging, latestSchema)
}

// Stage verifies the bytes of an uploaded archive and writes them to <stateDir>/pending-restore.tar.gz (0600, atomic
// rename). The daemon keeps running on its current database: the restore happens on the next start, before SQLite is
// opened, which is the only moment a replacement cannot race a request.
func Stage(data []byte, stateDir string, latestSchema int) (Manifest, error) {
	if len(data) == 0 {
		return Manifest{}, fmt.Errorf("%w: the upload is empty", ErrInvalidArchive)
	}
	if len(data) > maxArchiveBytes {
		return Manifest{}, fmt.Errorf("%w: the archive is larger than %d bytes", ErrInvalidArchive, maxArchiveBytes)
	}
	if stateDir == "" {
		return Manifest{}, fmt.Errorf("%w: no state directory", ErrInvalidArchive)
	}
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		return Manifest{}, err
	}
	tmp, err := os.CreateTemp(stateDir, "pending-restore-*.tmp")
	if err != nil {
		return Manifest{}, err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return Manifest{}, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return Manifest{}, err
	}
	if err := tmp.Close(); err != nil {
		return Manifest{}, err
	}
	manifest, err := Validate(name, latestSchema)
	if err != nil {
		return Manifest{}, err
	}
	if err := os.Rename(name, filepath.Join(stateDir, PendingName)); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// ApplyPending restores <stateDir>/pending-restore.tar.gz when one is queued and returns whether it did. It is called
// by yubeosd before opening the database; the archive is kept next to the result as `.applied-<timestamp>`.
func ApplyPending(stateDir, configPath string, latestSchema int, now time.Time) (Result, bool, error) {
	pending := filepath.Join(stateDir, PendingName)
	if _, err := os.Stat(pending); err != nil {
		return Result{}, false, nil
	}
	res, err := Restore(pending, Options{StateDir: stateDir, ConfigPath: configPath, LatestSchema: latestSchema,
		Now: func() time.Time { return now }})
	if err != nil {
		// Keep the archive for inspection but out of the way: leaving it as `pending` would fail on every start.
		_ = os.Rename(pending, fmt.Sprintf("%s.failed-%s", pending, now.UTC().Format("20060102-150405")))
		return Result{}, false, err
	}
	applied := fmt.Sprintf("%s.applied-%s", pending, now.UTC().Format("20060102-150405"))
	_ = os.Rename(pending, applied)
	return res, true, nil
}

// extract reads the archive into dir, allowing only the manifest and the known members (no paths, no symlinks,
// no duplicates) and verifying the checksum of every member against the manifest.
func extract(archivePath, dir string) (Manifest, error) {
	var manifest Manifest
	f, err := os.Open(archivePath)
	if err != nil {
		return manifest, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(io.LimitReader(f, maxArchiveBytes))
	if err != nil {
		return manifest, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	seen := map[string]bool{}
	manifestSeen := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return manifest, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
		}
		switch hdr.Name {
		case ManifestName, DatabaseName, ConfigName:
		default:
			return manifest, fmt.Errorf("%w: unexpected member %q", ErrInvalidArchive, hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg || seen[hdr.Name] {
			return manifest, fmt.Errorf("%w: duplicate or non-file member %q", ErrInvalidArchive, hdr.Name)
		}
		seen[hdr.Name] = true
		if hdr.Name == ManifestName {
			if hdr.Size > maxManifestBytes {
				return manifest, fmt.Errorf("%w: manifest too large", ErrInvalidArchive)
			}
			b, err := io.ReadAll(io.LimitReader(tr, maxManifestBytes))
			if err != nil {
				return manifest, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
			}
			if err := json.Unmarshal(b, &manifest); err != nil {
				return manifest, fmt.Errorf("%w: manifest: %v", ErrInvalidArchive, err)
			}
			if manifest.Format != Format {
				return manifest, fmt.Errorf("%w: format %q", ErrInvalidArchive, manifest.Format)
			}
			manifestSeen = true
			continue
		}
		dst := filepath.Join(dir, hdr.Name)
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return manifest, err
		}
		_, cerr := io.Copy(out, io.LimitReader(tr, maxArchiveBytes))
		closeErr := out.Close()
		if cerr != nil {
			return manifest, fmt.Errorf("%w: %v", ErrInvalidArchive, cerr)
		}
		if closeErr != nil {
			return manifest, closeErr
		}
	}
	if !manifestSeen {
		return manifest, fmt.Errorf("%w: no manifest", ErrInvalidArchive)
	}
	if !seen[DatabaseName] {
		return manifest, fmt.Errorf("%w: no %s", ErrInvalidArchive, DatabaseName)
	}
	declared := map[string]Member{}
	for _, m := range manifest.Members {
		declared[m.Name] = m
	}
	for name := range seen {
		if name == ManifestName {
			continue
		}
		want, ok := declared[name]
		if !ok {
			return manifest, fmt.Errorf("%w: member %q is not in the manifest", ErrInvalidArchive, name)
		}
		sum, size, err := hashFile(filepath.Join(dir, name))
		if err != nil {
			return manifest, err
		}
		if sum != want.SHA256 || size != want.Size {
			return manifest, fmt.Errorf("%w: member %q does not match its checksum", ErrInvalidArchive, name)
		}
	}
	if len(declared) != len(seen)-1 {
		return manifest, fmt.Errorf("%w: manifest lists a member the archive does not contain", ErrInvalidArchive)
	}
	return manifest, nil
}

func memberNames(m Manifest) []string {
	out := make([]string, 0, len(m.Members))
	for _, x := range m.Members {
		out = append(out, x.Name)
	}
	return out
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
