package httpapp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/CITDrum/CITtok/internal/backup"
	"github.com/CITDrum/CITtok/internal/db"
	"github.com/CITDrum/CITtok/internal/video"
)

// DiskInfo describes the data folder's disk for the admin pages.
type DiskInfo struct {
	Free, Total int64
	MinFree     int64 // uploads are refused below this
	WarnFree    int64 // the admin is warned below this
}

// Low reports whether free space is below the warning level.
func (d DiskInfo) Low() bool { return d.Total > 0 && d.Free < d.WarnFree }

// Full reports whether uploads are being refused.
func (d DiskInfo) Full() bool { return d.Total > 0 && d.Free < d.MinFree }

// UsedPercent is how full the disk is, 0 to 100.
func (d DiskInfo) UsedPercent() int {
	if d.Total <= 0 {
		return 0
	}
	return int(100 - d.Free*100/d.Total)
}

// FreeText and TotalText format the sizes.
func (d DiskInfo) FreeText() string  { return fmtBytes(d.Free) }
func (d DiskInfo) TotalText() string { return fmtBytes(d.Total) }

func (s *Server) disk() DiskInfo {
	d := DiskInfo{MinFree: s.Cfg.MinFreeDiskMB << 20, WarnFree: s.Cfg.WarnFreeDiskMB << 20}
	free, total, err := video.DiskSpace(s.Cfg.DataDir)
	if err == nil {
		d.Free, d.Total = int64(free), int64(total)
	}
	return d
}

// FolderUse is the space one part of the data folder takes.
type FolderUse struct {
	Name, Note string
	Files      int
	Bytes      int64
}

// SizeText formats Bytes.
func (f FolderUse) SizeText() string { return fmtBytes(f.Bytes) }

func folderUse(dir string) (files int, bytes int64) {
	filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		if info, err := e.Info(); err == nil {
			files++
			bytes += info.Size()
		}
		return nil
	})
	return
}

// SystemInfo is everything on the System page.
type SystemInfo struct {
	Version       string
	Disk          DiskInfo
	Folders       []FolderUse
	DataDir       string
	BackupDir     string
	BackupOnDisk  bool // backups are on the same disk as the videos
	BackupKeep    int
	Backups       []backup.Info
	LastBackup    *backup.Info
	BackupRunning string // "full" or "db" while a backup runs
	BackupError   string
	QueueLength   int
	Uploading     int
	FFmpeg        string
	Screening     string // the screening program, or "" when off
	MinutesLeft   int    // rough minutes of video that still fit
	PurgeCount    int    // removed/rejected/failed videos with files still on disk
	PurgeBytes    int64  // their size
}

// BackupAge is how long ago the last backup was, for the page.
func (i SystemInfo) BackupAge() string {
	if i.LastBackup == nil {
		return ""
	}
	return fmtAgo(i.LastBackup.At)
}

// BackupStale reports whether the last backup is more than 8 days old.
func (i SystemInfo) BackupStale() bool {
	return i.LastBackup == nil || time.Since(i.LastBackup.At) > 8*24*time.Hour
}

func (s *Server) systemInfo(ctx context.Context) SystemInfo {
	info := SystemInfo{
		Version: s.Version, Disk: s.disk(), DataDir: s.Cfg.DataDir,
		BackupDir: s.Cfg.BackupPath(), BackupKeep: s.Cfg.BackupKeep,
		LastBackup: backup.Last(ctx, s.DB), FFmpeg: s.Worker.FFmpeg,
	}
	if s.Worker.Screen != nil && len(s.Worker.Screen.Command) > 0 {
		info.Screening = s.Worker.Screen.Command[0]
	}
	notes := map[string]string{
		"media":   "converted videos",
		"thumbs":  "thumbnails",
		"subs":    "subtitles",
		"uploads": "uploads waiting for conversion, and unfinished uploads",
	}
	var mediaBytes int64
	for _, name := range []string{"media", "thumbs", "subs", "uploads"} {
		n, b := folderUse(filepath.Join(s.Cfg.DataDir, name))
		if name == "media" {
			mediaBytes = b
		}
		info.Folders = append(info.Folders, FolderUse{Name: name, Note: notes[name], Files: n, Bytes: b})
	}
	if st, err := os.Stat(s.Cfg.DBPath()); err == nil {
		info.Folders = append(info.Folders, FolderUse{Name: "cittok.db", Note: "database", Files: 1, Bytes: st.Size()})
	}
	bn, bb := folderUse(info.BackupDir)
	info.Folders = append(info.Folders, FolderUse{Name: "backups", Note: info.BackupDir, Files: bn, Bytes: bb})
	info.Backups, _ = backup.List(info.BackupDir)
	if len(info.Backups) > 10 {
		info.Backups = info.Backups[:10]
	}
	info.BackupOnDisk = sameDisk(s.Cfg.DataDir, info.BackupDir)

	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE state IN ('queued', 'running')`).Scan(&info.QueueLength)
	s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM upload_sessions`).Scan(&info.Uploading)

	// Estimate how many minutes of video still fit, from the average size
	// per minute of what is already stored (or 8 MB a minute to start).
	var seconds float64
	s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(duration_s), 0) FROM videos WHERE media_file <> ''`).Scan(&seconds)
	perMinute := float64(8e6)
	if seconds > 60 && mediaBytes > 0 {
		perMinute = float64(mediaBytes) / (seconds / 60)
	}
	if room := info.Disk.Free - info.Disk.MinFree; room > 0 {
		info.MinutesLeft = int(float64(room) / perMinute)
	}

	ids, b, _ := s.Videos.PurgeCandidates(ctx)
	info.PurgeCount, info.PurgeBytes = len(ids), b

	s.backupMu.Lock()
	info.BackupRunning, info.BackupError = s.backupRunning, s.backupErr
	s.backupMu.Unlock()
	return info
}

// sameDisk reports whether two folders are on the same filesystem, judged
// by matching free and total space (good enough for a warning).
func sameDisk(a, b string) bool {
	if strings.HasPrefix(filepath.Clean(b)+string(filepath.Separator), filepath.Clean(a)+string(filepath.Separator)) {
		return true
	}
	fa, ta, err1 := video.DiskSpace(a)
	fb, tb, err2 := video.DiskSpace(b)
	if err2 != nil { // backup folder doesn't exist yet: check its parent
		fb, tb, err2 = video.DiskSpace(filepath.Dir(b))
	}
	return err1 == nil && err2 == nil && ta == tb && (fa/(1<<24)) == (fb/(1<<24))
}

func (s *Server) systemPage(w http.ResponseWriter, r *http.Request) {
	counts, err := s.Videos.CountByStatus(r.Context())
	if err != nil {
		s.serverError(w, "count videos", err)
		return
	}
	info := s.systemInfo(r.Context())
	notice := map[string]string{
		"backup-started": "Backup started. This page refreshes until it finishes.",
		"backup-busy":    "A backup is already running.",
	}[r.URL.Query().Get("notice")]
	if f := r.URL.Query().Get("freed"); f != "" {
		n, _ := strconv.ParseInt(f, 10, 64)
		notice = "Deleted the files of removed and rejected videos: " + fmtBytes(n) + " freed."
	}
	s.render(w, r, http.StatusOK, "system", pageData{
		Title: "System", IsAdmin: true, Counts: counts, System: &info, Notice: notice,
	})
}

// startBackup runs a backup in the background so the page does not hang
// while gigabytes of video are copied.
func (s *Server) startBackup(w http.ResponseWriter, r *http.Request) {
	kind := "full"
	if r.PostFormValue("kind") == "db" {
		kind = "db"
	}
	s.backupMu.Lock()
	if s.backupRunning != "" {
		s.backupMu.Unlock()
		http.Redirect(w, r, "/admin/system?notice=backup-busy", http.StatusSeeOther)
		return
	}
	s.backupRunning, s.backupErr = kind, ""
	s.backupMu.Unlock()

	go func() {
		ctx := s.BaseCtx
		if ctx == nil {
			ctx = context.Background()
		}
		info, err := backup.Create(ctx, s.DB, backup.Options{
			DataDir: s.Cfg.DataDir, OutDir: s.Cfg.BackupPath(), Keep: s.Cfg.BackupKeep,
			DatabaseOnly: kind == "db", Version: s.Version,
		})
		s.backupMu.Lock()
		defer s.backupMu.Unlock()
		s.backupRunning = ""
		if err != nil {
			s.Log.Error("backup", "err", err)
			s.backupErr = err.Error()
			if errors.Is(err, backup.ErrBusy) {
				s.backupErr = "Another backup (probably the nightly one) is already running."
			}
			return
		}
		s.Log.Info("backup written", "file", info.Path, "files", info.Files, "took", info.Took)
	}()
	http.Redirect(w, r, "/admin/system?notice=backup-started", http.StatusSeeOther)
}

// downloadBackup serves one backup file from the backup folder.
func (s *Server) downloadBackup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !backup.ValidName(name) {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(s.Cfg.BackupPath(), name)
	if _, err := os.Stat(p); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	http.ServeFile(w, r, p)
}

// RunMaintenance runs housekeeping until ctx ends: it deletes abandoned
// uploads and warns (in the log and the activity log) when disk space runs low.
func (s *Server) RunMaintenance(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	warned := false
	for {
		if n, err := s.cleanStaleUploads(); err != nil {
			s.Log.Error("clean uploads", "err", err)
		} else if n > 0 {
			s.Log.Info("deleted abandoned uploads", "count", n)
		}
		d := s.disk()
		switch {
		case d.Low() && !warned:
			warned = true
			msg := fmt.Sprintf("%s free of %s", d.FreeText(), d.TotalText())
			s.Log.Warn("disk space low", "free", d.FreeText(), "total", d.TotalText(), "data_dir", s.Cfg.DataDir)
			if err := db.Audit(ctx, s.DB, "disk_low", "", msg); err != nil && ctx.Err() == nil {
				s.Log.Error("audit", "err", err)
			}
		case warned && d.Free > d.WarnFree+d.WarnFree/10:
			warned = false
			db.Audit(ctx, s.DB, "disk_ok", "", fmt.Sprintf("%s free", d.FreeText()))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// deleteFiles deletes one removed, rejected or failed video's files.
func (s *Server) deleteFiles(w http.ResponseWriter, r *http.Request) {
	_, err := s.Videos.DeleteFiles(r.Context(), strings.ToUpper(r.PathValue("id")),
		s.Worker.MediaDir(), s.Worker.ThumbDir(), s.Worker.UploadDir())
	if errors.Is(err, video.ErrNotFound) {
		http.Error(w, "Only removed, rejected or failed videos can be deleted for good.", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.serverError(w, "delete files", err)
		return
	}
	http.Redirect(w, r, adminNext(r), http.StatusSeeOther)
}

// purgeAll deletes the files of every removed, rejected and failed video.
func (s *Server) purgeAll(w http.ResponseWriter, r *http.Request) {
	ids, _, err := s.Videos.PurgeCandidates(r.Context())
	if err != nil {
		s.serverError(w, "purge", err)
		return
	}
	var freed int64
	for _, id := range ids {
		n, err := s.Videos.DeleteFiles(r.Context(), id, s.Worker.MediaDir(), s.Worker.ThumbDir(), s.Worker.UploadDir())
		freed += n
		if err != nil {
			s.Log.Error("delete files", "video", id, "err", err)
		}
	}
	http.Redirect(w, r, fmt.Sprintf("/admin/system?freed=%d", freed), http.StatusSeeOther)
}
