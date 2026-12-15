package video

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/CITDrum/CITtok/internal/db"
)

func TestPassthroughWithoutFFmpeg(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	for _, d := range []string{"uploads", "media", "thumbs"} {
		os.MkdirAll(filepath.Join(dir, d), 0o755)
	}
	d, err := db.Open(ctx, filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := NewWorker(d, dir, "no-such-ffmpeg", "no-such-ffprobe", log)
	if !w.Passthrough() {
		t.Fatal("expected passthrough mode")
	}
	store := &Store{DB: d}

	for _, tc := range []struct {
		ext, want string
	}{{".webm", StatusPending}, {".avi", StatusFailed}} {
		id := NewID()
		os.WriteFile(filepath.Join(w.UploadDir(), id+tc.ext), []byte("data"), 0o644)
		if err := store.Create(ctx, &Video{ID: id}); err != nil {
			t.Fatal(err)
		}
		for w.runOne(ctx) {
		}
		v, _ := store.Get(ctx, id)
		if v.Status != tc.want {
			t.Errorf("%s: status %s, want %s", tc.ext, v.Status, tc.want)
		}
		if tc.want == StatusPending && (v.MediaFile != id+".webm" || v.MimeType != "video/webm") {
			t.Errorf("webm stored wrong: %+v", v)
		}
	}
}

func TestNewID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := NewID()
		if len(id) != 8 || seen[id] {
			t.Fatalf("bad or repeated id %q", id)
		}
		seen[id] = true
	}
}
