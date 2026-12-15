// Package backup writes and restores CITtok backups: one .tar file holding a
// consistent snapshot of the SQLite database plus the converted videos and
// thumbnails. Videos are already compressed, so the archive is not.
package backup

import (
	"archive/tar"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/CITDrum/CITtok/internal/db"
)

const (
	prefix       = "cittok-backup-"
	suffix       = ".tar"
	manifestName = "cittok-backup.txt"
	lockName     = ".backup.lock"
	// SettingKey holds a JSON Info about the last successful backup.
	SettingKey = "last_backup"
)

// ErrBusy means another backup is already running.
var ErrBusy = errors.New("another backup is already running")

// Options controls one backup run.
type Options struct {
	DataDir string // the CITtok data folder
	OutDir  string // where backup files are written
	// Keep is how many backup files to keep in OutDir; older ones are
	// deleted after a successful backup. 0 keeps everything.
	Keep int
	// DatabaseOnly skips videos and thumbnails, for a small, quick backup.
	DatabaseOnly bool
	Version      string
}

// Info describes one finished backup.
type Info struct {
	Path         string    `json:"path"`
	Size         int64     `json:"size"`
	Files        int       `json:"files"`
	DatabaseOnly bool      `json:"database_only"`
	At           time.Time `json:"at"`
	Took         string    `json:"took"`
}

// Name is the backup's file name.
func (i Info) Name() string { return filepath.Base(i.Path) }

// Create writes a new backup of d and the media folders into o.OutDir. It is
// safe to run while CITtok is serving: SQLite's VACUUM INTO takes a
// consistent snapshot without blocking writers for long.
func Create(ctx context.Context, d *sql.DB, o Options) (*Info, error) {
	start := time.Now()
	if err := os.MkdirAll(o.OutDir, 0o750); err != nil {
		return nil, err
	}
	unlock, err := lock(o.OutDir)
	if err != nil {
		return nil, err
	}
	defer unlock()

	stamp := start.Format("20060102-150405")
	name := prefix + stamp
	if o.DatabaseOnly {
		name += "-db"
	}
	final := filepath.Join(o.OutDir, name+suffix)
	tmp := final + ".part"
	snap := filepath.Join(o.OutDir, ".snapshot-"+stamp+".db")
	os.Remove(snap)
	defer os.Remove(snap)
	if _, err := d.ExecContext(ctx, `VACUUM INTO ?`, snap); err != nil {
		return nil, fmt.Errorf("snapshot database: %w", err)
	}

	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	tw := tar.NewWriter(f)
	manifest := fmt.Sprintf("CITtok backup\ncreated: %s\nversion: %s\ndatabase_only: %t\n",
		start.Format(time.RFC3339), o.Version, o.DatabaseOnly)
	if err := addBytes(tw, manifestName, []byte(manifest), start); err != nil {
		return nil, err
	}
	if err := addFile(tw, snap, "cittok.db"); err != nil {
		return nil, err
	}
	files := 1
	if !o.DatabaseOnly {
		for _, dir := range []string{"media", "thumbs", "subs"} {
			n, err := addDir(ctx, tw, filepath.Join(o.DataDir, dir), dir)
			if err != nil {
				return nil, err
			}
			files += n
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return nil, err
	}
	ok = true

	info := &Info{Path: final, Files: files, DatabaseOnly: o.DatabaseOnly, At: start,
		Took: time.Since(start).Round(time.Second).String()}
	if st, err := os.Stat(final); err == nil {
		info.Size = st.Size()
	}
	if b, err := json.Marshal(info); err == nil {
		db.SetSetting(ctx, d, SettingKey, string(b))
	}
	db.Audit(ctx, d, "backup_created", "", fmt.Sprintf("%s (%d files)", info.Name(), files))
	if o.Keep > 0 {
		Prune(o.OutDir, o.Keep)
	}
	return info, nil
}

// Last returns the last successful backup recorded in the database, or nil.
func Last(ctx context.Context, d *sql.DB) *Info {
	v, ok, err := db.GetSetting(ctx, d, SettingKey)
	if err != nil || !ok {
		return nil
	}
	var i Info
	if json.Unmarshal([]byte(v), &i) != nil {
		return nil
	}
	return &i
}

// List returns the backup files in dir, newest first.
func List(dir string) ([]Info, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, e := range ents {
		if !ValidName(e.Name()) {
			continue
		}
		st, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Info{Path: filepath.Join(dir, e.Name()), Size: st.Size(), At: st.ModTime(),
			DatabaseOnly: strings.HasSuffix(e.Name(), "-db"+suffix)})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name() > out[b].Name() })
	return out, nil
}

// ValidName reports whether name looks like a backup file this package wrote.
func ValidName(name string) bool {
	return strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix) &&
		!strings.ContainsAny(name, `/\`) && name == filepath.Base(name)
}

// Prune deletes all but the newest keep backups in dir.
func Prune(dir string, keep int) (removed []string) {
	all, err := List(dir)
	if err != nil {
		return nil
	}
	for i, b := range all {
		if i >= keep {
			if os.Remove(b.Path) == nil {
				removed = append(removed, b.Name())
			}
		}
	}
	return removed
}

// lock makes sure only one backup runs at a time across processes (the web
// button and a nightly timer). A lock older than a day is treated as stale.
func lock(dir string) (func(), error) {
	p := filepath.Join(dir, lockName)
	for i := 0; i < 2; i++ {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { os.Remove(p) }, nil
		}
		st, serr := os.Stat(p)
		if serr == nil && time.Since(st.ModTime()) > 24*time.Hour {
			os.Remove(p)
			continue
		}
		break
	}
	return nil, ErrBusy
}

func addBytes(tw *tar.Writer, name string, b []byte, mod time.Time) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o640, Size: int64(len(b)), ModTime: mod,
		Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err := tw.Write(b)
	return err
}

func addFile(tw *tar.Writer, src, name string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o640, Size: st.Size(), ModTime: st.ModTime(),
		Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err = io.CopyN(tw, f, st.Size())
	return err
}

// addDir adds the regular files directly inside dir (not unfinished .part
// files). A file deleted while the backup runs is skipped.
func addDir(ctx context.Context, tw *tar.Writer, dir, name string) (int, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range ents {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		if !e.Type().IsRegular() || strings.HasSuffix(e.Name(), ".part") {
			continue
		}
		err := addFile(tw, filepath.Join(dir, e.Name()), path.Join(name, e.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// RestoreOptions controls a restore.
type RestoreOptions struct {
	Archive string
	DataDir string
	// Force replaces an existing database. The old one is kept beside it as
	// cittok.db.before-restore-<time>.
	Force bool
}

// Restore unpacks a backup into the data folder. CITtok must be stopped.
// Videos already in the data folder that are not in the backup are left
// alone. It returns the number of files restored.
func Restore(o RestoreOptions) (int, error) {
	f, err := os.Open(o.Archive)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != manifestName {
		return 0, errors.New("that file is not a CITtok backup")
	}

	dbPath := filepath.Join(o.DataDir, "cittok.db")
	if _, err := os.Stat(dbPath); err == nil {
		if !o.Force {
			return 0, fmt.Errorf("%s already has a database; stop CITtok, then run restore again with -force to replace it", o.DataDir)
		}
		stamp := time.Now().Format("20060102-150405")
		for _, ext := range []string{"", "-wal", "-shm"} {
			if _, err := os.Stat(dbPath + ext); err == nil {
				if err := os.Rename(dbPath+ext, dbPath+ext+".before-restore-"+stamp); err != nil {
					return 0, err
				}
			}
		}
	}
	for _, dir := range []string{"", "media", "thumbs", "subs", "uploads"} {
		if err := os.MkdirAll(filepath.Join(o.DataDir, dir), 0o750); err != nil {
			return 0, err
		}
	}

	n := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return n, fmt.Errorf("read backup: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		dest, ok := safeDest(o.DataDir, hdr.Name)
		if !ok {
			continue
		}
		if err := writeFile(dest, tr); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// safeDest maps an archive entry to a path in the data folder, allowing only
// the database and files directly inside media/, thumbs/ and subs/.
func safeDest(dataDir, name string) (string, bool) {
	name = path.Clean(name)
	if name == "cittok.db" {
		return filepath.Join(dataDir, name), true
	}
	dir, file := path.Split(name)
	if (dir != "media/" && dir != "thumbs/" && dir != "subs/") || file == "" || file == "." || file == ".." ||
		strings.ContainsAny(file, `/\:`) {
		return "", false
	}
	return filepath.Join(dataDir, strings.TrimSuffix(dir, "/"), file), true
}

func writeFile(dest string, r io.Reader) error {
	tmp := dest + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}
