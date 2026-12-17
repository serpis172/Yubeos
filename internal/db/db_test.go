package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestOpenAppliesMigrationsAndSecuresFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "y.db")
	d, err := Open(context.Background(), p, Migrations(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("db mode %o, want 600", st.Mode().Perm())
	}
	for _, table := range []string{"settings", "users_meta", "sessions", "trusted_devices", "login_failures", "ip_bans", "api_tokens", "audit_log", "jobs", "schema_migrations"} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s missing", table)
		}
	}
	var fk, jm string
	_ = d.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	_ = d.QueryRow(`PRAGMA journal_mode`).Scan(&jm)
	if fk != "1" || jm != "wal" {
		t.Fatalf("pragmas: foreign_keys=%s journal_mode=%s", fk, jm)
	}
}

func TestForeignKeysAreEnforced(t *testing.T) {
	d, _ := Open(context.Background(), filepath.Join(t.TempDir(), "y.db"), Migrations(), quiet)
	defer d.Close()
	_, err := d.Exec(`INSERT INTO sessions(id_hash,sid,username,csrf,origin,created_at,rotated_at,last_seen_at,expires_at) VALUES(x'01','s','ghost','c','local',1,1,1,1)`)
	if err == nil {
		t.Fatal("session for a non-existent user must violate the foreign key")
	}
}

func TestReopenIsIdempotentAndBacksUpBeforeNewMigration(t *testing.T) {
	p := filepath.Join(t.TempDir(), "y.db")
	migs := fstest.MapFS{"0001_a.sql": {Data: []byte(`CREATE TABLE a(x INTEGER);`)}}
	d, err := Open(context.Background(), p, migs, quiet)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = d.Exec(`INSERT INTO a VALUES(7)`)
	d.Close()

	d, err = Open(context.Background(), p, migs, quiet) // nothing pending
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := os.Stat(p + ".pre-migrate-0001.bak"); err == nil {
		t.Fatal("no backup expected when nothing is pending")
	}

	migs["0002_b.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE b(y INTEGER);`)}
	d, err = Open(context.Background(), p, migs, quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	bak := p + ".pre-migrate-0002.bak"
	st, err := os.Stat(bak)
	if err != nil {
		t.Fatalf("pre-migration backup missing: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %o", st.Mode().Perm())
	}
	var x int
	if err := d.QueryRow(`SELECT x FROM a`).Scan(&x); err != nil || x != 7 {
		t.Fatalf("data lost across migration: %v %d", err, x)
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	p := filepath.Join(t.TempDir(), "y.db")
	migs := fstest.MapFS{"0001_bad.sql": {Data: []byte(`CREATE TABLE ok(x); INSERT INTO nope VALUES(1);`)}}
	if _, err := Open(context.Background(), p, migs, quiet); err == nil {
		t.Fatal("expected migration error")
	}
	migs = fstest.MapFS{"0001_good.sql": {Data: []byte(`CREATE TABLE ok(x);`)}}
	d, err := Open(context.Background(), p, migs, quiet)
	if err != nil {
		t.Fatalf("partial migration must not leave residue: %v", err)
	}
	d.Close()
}

func TestNewerSchemaIsRefused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "y.db")
	newer := fstest.MapFS{"0001_a.sql": {Data: []byte(`CREATE TABLE a(x);`)}, "0002_b.sql": {Data: []byte(`CREATE TABLE b(x);`)}}
	d, _ := Open(context.Background(), p, newer, quiet)
	d.Close()
	older := fstest.MapFS{"0001_a.sql": {Data: []byte(`CREATE TABLE a(x);`)}}
	if _, err := Open(context.Background(), p, older, quiet); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("expected ErrNewerSchema, got %v", err)
	}
}

func TestDuplicateMigrationVersionRejected(t *testing.T) {
	migs := fstest.MapFS{"0001_a.sql": {Data: []byte(`SELECT 1;`)}, "0001_b.sql": {Data: []byte(`SELECT 1;`)}}
	if _, err := Open(context.Background(), filepath.Join(t.TempDir(), "y.db"), migs, quiet); err == nil {
		t.Fatal("duplicate versions must be rejected")
	}
}

func TestInTxRollsBackOnErrorAndCommitsOnSuccess(t *testing.T) {
	d, _ := Open(context.Background(), filepath.Join(t.TempDir(), "y.db"), Migrations(), quiet)
	defer d.Close()
	ctx := context.Background()
	boom := errors.New("boom")
	err := d.InTx(ctx, func(tx *sql.Tx) error {
		_, _ = tx.Exec(`INSERT INTO settings(key,value,updated_at) VALUES('k','1',1)`)
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	var n int
	_ = d.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&n)
	if n != 0 {
		t.Fatal("failed transaction must roll back")
	}
	if err := d.InTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO settings(key,value,updated_at) VALUES('k','1',1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_ = d.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&n)
	if n != 1 {
		t.Fatal("successful transaction must commit")
	}
}

// TestUpgradeFromEverySchemaVersion builds a database at every migration version with real rows, upgrades it to the
// current schema and checks that the data and the constraints survive and that the pre-migration backup exists
// (docs/TESTING.md §2, docs/ROADMAP.md A-I18).
func TestUpgradeFromEverySchemaVersion(t *testing.T) {
	all, err := loadMigrations(Migrations())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < 16 {
		t.Fatalf("expected at least 16 migrations, found %d", len(all))
	}
	subset := func(n int) fstest.MapFS {
		m := fstest.MapFS{}
		for _, mig := range all[:n] {
			data, err := fs.ReadFile(Migrations(), mig.name)
			if err != nil {
				t.Fatal(err)
			}
			m[mig.name] = &fstest.MapFile{Data: data}
		}
		return m
	}
	for cutoff := 1; cutoff <= len(all); cutoff++ {
		t.Run(fmt.Sprintf("from-%04d", all[cutoff-1].version), func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "y.db")
			d, err := Open(context.Background(), p, subset(cutoff), quiet)
			if err != nil {
				t.Fatalf("open at version %d: %v", all[cutoff-1].version, err)
			}
			if _, err := d.Exec(`INSERT INTO settings(key,value,updated_at) VALUES('upgrade','{"ok":true}',1)`); err != nil {
				t.Fatalf("seed settings: %v", err)
			}
			if _, err := d.Exec(`INSERT INTO users_meta(username,uid,role,enabled,created_at) VALUES('upgrade',1000,'admin',1,1)`); err != nil {
				t.Fatalf("seed users_meta: %v", err)
			}
			d.Close()

			up, err := Open(context.Background(), p, Migrations(), quiet)
			if err != nil {
				t.Fatalf("upgrade to current: %v", err)
			}
			defer up.Close()
			if cutoff < len(all) {
				bak := fmt.Sprintf("%s.pre-migrate-%04d.bak", p, all[cutoff].version)
				st, err := os.Stat(bak)
				if err != nil {
					t.Fatalf("pre-migration backup missing: %v", err)
				}
				if st.Mode().Perm() != 0o600 {
					t.Fatalf("backup mode %o, want 600", st.Mode().Perm())
				}
			}
			var value, role string
			if err := up.QueryRow(`SELECT value FROM settings WHERE key='upgrade'`).Scan(&value); err != nil || value != `{"ok":true}` {
				t.Fatalf("settings row lost: %v %q", err, value)
			}
			if err := up.QueryRow(`SELECT role FROM users_meta WHERE username='upgrade'`).Scan(&role); err != nil || role != "admin" {
				t.Fatalf("users_meta row lost: %v %q", err, role)
			}
			// Constraints stay enforced after the upgrade.
			if _, err := up.Exec(`INSERT INTO users_meta(username,uid,role,enabled,created_at) VALUES('bad',1001,'root',1,1)`); err == nil {
				t.Fatal("role CHECK constraint lost after upgrade")
			}
			var applied int
			if err := up.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil || applied != len(all) {
				t.Fatalf("schema_migrations = %d, want %d (%v)", applied, len(all), err)
			}
		})
	}
	// A broken pending migration must fail the upgrade and leave the previous database readable.
	t.Run("broken-next-migration", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "y.db")
		base := subset(len(all) - 1)
		d, err := Open(context.Background(), p, base, quiet)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(`INSERT INTO settings(key,value,updated_at) VALUES('upgrade','{"ok":true}',1)`); err != nil {
			t.Fatal(err)
		}
		d.Close()
		bad := subset(len(all) - 1)
		bad["9999_broken.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE half(x); INSERT INTO nope VALUES(1);`)}
		if _, err := Open(context.Background(), p, bad, quiet); err == nil {
			t.Fatal("a broken migration must fail the upgrade")
		}
		back, err := Open(context.Background(), p, base, quiet)
		if err != nil {
			t.Fatalf("database unreadable after a failed upgrade: %v", err)
		}
		defer back.Close()
		var value string
		if err := back.QueryRow(`SELECT value FROM settings WHERE key='upgrade'`).Scan(&value); err != nil || value != `{"ok":true}` {
			t.Fatalf("data damaged by a failed migration: %v %q", err, value)
		}
	})
}
