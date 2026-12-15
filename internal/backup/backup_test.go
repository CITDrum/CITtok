package backup

import (
	"archive/tar"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/CITDrum/CITtok/internal/db"
)

func TestBackupAndRestore(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	for _, d := range []string{"media", "thumbs", "subs", "uploads"} {
		os.MkdirAll(filepath.Join(data, d), 0o750)
	}
	d, err := db.Open(ctx, filepath.Join(data, "cittok.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	db.SetSetting(ctx, d, "marker", "before")
	os.WriteFile(filepath.Join(data, "media", "AAAA2222.mp4"), []byte("video bytes"), 0o640)
	os.WriteFile(filepath.Join(data, "media", "BBBB3333.mp4.part"), []byte("half"), 0o640)
	os.WriteFile(filepath.Join(data, "thumbs", "AAAA2222.jpg"), []byte("jpeg"), 0o640)
	os.WriteFile(filepath.Join(data, "subs", "AAAA2222.vtt"), []byte("WEBVTT"), 0o640)

	out := filepath.Join(data, "backups")
	info, err := Create(ctx, d, Options{DataDir: data, OutDir: out, Keep: 2, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if info.Files != 4 {
		t.Fatalf("files = %d, want 4 (db, video, thumb, subtitles)", info.Files)
	}
	if last := Last(ctx, d); last == nil || last.Path != info.Path {
		t.Fatalf("last backup not recorded: %+v", last)
	}

	// Only one backup at a time.
	unlock, err := lock(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Create(ctx, d, Options{DataDir: data, OutDir: out}); err != ErrBusy {
		t.Fatalf("second backup err = %v", err)
	}
	unlock()

	// Restore into an empty folder.
	dest := t.TempDir()
	n, err := Restore(RestoreOptions{Archive: info.Path, DataDir: dest})
	if err != nil || n != 4 {
		t.Fatalf("restore = %d, %v", n, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "media", "AAAA2222.mp4")); string(b) != "video bytes" {
		t.Fatal("video not restored")
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "subs", "AAAA2222.vtt")); string(b) != "WEBVTT" {
		t.Errorf("restored subtitles = %q", b)
	}
	if _, err := os.Stat(filepath.Join(dest, "media", "BBBB3333.mp4.part")); !os.IsNotExist(err) {
		t.Fatal("unfinished file was backed up")
	}
	r, err := db.Open(ctx, filepath.Join(dest, "cittok.db"))
	if err != nil {
		t.Fatal(err)
	}
	if v, _, _ := db.GetSetting(ctx, r, "marker"); v != "before" {
		t.Fatalf("restored setting = %q", v)
	}
	r.Close()

	// Restoring over a database needs -force and keeps the old one.
	if _, err := Restore(RestoreOptions{Archive: info.Path, DataDir: dest}); err == nil {
		t.Fatal("restore over an existing database without force")
	}
	if _, err := Restore(RestoreOptions{Archive: info.Path, DataDir: dest, Force: true}); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(dest, "cittok.db.before-restore-*")); len(m) != 1 {
		t.Fatalf("old database not kept: %v", m)
	}
}

func TestPruneKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"20260101-000000", "20260102-000000", "20260103-000000-db", "20260104-000000"} {
		os.WriteFile(filepath.Join(dir, prefix+n+suffix), nil, 0o640)
	}
	os.WriteFile(filepath.Join(dir, "other.tar"), nil, 0o640)
	removed := Prune(dir, 2)
	if len(removed) != 2 || removed[0] != prefix+"20260102-000000"+suffix {
		t.Fatalf("removed %v", removed)
	}
	if _, err := os.Stat(filepath.Join(dir, "other.tar")); err != nil {
		t.Fatal("pruned a file it didn't write")
	}
}

func TestRestoreRejectsUnsafePaths(t *testing.T) {
	dir := t.TempDir()
	arc := filepath.Join(dir, "evil.tar")
	f, _ := os.Create(arc)
	tw := tar.NewWriter(f)
	add := func(name, body string) {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o640, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	add(manifestName, "CITtok backup\n")
	add("../escape.txt", "x")
	add("media/../../escape2.txt", "x")
	add("/etc/passwd", "x")
	add("media/ok.mp4", "fine")
	tw.Close()
	f.Close()
	data := filepath.Join(dir, "data")
	n, err := Restore(RestoreOptions{Archive: arc, DataDir: data})
	if err != nil || n != 1 {
		t.Fatalf("restore = %d, %v", n, err)
	}
	for _, p := range []string{filepath.Join(dir, "escape.txt"), filepath.Join(dir, "escape2.txt")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s written outside the data folder", p)
		}
	}
	if _, err := Restore(RestoreOptions{Archive: filepath.Join(dir, "missing.tar"), DataDir: data}); err == nil {
		t.Fatal("restored a missing file")
	}
}
