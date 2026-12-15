package video

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Worker converts uploads one at a time. If ffmpeg is unavailable it runs in
// passthrough mode: browser-playable files are kept as they are.
type Worker struct {
	DB      *sql.DB
	DataDir string
	FFmpeg  string // resolved path, or "" for passthrough
	FFprobe string // resolved path, or ""
	Log     *slog.Logger
	// AutoPublish puts processed videos straight into the feed instead of
	// the admin's review queue.
	AutoPublish bool

	wake chan struct{}
}

// NewWorker resolves the ffmpeg tools and returns a worker.
func NewWorker(d *sql.DB, dataDir, ffmpeg, ffprobe string, log *slog.Logger) *Worker {
	w := &Worker{DB: d, DataDir: dataDir, Log: log, wake: make(chan struct{}, 1)}
	if p, err := exec.LookPath(ffmpeg); err == nil {
		w.FFmpeg = p
	}
	if p, err := exec.LookPath(ffprobe); err == nil {
		w.FFprobe = p
	}
	return w
}

// Passthrough reports whether videos are stored without conversion.
func (w *Worker) Passthrough() bool { return w.FFmpeg == "" }

// UploadDir is where raw uploads wait for conversion.
func (w *Worker) UploadDir() string { return filepath.Join(w.DataDir, "uploads") }

// MediaDir holds processed videos.
func (w *Worker) MediaDir() string { return filepath.Join(w.DataDir, "media") }

// ThumbDir holds poster images.
func (w *Worker) ThumbDir() string { return filepath.Join(w.DataDir, "thumbs") }

// Wake asks the worker to check the queue now.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run processes jobs until ctx ends. Jobs left running by a crash are retried.
func (w *Worker) Run(ctx context.Context) {
	if w.Passthrough() {
		w.Log.Warn("ffmpeg not found: uploads will be stored without conversion; only MP4 and WebM files will play")
	}
	if _, err := w.DB.ExecContext(ctx, `UPDATE jobs SET state = 'queued' WHERE state = 'running'`); err != nil {
		w.Log.Error("reset jobs", "err", err)
	}
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		for w.runOne(ctx) {
		}
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-tick.C:
		}
	}
}

// runOne processes the oldest queued job. It reports whether it found one.
func (w *Worker) runOne(ctx context.Context) bool {
	var jobID int64
	var videoID string
	err := w.DB.QueryRowContext(ctx,
		`SELECT id, video_id FROM jobs WHERE state = 'queued' ORDER BY id LIMIT 1`).Scan(&jobID, &videoID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			w.Log.Error("next job", "err", err)
		}
		return false
	}
	now := time.Now().Unix()
	w.DB.ExecContext(ctx, `UPDATE jobs SET state = 'running', attempts = attempts + 1, updated_at = ? WHERE id = ?`, now, jobID)

	start := time.Now()
	res, err := w.process(ctx, videoID)
	if ctx.Err() != nil {
		return false // shutting down; the job is retried on the next start
	}
	now = time.Now().Unix()
	if err != nil {
		w.Log.Error("convert video", "video", videoID, "err", err)
		w.DB.ExecContext(ctx, `UPDATE jobs SET state = 'failed', error = ?, updated_at = ? WHERE id = ?`, err.Error(), now, jobID)
		w.DB.ExecContext(ctx, `UPDATE videos SET status = ? WHERE id = ? AND status = ?`, StatusFailed, videoID, StatusProcessing)
		return true
	}
	next := StatusPending
	if w.AutoPublish {
		next = StatusApproved
	}
	w.DB.ExecContext(ctx,
		`UPDATE videos SET status = ?, duration_s = ?, width = ?, height = ?, file_size = ?,
		 media_file = ?, thumb_file = ?, mime_type = ? WHERE id = ? AND status = ?`,
		next, res.duration, res.width, res.height, res.size, res.media, res.thumb, res.mime, videoID, StatusProcessing)
	w.DB.ExecContext(ctx, `UPDATE jobs SET state = 'done', updated_at = ? WHERE id = ?`, now, jobID)
	w.Log.Info("video processed", "video", videoID, "status", next, "took", time.Since(start).Round(time.Second))
	return true
}

type result struct {
	media, thumb, mime string
	duration           float64
	width, height      int
	size               int64
}

func (w *Worker) process(ctx context.Context, id string) (*result, error) {
	raw, err := findRaw(w.UploadDir(), id)
	if err != nil {
		return nil, err
	}
	if w.Passthrough() {
		return w.passthrough(ctx, id, raw)
	}

	out := filepath.Join(w.MediaDir(), id+".mp4")
	tmp := out + ".part"
	// Short side at most 720 px, H.264 + AAC, moov atom first for fast start.
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", raw,
		"-map", "0:v:0", "-map", "0:a:0?",
		"-vf", "scale=w='if(gt(iw,ih),-2,min(720,iw))':h='if(gt(iw,ih),min(720,ih),-2)'",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "26", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "96k",
		"-movflags", "+faststart", "-f", "mp4", tmp}
	if err := w.run(ctx, w.FFmpeg, args...); err != nil {
		os.Remove(tmp)
		return nil, fmt.Errorf("transcode: %w", err)
	}
	if err := os.Rename(tmp, out); err != nil {
		return nil, err
	}
	r := &result{media: filepath.Base(out), mime: "video/mp4"}
	if info, err := os.Stat(out); err == nil {
		r.size = info.Size()
	}
	if w.FFprobe != "" {
		r.duration, r.width, r.height, _ = w.probe(ctx, out)
	}
	r.thumb = w.thumbnail(ctx, id, out, r.duration)
	os.Remove(raw)
	return r, nil
}

// passthrough keeps a browser-playable upload as it is.
func (w *Worker) passthrough(ctx context.Context, id, raw string) (*result, error) {
	ext := strings.ToLower(filepath.Ext(raw))
	mime := map[string]string{".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".mov": "video/mp4"}[ext]
	if mime == "" {
		return nil, fmt.Errorf("ffmpeg is not installed and %s files cannot be played without conversion; upload MP4 or WebM, or install ffmpeg", ext)
	}
	out := filepath.Join(w.MediaDir(), id+ext)
	if err := os.Rename(raw, out); err != nil {
		return nil, err
	}
	r := &result{media: filepath.Base(out), mime: mime}
	if info, err := os.Stat(out); err == nil {
		r.size = info.Size()
	}
	if w.FFprobe != "" {
		r.duration, r.width, r.height, _ = w.probe(ctx, out)
	}
	return r, nil
}

func (w *Worker) thumbnail(ctx context.Context, id, video string, duration float64) string {
	at := 1.0
	if duration > 0 && duration < 2 {
		at = duration / 2
	}
	out := filepath.Join(w.ThumbDir(), id+".jpg")
	err := w.run(ctx, w.FFmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-ss", strconv.FormatFloat(at, 'f', 2, 64), "-i", video,
		"-frames:v", "1", "-vf", "scale=360:-2", "-q:v", "4", out)
	if err != nil {
		w.Log.Warn("thumbnail", "video", id, "err", err)
		return ""
	}
	return filepath.Base(out)
}

func (w *Worker) probe(ctx context.Context, file string) (dur float64, width, height int, err error) {
	cmd := exec.CommandContext(ctx, w.FFprobe, "-v", "error", "-print_format", "json",
		"-show_format", "-show_streams", file)
	outb, err := cmd.Output()
	if err != nil {
		return 0, 0, 0, err
	}
	var p struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(outb, &p); err != nil {
		return 0, 0, 0, err
	}
	dur, _ = strconv.ParseFloat(p.Format.Duration, 64)
	for _, s := range p.Streams {
		if s.CodecType == "video" {
			return dur, s.Width, s.Height, nil
		}
	}
	return dur, 0, 0, nil
}

func (w *Worker) run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 500 {
			msg = msg[len(msg)-500:]
		}
		return fmt.Errorf("%w: %s", err, msg)
	}
	return nil
}

func findRaw(dir, id string) (string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, id+".*"))
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("upload file for %s is missing", id)
	}
	return matches[0], nil
}
