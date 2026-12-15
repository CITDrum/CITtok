package httpapp

import (
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/CITDrum/CITtok/internal/video"
)

const (
	feedPageSize    = 10
	galleryPageSize = 24
	maxTitleLen     = 80
	maxCaptionLen   = 300
	maxNicknameLen  = 30
)

var videoExts = map[string]bool{
	".mp4": true, ".m4v": true, ".mov": true, ".webm": true, ".mkv": true,
	".avi": true, ".3gp": true, ".mpeg": true, ".mpg": true, ".ogv": true,
}

// gallery is the home page: a grid of every published video, newest first,
// or with the most reactions first when sort=top.
func (s *Server) gallery(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	d := pageData{Notice: noticeText(q.Get("notice")), Sort: "new"}
	var err error
	if q.Get("sort") == "top" {
		d.Sort = "top"
		offset, _ := strconv.Atoi(q.Get("offset"))
		if offset < 0 {
			offset = 0
		}
		d.Videos, err = s.Videos.ListTop(r.Context(), offset, galleryPageSize, visitorID(r))
		if len(d.Videos) == galleryPageSize {
			d.NextOffset = offset + galleryPageSize
		}
	} else {
		before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
		d.Videos, err = s.Videos.List(r.Context(), video.StatusApproved, before, galleryPageSize, visitorID(r))
		if len(d.Videos) == galleryPageSize {
			d.NextCursor = d.Videos[len(d.Videos)-1].CreatedAt.Unix()
		}
	}
	if err != nil {
		s.serverError(w, "list gallery", err)
		return
	}
	s.render(w, r, http.StatusOK, "gallery", d)
}

// watch shows one published video with its reactions.
func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	v, err := s.Videos.Get(r.Context(), r.PathValue("id"))
	if err != nil || !s.canView(r, v) {
		http.NotFound(w, r)
		return
	}
	vs := []*video.Video{v}
	if err := s.Videos.FillCounts(r.Context(), vs, visitorID(r)); err != nil {
		s.serverError(w, "reaction counts", err)
		return
	}
	title := v.Title
	if title == "" {
		title = "Video"
	}
	s.render(w, r, http.StatusOK, "watch", pageData{Title: title, Video: v})
}

// feed is the full-screen swipe feed.
func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	vs, err := s.Videos.List(r.Context(), video.StatusApproved, before, feedPageSize, visitorID(r))
	if err != nil {
		s.serverError(w, "list feed", err)
		return
	}
	d := pageData{Videos: vs, Notice: noticeText(r.URL.Query().Get("notice"))}
	if len(vs) == feedPageSize {
		d.NextCursor = vs[len(vs)-1].CreatedAt.Unix()
	}
	s.render(w, r, http.StatusOK, "feed", d)
}

func noticeText(code string) string {
	switch code {
	case "reported":
		return "Thanks. The admin will take a look."
	case "hidden":
		return "Thanks. That video is hidden until the admin reviews it."
	case "removed":
		return "Your video was taken down."
	case "subs_saved":
		return "Subtitles saved."
	case "subs_removed":
		return "Subtitles removed."
	}
	return ""
}

func (s *Server) uploadForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "upload", pageData{Title: "Upload", Form: map[string]string{}})
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	form := map[string]string{}
	fail := func(status int, msg string) {
		s.render(w, r, status, "upload", pageData{Title: "Upload", Error: msg, Form: form})
	}

	if !s.isAdmin(r) && (!s.Uploads.Allow(visitorID(r)) || !allowByIP(s.UploadsIP, r)) {
		fail(http.StatusTooManyRequests, "You've uploaded a lot in the last hour. Try again later.")
		return
	}
	if free, err := video.FreeBytes(s.Worker.UploadDir()); err == nil &&
		free < uint64(s.Cfg.MinFreeDiskMB)*1024*1024 {
		fail(http.StatusInsufficientStorage, "The server is almost out of storage. Ask the admin to free up space.")
		return
	}

	mr, err := r.MultipartReader()
	if err != nil {
		fail(http.StatusBadRequest, "Choose a video file to upload.")
		return
	}
	id := video.NewID()
	var saved string // path of the stored upload
	var size int64
	var subs []byte // WebVTT, if subtitles were attached
	cleanup := func() {
		if saved != "" {
			os.Remove(saved)
		}
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			cleanup()
			fail(http.StatusBadRequest, "The upload was interrupted. Please try again.")
			return
		}
		switch part.FormName() {
		case "title", "caption", "nickname":
			b, _ := io.ReadAll(io.LimitReader(part, 4096))
			form[part.FormName()] = strings.TrimSpace(string(b))
		case "subtitles":
			var msg string
			if subs, msg = s.subtitlePart(part); msg != "" {
				part.Close()
				cleanup()
				fail(http.StatusBadRequest, msg)
				return
			}
		case "file":
			if saved != "" || part.FileName() == "" {
				part.Close()
				continue
			}
			saved, size, err = s.saveUpload(id, part)
			if err != nil {
				cleanup()
				s.Log.Error("save upload", "err", err)
				fail(http.StatusBadRequest, err.Error())
				return
			}
		}
		part.Close()
	}

	switch {
	case saved == "" || size == 0:
		cleanup()
		fail(http.StatusBadRequest, "Choose a video file to upload.")
		return
	case utf8.RuneCountInString(form["title"]) > maxTitleLen:
		cleanup()
		fail(http.StatusBadRequest, "The title is too long (80 characters max).")
		return
	case utf8.RuneCountInString(form["caption"]) > maxCaptionLen:
		cleanup()
		fail(http.StatusBadRequest, "The caption is too long (300 characters max).")
		return
	case utf8.RuneCountInString(form["nickname"]) > maxNicknameLen:
		cleanup()
		fail(http.StatusBadRequest, "The nickname is too long (30 characters max).")
		return
	}
	if word := s.Filter.Blocked(form["title"], form["caption"], form["nickname"]); word != "" {
		cleanup()
		fail(http.StatusBadRequest, "Please keep it school appropriate: remove the blocked word from your title, caption or nickname.")
		return
	}

	v := &video.Video{ID: id, Title: form["title"], Caption: form["caption"], Nickname: form["nickname"],
		FileSize: size, UploaderID: visitorID(r)}
	if err := s.Videos.Create(r.Context(), v); err != nil {
		cleanup()
		s.serverError(w, "create video", err)
		return
	}
	if subs != nil {
		if err := s.Videos.SaveSubtitles(r.Context(), id, s.Worker.SubsDir(), subs, "subtitles_added", "with upload"); err != nil {
			s.Log.Error("save subtitles", "video", id, "err", err)
		}
	}
	s.Worker.Wake()
	http.Redirect(w, r, "/status/"+id, http.StatusSeeOther)
}

// saveUpload streams the file part to uploads/<id><ext>. There is no size limit.
func (s *Server) saveUpload(id string, part *multipart.Part) (string, int64, error) {
	ext := strings.ToLower(filepath.Ext(part.FileName()))
	ct := part.Header.Get("Content-Type")
	if !videoExts[ext] {
		if !strings.HasPrefix(ct, "video/") {
			return "", 0, errors.New("That file isn't a video. Choose an MP4, MOV or WebM file.")
		}
		ext = ".mp4"
	}
	final := filepath.Join(s.Worker.UploadDir(), id+ext)
	tmp := final + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(f, part)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return "", 0, errors.New("The upload was interrupted. Please try again.")
	}
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return "", 0, err
	}
	return final, n, nil
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	v, err := s.Videos.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, video.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, "get video", err)
		return
	}
	s.render(w, r, http.StatusOK, "status", pageData{Title: "Upload status", Video: v})
}

// canView reports whether the requester may load a video's files: anyone
// for published videos, otherwise only the admin and the browser that
// uploaded it.
func (s *Server) canView(r *http.Request, v *video.Video) bool {
	return v.Status == video.StatusApproved || s.isAdmin(r) ||
		(v.UploaderID != "" && v.UploaderID == visitorID(r))
}

func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	v, err := s.Videos.Get(r.Context(), r.PathValue("id"))
	if err != nil || v.MediaFile == "" || !s.canView(r, v) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", v.MimeType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, filepath.Join(s.Worker.MediaDir(), filepath.Base(v.MediaFile)))
}

func (s *Server) thumb(w http.ResponseWriter, r *http.Request) {
	v, err := s.Videos.Get(r.Context(), r.PathValue("id"))
	if err != nil || v.ThumbFile == "" || !s.canView(r, v) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, filepath.Join(s.Worker.ThumbDir(), filepath.Base(v.ThumbFile)))
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	writeJSONBody(w, v)
}

func writeJSONBody(w http.ResponseWriter, v any) {
	json.NewEncoder(w).Encode(v)
}

func (s *Server) react(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.Reacts.Allow(visitorID(r)) {
		http.Error(w, "Slow down a little.", http.StatusTooManyRequests)
		return
	}
	on, err := s.Videos.ToggleReaction(r.Context(), id, visitorID(r), r.PostFormValue("emoji"))
	if errors.Is(err, video.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "That reaction isn't available.", http.StatusBadRequest)
		return
	}
	if wantsJSON(r) {
		counts, err := s.Videos.ReactionCounts(r.Context(), id)
		if err != nil {
			s.serverError(w, "reaction counts", err)
			return
		}
		writeJSON(w, map[string]any{"on": on, "counts": counts})
		return
	}
	http.Redirect(w, r, "/v/"+id, http.StatusSeeOther)
}

// reportForm asks why a video is being reported. With JavaScript on, the
// same choices appear in a pop-up instead.
func (s *Server) reportForm(w http.ResponseWriter, r *http.Request) {
	v, err := s.Videos.Get(r.Context(), r.PathValue("id"))
	if err != nil || v.Status != video.StatusApproved {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, http.StatusOK, "report", pageData{Title: "Report a video", Video: v})
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	if !s.Reports.Allow(visitorID(r)) || !allowByIP(s.ReportsIP, r) {
		http.Error(w, "You've sent a lot of reports. The admin will look at them soon.", http.StatusTooManyRequests)
		return
	}
	reason := video.NormalizeReason(r.PostFormValue("reason"))
	hidden, err := s.Videos.Report(r.Context(), r.PathValue("id"), visitorID(r), reason, s.Cfg.ReportThreshold)
	if errors.Is(err, video.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, "report", err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, map[string]any{"hidden": hidden})
		return
	}
	notice := "reported"
	if hidden {
		notice = "hidden"
	}
	http.Redirect(w, r, "/?notice="+notice, http.StatusSeeOther)
}

// mine lists the videos uploaded from this browser.
func (s *Server) mine(w http.ResponseWriter, r *http.Request) {
	vs, err := s.Videos.ListByUploader(r.Context(), visitorID(r))
	if err != nil {
		s.serverError(w, "my uploads", err)
		return
	}
	s.render(w, r, http.StatusOK, "mine", pageData{
		Title: "My uploads", Videos: vs, Notice: noticeText(r.URL.Query().Get("notice")),
	})
}

// removeMine lets the browser that uploaded a video take it down.
func (s *Server) removeMine(w http.ResponseWriter, r *http.Request) {
	err := s.Videos.RemoveByUploader(r.Context(), r.PathValue("id"), visitorID(r))
	if errors.Is(err, video.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, "remove upload", err)
		return
	}
	http.Redirect(w, r, "/mine?notice=removed", http.StatusSeeOther)
}
