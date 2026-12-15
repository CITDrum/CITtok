package httpapp

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/CITDrum/CITtok/internal/video"
)

// Resumable uploads. The browser sends a big video in chunks; if the
// connection drops or the page is reloaded, it asks the server how much
// arrived and carries on from there.
//
//	POST /upload/sessions            title, caption, nickname, filename, size, type -> {token, offset, chunk}
//	GET  /upload/sessions/{token}    -> {offset, size}
//	PUT  /upload/sessions/{token}?offset=N   body: the next bytes -> {offset}
//	POST /upload/sessions/{token}/finish     -> {url} of the status page
//
// The plain form post to /upload still works without JavaScript.

const (
	chunkSize    = 8 << 20  // what the browser is told to send per request
	maxChunkSize = 64 << 20 // the most the server accepts in one request
	// sessionMaxAge: unfinished uploads untouched this long are deleted.
	sessionMaxAge = 48 * time.Hour
)

type uploadSession struct {
	Token, VisitorID, Ext    string
	Size                     int64
	Title, Caption, Nickname string
	CreatedAt, UpdatedAt     int64
}

func (s *Server) resumePath(token string) string {
	return filepath.Join(s.Worker.UploadDir(), token+".resume")
}

// subsPendingPath holds subtitles sent with a resumable upload until the
// video itself has arrived.
func (s *Server) subsPendingPath(token string) string {
	return filepath.Join(s.Worker.UploadDir(), token+".resume-vtt")
}

// uploadLock serialises requests for one upload so two chunks never write
// at the same time.
func (s *Server) uploadLock(token string) func() {
	m, _ := s.uploadLocks.LoadOrStore(token, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeJSONBody(w, map[string]any{"error": msg})
}

// checkDetails validates the title, caption and nickname, returning a
// message for the student or "".
func (s *Server) checkDetails(title, caption, nickname string) string {
	switch {
	case utf8.RuneCountInString(title) > maxTitleLen:
		return "The title is too long (80 characters max)."
	case utf8.RuneCountInString(caption) > maxCaptionLen:
		return "The caption is too long (300 characters max)."
	case utf8.RuneCountInString(nickname) > maxNicknameLen:
		return "The nickname is too long (30 characters max)."
	}
	if s.Filter.Blocked(title, caption, nickname) != "" {
		return "Please keep it school appropriate: remove the blocked word from your title, caption or nickname."
	}
	return ""
}

// uploadExt picks the stored extension for a file name and content type,
// or "" if it isn't a video.
func uploadExt(filename, contentType string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if videoExts[ext] {
		return ext
	}
	if strings.HasPrefix(contentType, "video/") {
		return ".mp4"
	}
	return ""
}

// spaceError returns a message if storing need more bytes would take the
// disk below the configured minimum.
func (s *Server) spaceError(need int64) string {
	free, err := video.FreeBytes(s.Worker.UploadDir())
	if err != nil {
		return ""
	}
	min := uint64(s.Cfg.MinFreeDiskMB) * 1024 * 1024
	if free < min {
		return "The server is almost out of storage. Ask the admin to free up space."
	}
	if need > 0 && uint64(need) > free-min {
		return fmt.Sprintf("This video is %s, but the server only has room for %s more. Ask the admin to free up space.",
			fmtBytes(need), fmtBytes(int64(free-min)))
	}
	return ""
}

func (s *Server) startUpload(w http.ResponseWriter, r *http.Request) {
	title := strings.TrimSpace(r.PostFormValue("title"))
	caption := strings.TrimSpace(r.PostFormValue("caption"))
	nickname := strings.TrimSpace(r.PostFormValue("nickname"))
	size, _ := strconv.ParseInt(r.PostFormValue("size"), 10, 64)
	ext := uploadExt(r.PostFormValue("filename"), r.PostFormValue("type"))

	if size <= 0 {
		jsonError(w, http.StatusBadRequest, "Choose a video file to upload.")
		return
	}
	if ext == "" {
		jsonError(w, http.StatusBadRequest, "That file isn't a video. Choose an MP4, MOV or WebM file.")
		return
	}
	if msg := s.checkDetails(title, caption, nickname); msg != "" {
		jsonError(w, http.StatusBadRequest, msg)
		return
	}
	var subs []byte
	if f, hdr, err := r.FormFile("subtitles"); err == nil {
		var msg string
		subs, msg = s.readSubtitles(f, hdr.Filename)
		f.Close()
		if msg != "" {
			jsonError(w, http.StatusBadRequest, msg)
			return
		}
	}
	if msg := s.spaceError(size); msg != "" {
		jsonError(w, http.StatusInsufficientStorage, msg)
		return
	}
	if !s.isAdmin(r) && (!s.Uploads.Allow(visitorID(r)) || !allowByIP(s.UploadsIP, r)) {
		jsonError(w, http.StatusTooManyRequests, "You've uploaded a lot in the last hour. Try again later.")
		return
	}

	b := make([]byte, 18)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	now := time.Now().Unix()
	if _, err := s.DB.ExecContext(r.Context(),
		`INSERT INTO upload_sessions (token, visitor_id, ext, size, title, caption, nickname, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		token, visitorID(r), ext, size, title, caption, nickname, now, now); err != nil {
		s.Log.Error("start upload", "err", err)
		jsonError(w, http.StatusInternalServerError, "Something went wrong. Please try again.")
		return
	}
	f, err := os.OpenFile(s.resumePath(token), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		s.Log.Error("start upload", "err", err)
		jsonError(w, http.StatusInternalServerError, "Something went wrong. Please try again.")
		return
	}
	f.Close()
	if subs != nil {
		// Kept beside the upload until it finishes.
		if err := os.WriteFile(s.subsPendingPath(token), subs, 0o640); err != nil {
			s.Log.Error("start upload: subtitles", "err", err)
		}
	}
	writeJSON(w, map[string]any{"token": token, "offset": 0, "size": size, "chunk": chunkSize})
}

// getSession loads an upload for the current browser, or writes a 404.
func (s *Server) getSession(w http.ResponseWriter, r *http.Request) (*uploadSession, bool) {
	var u uploadSession
	err := s.DB.QueryRowContext(r.Context(),
		`SELECT token, visitor_id, ext, size, title, caption, nickname, created_at, updated_at
		 FROM upload_sessions WHERE token = ?`, r.PathValue("token")).
		Scan(&u.Token, &u.VisitorID, &u.Ext, &u.Size, &u.Title, &u.Caption, &u.Nickname, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && u.VisitorID != visitorID(r)) {
		jsonError(w, http.StatusNotFound, "That upload has expired. Please start again.")
		return nil, false
	}
	if err != nil {
		s.Log.Error("get upload", "err", err)
		jsonError(w, http.StatusInternalServerError, "Something went wrong. Please try again.")
		return nil, false
	}
	return &u, true
}

// received is how many bytes of an upload are on disk.
func (s *Server) received(token string) (int64, error) {
	st, err := os.Stat(s.resumePath(token))
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

func (s *Server) uploadOffset(w http.ResponseWriter, r *http.Request) {
	u, ok := s.getSession(w, r)
	if !ok {
		return
	}
	defer s.uploadLock(u.Token)()
	n, err := s.received(u.Token)
	if err != nil {
		jsonError(w, http.StatusNotFound, "That upload has expired. Please start again.")
		return
	}
	writeJSON(w, map[string]any{"offset": n, "size": u.Size, "chunk": chunkSize})
}

func (s *Server) uploadChunk(w http.ResponseWriter, r *http.Request) {
	u, ok := s.getSession(w, r)
	if !ok {
		return
	}
	defer s.uploadLock(u.Token)()
	have, err := s.received(u.Token)
	if err != nil {
		jsonError(w, http.StatusNotFound, "That upload has expired. Please start again.")
		return
	}
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset != have {
		// The browser is out of step (for example a chunk arrived but its
		// reply was lost). Tell it where to carry on from.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		writeJSONBody(w, map[string]any{"offset": have, "size": u.Size})
		return
	}
	if msg := s.spaceError(u.Size - have); msg != "" {
		jsonError(w, http.StatusInsufficientStorage, msg)
		return
	}
	f, err := os.OpenFile(s.resumePath(u.Token), os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		jsonError(w, http.StatusNotFound, "That upload has expired. Please start again.")
		return
	}
	// Bytes that arrive before a dropped connection are kept: the browser
	// asks for the offset and sends only the rest.
	limit := u.Size - have
	if limit > maxChunkSize {
		limit = maxChunkSize
	}
	n, copyErr := io.Copy(f, io.LimitReader(r.Body, limit))
	var extra [1]byte
	tooMuch := copyErr == nil && n == limit && u.Size-have == limit && readsMore(r.Body, extra[:])
	cerr := f.Close()
	if tooMuch {
		os.Truncate(s.resumePath(u.Token), have)
		jsonError(w, http.StatusBadRequest, "The upload sent more data than expected. Please start again.")
		return
	}
	s.DB.ExecContext(r.Context(), `UPDATE upload_sessions SET updated_at = ? WHERE token = ?`, time.Now().Unix(), u.Token)
	if copyErr != nil || cerr != nil {
		jsonError(w, http.StatusBadRequest, "The connection dropped. Retrying.")
		return
	}
	writeJSON(w, map[string]any{"offset": have + n, "size": u.Size})
}

func readsMore(r io.Reader, buf []byte) bool {
	n, _ := r.Read(buf)
	return n > 0
}

func (s *Server) finishUpload(w http.ResponseWriter, r *http.Request) {
	u, ok := s.getSession(w, r)
	if !ok {
		return
	}
	defer s.uploadLock(u.Token)()
	have, err := s.received(u.Token)
	if err != nil {
		jsonError(w, http.StatusNotFound, "That upload has expired. Please start again.")
		return
	}
	if have != u.Size {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		writeJSONBody(w, map[string]any{"offset": have, "size": u.Size, "error": "The upload isn't finished yet."})
		return
	}
	id := video.NewID()
	final := filepath.Join(s.Worker.UploadDir(), id+u.Ext)
	if err := os.Rename(s.resumePath(u.Token), final); err != nil {
		s.Log.Error("finish upload", "err", err)
		jsonError(w, http.StatusInternalServerError, "Something went wrong. Please try again.")
		return
	}
	v := &video.Video{ID: id, Title: u.Title, Caption: u.Caption, Nickname: u.Nickname,
		FileSize: u.Size, UploaderID: u.VisitorID}
	if err := s.Videos.Create(r.Context(), v); err != nil {
		os.Remove(final)
		s.Log.Error("create video", "err", err)
		jsonError(w, http.StatusInternalServerError, "Something went wrong. Please try again.")
		return
	}
	if subs, err := os.ReadFile(s.subsPendingPath(u.Token)); err == nil {
		if err := s.Videos.SaveSubtitles(r.Context(), id, s.Worker.SubsDir(), subs, "subtitles_added", "with upload"); err != nil {
			s.Log.Error("save subtitles", "video", id, "err", err)
		}
		os.Remove(s.subsPendingPath(u.Token))
	}
	s.DB.ExecContext(r.Context(), `DELETE FROM upload_sessions WHERE token = ?`, u.Token)
	s.uploadLocks.Delete(u.Token)
	s.Worker.Wake()
	writeJSON(w, map[string]any{"id": id, "url": "/status/" + id})
}

// cancelUpload deletes an unfinished upload.
func (s *Server) cancelUpload(w http.ResponseWriter, r *http.Request) {
	u, ok := s.getSession(w, r)
	if !ok {
		return
	}
	defer s.uploadLock(u.Token)()
	os.Remove(s.resumePath(u.Token))
	os.Remove(s.subsPendingPath(u.Token))
	s.DB.ExecContext(r.Context(), `DELETE FROM upload_sessions WHERE token = ?`, u.Token)
	writeJSON(w, map[string]any{"ok": true})
}

// cleanStaleUploads deletes unfinished uploads nobody has touched for
// sessionMaxAge, and .resume files with no upload row.
func (s *Server) cleanStaleUploads() (int, error) {
	cutoff := time.Now().Add(-sessionMaxAge).Unix()
	rows, err := s.DB.Query(`SELECT token FROM upload_sessions WHERE updated_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	var stale []string
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			stale = append(stale, t)
		}
	}
	rows.Close()
	for _, t := range stale {
		unlock := s.uploadLock(t)
		os.Remove(s.resumePath(t))
		os.Remove(s.subsPendingPath(t))
		s.DB.Exec(`DELETE FROM upload_sessions WHERE token = ?`, t)
		unlock()
		s.uploadLocks.Delete(t)
	}
	// Orphaned files, e.g. from a crash between the two steps above.
	matches, _ := filepath.Glob(filepath.Join(s.Worker.UploadDir(), "*.resume"))
	for _, m := range matches {
		token := strings.TrimSuffix(filepath.Base(m), ".resume")
		var n int
		s.DB.QueryRow(`SELECT COUNT(*) FROM upload_sessions WHERE token = ?`, token).Scan(&n)
		if st, err := os.Stat(m); n == 0 && err == nil && time.Since(st.ModTime()) > time.Hour {
			os.Remove(m)
			os.Remove(s.subsPendingPath(token))
			stale = append(stale, token)
		}
	}
	return len(stale), nil
}

// fmtBytes formats a size like "1.4 GB" (decimal units, like disk vendors).
func fmtBytes(n int64) string {
	switch {
	case n >= 1e12:
		return fmt.Sprintf("%.1f TB", float64(n)/1e12)
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.0f MB", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.0f KB", float64(n)/1e3)
	}
	return fmt.Sprintf("%d bytes", n)
}
