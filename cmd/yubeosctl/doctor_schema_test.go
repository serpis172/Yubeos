package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/db"
)

func schemaFixture(t *testing.T) (string, int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "yubeos.db")
	d, err := db.Open(context.Background(), path, db.Migrations(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	latest, err := db.LatestMigration(db.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	return path, latest
}

func TestSchemaCheckMatchesTheBinary(t *testing.T) {
	path, latest := schemaFixture(t)
	got := schemaCheck(context.Background(), path, latest)
	if got.level != "ok" || !strings.Contains(got.detail, "matches") {
		t.Fatalf("matching schema = %+v", got)
	}
}

func TestSchemaCheckRefusesADatabaseFromTheFuture(t *testing.T) {
	path, latest := schemaFixture(t)
	got := schemaCheck(context.Background(), path, latest-1)
	if got.level != "fail" || !strings.Contains(got.detail, "reinstall the newer package") {
		t.Fatalf("future schema = %+v", got)
	}
}

func TestSchemaCheckWarnsBeforeMigrating(t *testing.T) {
	path, latest := schemaFixture(t)
	got := schemaCheck(context.Background(), path, latest+1)
	if got.level != "warn" || !strings.Contains(got.detail, "pre-migrate backup") {
		t.Fatalf("pending migration = %+v", got)
	}
}

func TestSchemaCheckWithoutADatabase(t *testing.T) {
	got := schemaCheck(context.Background(), filepath.Join(t.TempDir(), "missing.db"), 14)
	if got.level != "warn" {
		t.Fatalf("missing database = %+v", got)
	}
}
