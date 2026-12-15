package db

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
)

func TestOpenMigratesIdempotently(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")

	d, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()

	// Reopening must not re-run migrations.
	d, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	files, _ := fs.Glob(migrationFS, "migrations/*.sql")
	if n != len(files) {
		t.Fatalf("schema_migrations rows = %d, want %d", n, len(files))
	}
	for _, table := range []string{"videos", "reactions", "reports", "admin_sessions", "settings", "audit_log", "jobs"} {
		var c int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&c); err != nil || c != 1 {
			t.Errorf("table %s missing (err=%v)", table, err)
		}
	}
}

func TestReactionEmojiConstraint(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	if _, err := d.Exec(`INSERT INTO videos (id, created_at) VALUES ('v1', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO reactions VALUES ('v1', 'visitor', '🔥', 0)`); err != nil {
		t.Fatalf("allowed emoji rejected: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO reactions VALUES ('v1', 'visitor', '💩', 0)`); err == nil {
		t.Fatal("disallowed emoji accepted")
	}
}

func TestSettings(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	if _, ok, _ := GetSetting(ctx, d, "k"); ok {
		t.Fatal("unset key reported as set")
	}
	SetSetting(ctx, d, "k", "a")
	SetSetting(ctx, d, "k", "b")
	if v, ok, err := GetSetting(ctx, d, "k"); err != nil || !ok || v != "b" {
		t.Fatalf("got %q %v %v, want b", v, ok, err)
	}
}
