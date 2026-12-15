package httpapp

import (
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/CITDrum/CITtok/internal/video"
)

// Subtitles (captions for the hard of hearing, or translations). A video
// has at most one subtitle file, stored as WebVTT in subs/<id>.vtt and shown
// as a <track> by the player. The uploader (from the same browser) and the
// admin can add, replace or remove it.

// readSubtitles reads an uploaded .srt or .vtt part and returns it as
// WebVTT, or a message for the student.
func (s *Server) readSubtitles(part io.Reader, filename string) ([]byte, string) {
	if ext := strings.ToLower(filepath.Ext(filename)); !video.SubtitleExts[ext] {
		return nil, "Subtitles must be an .srt or .vtt file."
	}
	b, err := io.ReadAll(io.LimitReader(part, video.MaxSubtitleBytes+1))
	if err != nil {
		return nil, "The subtitle file didn't arrive. Please try again."
	}
	vtt, text, err := video.ToWebVTT(b)
	if err != nil {
		return nil, err.Error()
	}
	if s.Filter.Blocked(text) != "" {
		return nil, "Please keep it school appropriate: the subtitles have a blocked word in them."
	}
	return vtt, ""
}

// canEditSubtitles: the admin, or the browser that uploaded the video.
func (s *Server) canEditSubtitles(r *http.Request, v *video.Video) bool {
	if s.isAdmin(r) {
		return true
	}
	return v.UploaderID != "" && v.UploaderID == visitorID(r) &&
		v.Status != video.StatusRemoved && v.Status != video.StatusFailed
}

// subtitlesDone answers a subtitle change: JSON for the upload page's
// script; otherwise back to the admin's edit page or My uploads, with msg
// shown as an error if it is not "".
func (s *Server) subtitlesDone(w http.ResponseWriter, r *http.Request, v *video.Video, notice, msg string) {
	admin := s.isAdmin(r)
	switch {
	case wantsJSON(r) && msg != "":
		jsonError(w, http.StatusBadRequest, msg)
	case wantsJSON(r):
		writeJSON(w, map[string]any{"ok": true})
	case msg == "" && admin:
		http.Redirect(w, r, "/admin/videos/"+v.ID+"?notice="+notice, http.StatusSeeOther)
	case msg == "":
		http.Redirect(w, r, "/mine?notice="+notice, http.StatusSeeOther)
	case admin:
		s.renderEdit(w, r, http.StatusBadRequest, v, "", msg)
	default:
		vs, _ := s.Videos.ListByUploader(r.Context(), visitorID(r))
		s.render(w, r, http.StatusBadRequest, "mine", pageData{Title: "My uploads", Videos: vs, Error: msg})
	}
}

func (s *Server) addSubtitles(w http.ResponseWriter, r *http.Request) {
	v, err := s.Videos.Get(r.Context(), r.PathValue("id"))
	if err != nil || !s.canEditSubtitles(r, v) {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, video.MaxSubtitleBytes+64<<10)
	if err := r.ParseMultipartForm(video.MaxSubtitleBytes + 64<<10); err != nil {
		s.subtitlesDone(w, r, v, "", "That subtitle file is too big (1 MB max).")
		return
	}
	f, hdr, err := r.FormFile("subtitles")
	if err != nil {
		s.subtitlesDone(w, r, v, "", "Choose an .srt or .vtt subtitle file.")
		return
	}
	defer f.Close()
	vtt, msg := s.readSubtitles(f, hdr.Filename)
	if msg != "" {
		s.subtitlesDone(w, r, v, "", msg)
		return
	}
	who := "by uploader"
	if s.isAdmin(r) {
		who = "by admin"
	}
	if err := s.Videos.SaveSubtitles(r.Context(), v.ID, s.Worker.SubsDir(), vtt, "subtitles_added", who); err != nil {
		s.serverError(w, "save subtitles", err)
		return
	}
	s.subtitlesDone(w, r, v, "subs_saved", "")
}

func (s *Server) removeSubtitles(w http.ResponseWriter, r *http.Request) {
	v, err := s.Videos.Get(r.Context(), r.PathValue("id"))
	if err != nil || !s.canEditSubtitles(r, v) {
		http.NotFound(w, r)
		return
	}
	who := "by uploader"
	if s.isAdmin(r) {
		who = "by admin"
	}
	if err := s.Videos.RemoveSubtitles(r.Context(), v.ID, s.Worker.SubsDir(), who); err != nil {
		s.serverError(w, "remove subtitles", err)
		return
	}
	s.subtitlesDone(w, r, v, "subs_removed", "")
}

// subs serves a video's WebVTT file to anyone who may watch the video.
func (s *Server) subs(w http.ResponseWriter, r *http.Request) {
	v, err := s.Videos.Get(r.Context(), strings.TrimSuffix(r.PathValue("id"), ".vtt"))
	if err != nil || v.SubtitleFile == "" || !s.canView(r, v) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeFile(w, r, filepath.Join(s.Worker.SubsDir(), filepath.Base(v.SubtitleFile)))
}

// subtitlePart is used by the plain (no JavaScript) upload form.
func (s *Server) subtitlePart(part *multipart.Part) ([]byte, string) {
	if part.FileName() == "" {
		return nil, ""
	}
	return s.readSubtitles(part, part.FileName())
}
