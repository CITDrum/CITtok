package video

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/CITDrum/CITtok/internal/db"
)

// MaxSubtitleBytes is the largest subtitle file accepted. A feature-length
// film's subtitles are about 100 KB.
const MaxSubtitleBytes = 1 << 20

// SubtitleExts are the subtitle file types students can upload.
var SubtitleExts = map[string]bool{".vtt": true, ".srt": true}

// ErrBadSubtitles means a file is not a usable SRT or WebVTT file.
var ErrBadSubtitles = errors.New("That subtitle file couldn't be read. Use an .srt or .vtt file.")

var (
	cueTime = regexp.MustCompile(`^\s*((?:\d+:)?\d{1,2}:\d{2})[,.](\d{1,3})\s*-->\s*((?:\d+:)?\d{1,2}:\d{2})[,.](\d{1,3})(.*)$`)
	// cueTag matches the markup WebVTT and SRT allow inside cue text, so the
	// word filter sees plain words.
	cueTag = regexp.MustCompile(`<[^>]*>|\{[^}]*\}`)
)

// ToWebVTT turns an SRT or WebVTT file into a clean WebVTT file. It also
// returns the cue text on its own, for the word filter. Styles, notes and
// regions in the original are dropped; only timings and text are kept.
func ToWebVTT(data []byte) (vtt []byte, text string, err error) {
	if len(data) > MaxSubtitleBytes {
		return nil, "", errors.New("That subtitle file is too big (1 MB max).")
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		data = []byte(latin1ToUTF8(data))
	}
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\r", "\n"), "\n")

	var out, words strings.Builder
	out.WriteString("WEBVTT\n")
	cues := 0
	for i := 0; i < len(lines); i++ {
		m := cueTime.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		// Keep WebVTT cue settings (position, align) but nothing else after the time.
		settings := strings.TrimSpace(m[5])
		if strings.ContainsAny(settings, "<>") {
			settings = ""
		}
		fmt.Fprintf(&out, "\n%s.%s --> %s.%s", pad(m[1]), padMS(m[2]), pad(m[3]), padMS(m[4]))
		if settings != "" && !strings.HasPrefix(settings, "X1:") { // SRT coordinates aren't valid WebVTT
			out.WriteString(" " + settings)
		}
		out.WriteByte('\n')
		for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" && !cueTime.MatchString(lines[i+1]) {
			i++
			line := strings.ReplaceAll(lines[i], "-->", "→")
			out.WriteString(line + "\n")
			words.WriteString(cueTag.ReplaceAllString(line, " ") + "\n")
		}
		cues++
	}
	if cues == 0 {
		return nil, "", ErrBadSubtitles
	}
	return []byte(out.String()), words.String(), nil
}

// pad makes "1:02:03" or "02:03" into a WebVTT timestamp without the
// fraction, adding a leading zero where SRT files leave it out.
func pad(t string) string {
	parts := strings.Split(t, ":")
	for i, p := range parts {
		if len(p) == 1 {
			parts[i] = "0" + p
		}
	}
	return strings.Join(parts, ":")
}

func padMS(ms string) string {
	for len(ms) < 3 {
		ms += "0"
	}
	return ms
}

func latin1ToUTF8(b []byte) string {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

// SubsDir holds subtitle files.
func (w *Worker) SubsDir() string { return filepath.Join(w.DataDir, "subs") }

// SaveSubtitles writes a video's WebVTT file to dir and records it. action
// is the activity log entry, such as "subtitles_added".
func (s *Store) SaveSubtitles(ctx context.Context, id, dir string, vtt []byte, action, detail string) error {
	v, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	name := v.ID + ".vtt"
	tmp := filepath.Join(dir, name+".part")
	if err := os.WriteFile(tmp, vtt, 0o640); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		os.Remove(tmp)
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE videos SET subtitle_file = ? WHERE id = ?`, name, v.ID); err != nil {
		return err
	}
	return db.Audit(ctx, s.DB, action, v.ID, detail)
}

// RemoveSubtitles deletes a video's subtitle file.
func (s *Store) RemoveSubtitles(ctx context.Context, id, dir, detail string) error {
	v, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if v.SubtitleFile == "" {
		return nil
	}
	os.Remove(filepath.Join(dir, filepath.Base(v.SubtitleFile)))
	if _, err := s.DB.ExecContext(ctx, `UPDATE videos SET subtitle_file = '' WHERE id = ?`, v.ID); err != nil {
		return err
	}
	return db.Audit(ctx, s.DB, "subtitles_removed", v.ID, detail)
}
