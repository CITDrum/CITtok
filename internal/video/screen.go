package video

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ScreenFlagExit is the exit code a screening command uses to say "hold this
// video for the admin". Exit 0 means it looks fine; anything else is an error.
const ScreenFlagExit = 10

// Screener runs an optional outside program on every new video, so a
// school can plug in an image-safety model without CITtok carrying one.
//
// The program is started with the paths of a few JPEG frames from the video
// as its arguments, and these environment variables:
//
//	CITTOK_VIDEO_ID     the video code
//	CITTOK_VIDEO_FILE   the converted video file
//	CITTOK_TITLE, CITTOK_CAPTION, CITTOK_NICKNAME
//
// It exits 0 to publish the video, or 10 to hold it in the admin's Needs
// review queue; the first line it prints is shown to the admin as the
// reason. If it fails, times out or exits with any other code, the video is
// held too, so a broken screener never lets a video through unchecked.
type Screener struct {
	Command []string      // program and fixed arguments
	Frames  int           // frames to pass, spread across the video
	Timeout time.Duration // for one video, frames included
}

// Check screens one video. It returns whether to hold it, and why.
func (sc *Screener) Check(ctx context.Context, w *Worker, id, file string, duration float64) (bool, string) {
	if len(sc.Command) == 0 {
		return false, ""
	}
	ctx, cancel := context.WithTimeout(ctx, sc.Timeout)
	defer cancel()

	dir, err := os.MkdirTemp(w.UploadDir(), id+"-screen-")
	if err != nil {
		return true, "Automatic screening couldn't run: " + err.Error()
	}
	defer os.RemoveAll(dir)

	var frames []string
	if !w.Passthrough() {
		n := sc.Frames
		if n < 1 {
			n = 1
		}
		for i := 1; i <= n; i++ {
			at := 0.5
			if duration > 0 {
				at = duration * float64(i) / float64(n+1)
			}
			out := filepath.Join(dir, fmt.Sprintf("frame-%02d.jpg", i))
			err := w.run(ctx, w.FFmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-y",
				"-ss", strconv.FormatFloat(at, 'f', 2, 64), "-i", file,
				"-frames:v", "1", "-vf", "scale='min(640,iw)':-2", "-q:v", "3", out)
			if err == nil {
				frames = append(frames, out)
			}
			if ctx.Err() != nil {
				break
			}
		}
	}

	var title, caption, nickname string
	w.DB.QueryRowContext(ctx, `SELECT title, caption, nickname FROM videos WHERE id = ?`, id).
		Scan(&title, &caption, &nickname)

	cmd := exec.CommandContext(ctx, sc.Command[0], append(append([]string{}, sc.Command[1:]...), frames...)...)
	cmd.Env = append(os.Environ(),
		"CITTOK_VIDEO_ID="+id, "CITTOK_VIDEO_FILE="+file,
		"CITTOK_TITLE="+title, "CITTOK_CAPTION="+caption, "CITTOK_NICKNAME="+nickname)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()

	reason := firstLine(stdout.String())
	var exit *exec.ExitError
	switch {
	case err == nil:
		return false, ""
	case errors.As(err, &exit) && exit.ExitCode() == ScreenFlagExit && ctx.Err() == nil:
		if reason == "" {
			reason = "Flagged by automatic screening"
		}
		w.Log.Info("video held by screening", "video", id, "reason", reason)
		return true, reason
	case ctx.Err() == context.DeadlineExceeded:
		w.Log.Warn("screening timed out", "video", id, "after", sc.Timeout)
		return true, "Automatic screening timed out, so a person should check this one"
	}
	if ctx.Err() != nil {
		return false, "" // shutting down; the caller notices
	}
	msg := firstLine(stderr.String())
	if msg == "" {
		msg = err.Error()
	}
	w.Log.Error("screening failed", "video", id, "err", err, "stderr", strings.TrimSpace(stderr.String()))
	return true, "Automatic screening failed (" + msg + "), so a person should check this one"
}

func firstLine(s string) string {
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		if t := strings.TrimSpace(sc.Text()); t != "" {
			if len(t) > 200 {
				t = strings.ToValidUTF8(t[:200], "")
			}
			return t
		}
	}
	return ""
}
