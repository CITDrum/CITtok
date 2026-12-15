package httpapp

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/CITDrum/CITtok/internal/admin"
	"github.com/CITDrum/CITtok/internal/db"
	"github.com/CITDrum/CITtok/internal/video"
)

func (s *Server) adminHome(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		s.render(w, r, http.StatusOK, "login", pageData{Title: "Admin"})
		return
	}
	vs, err := s.Videos.ListForReview(r.Context())
	if err != nil {
		s.serverError(w, "review queue", err)
		return
	}
	reported, err := s.Videos.ListReportedVisible(r.Context())
	if err != nil {
		s.serverError(w, "reported videos", err)
		return
	}
	for _, v := range append(append([]*video.Video{}, vs...), reported...) {
		if v.ReportReasons, err = s.Videos.OpenReportReasons(r.Context(), v.ID); err != nil {
			s.serverError(w, "report reasons", err)
			return
		}
	}
	counts, err := s.Videos.CountByStatus(r.Context())
	if err != nil {
		s.serverError(w, "count videos", err)
		return
	}
	s.render(w, r, http.StatusOK, "admin", pageData{
		Title: "Needs review", IsAdmin: true, Videos: vs, Reported: reported, Counts: counts,
		Passthrough: s.Worker.Passthrough(), AutoPublish: s.Worker.AutoPublish,
	})
}

var listStatuses = map[string]bool{
	video.StatusApproved: true, video.StatusRejected: true, video.StatusRemoved: true,
	video.StatusProcessing: true, video.StatusFailed: true,
}

func (s *Server) adminList(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if !listStatuses[status] {
		status = video.StatusApproved
	}
	vs, err := s.Videos.List(r.Context(), status, 0, 500, "")
	if err != nil {
		s.serverError(w, "list videos", err)
		return
	}
	counts, err := s.Videos.CountByStatus(r.Context())
	if err != nil {
		s.serverError(w, "count videos", err)
		return
	}
	s.render(w, r, http.StatusOK, "admin_list", pageData{
		Title: "All videos", IsAdmin: true, Videos: vs, Counts: counts, Status: status,
	})
}

func (s *Server) editForm(w http.ResponseWriter, r *http.Request) {
	v, err := s.Videos.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, video.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, "get video", err)
		return
	}
	if err := s.Videos.FillCounts(r.Context(), []*video.Video{v}, ""); err != nil {
		s.serverError(w, "counts", err)
		return
	}
	s.renderEdit(w, r, http.StatusOK, v, map[string]string{
		"saved": "Saved.", "dismissed": "Reports dismissed.",
		"subs_saved": "Subtitles saved.", "subs_removed": "Subtitles removed.",
	}[r.URL.Query().Get("notice")], "")
}

// renderEdit shows the admin's edit page for v.
func (s *Server) renderEdit(w http.ResponseWriter, r *http.Request, status int, v *video.Video, notice, msg string) {
	var err error
	if v.ReportReasons, err = s.Videos.OpenReportReasons(r.Context(), v.ID); err != nil {
		s.serverError(w, "report reasons", err)
		return
	}
	s.render(w, r, status, "edit", pageData{Title: "Edit video", IsAdmin: true, Video: v, Notice: notice, Error: msg})
}

func (s *Server) saveDetails(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	title := strings.TrimSpace(r.PostFormValue("title"))
	caption := strings.TrimSpace(r.PostFormValue("caption"))
	nickname := strings.TrimSpace(r.PostFormValue("nickname"))
	v, err := s.Videos.Get(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	fail := func(msg string) {
		v.Title, v.Caption, v.Nickname = title, caption, nickname
		s.render(w, r, http.StatusBadRequest, "edit", pageData{Title: "Edit video", IsAdmin: true, Video: v, Error: msg})
	}
	if utf8.RuneCountInString(title) > maxTitleLen || utf8.RuneCountInString(caption) > maxCaptionLen ||
		utf8.RuneCountInString(nickname) > maxNicknameLen {
		fail("Title is limited to 80 characters, caption to 300 and nickname to 30.")
		return
	}
	if err := s.Videos.UpdateDetails(r.Context(), v.ID, title, caption, nickname); err != nil {
		s.serverError(w, "update details", err)
		return
	}
	http.Redirect(w, r, "/admin/videos/"+v.ID+"?notice=saved", http.StatusSeeOther)
}

// Admin actions and the status each one sets.
var actions = map[string]string{
	"approve": video.StatusApproved,
	"reject":  video.StatusRejected,
	"remove":  video.StatusRemoved,
	"restore": video.StatusApproved,
	"review":  video.StatusPending,
}

func (s *Server) changeStatus(w http.ResponseWriter, r *http.Request) {
	status, ok := actions[r.PostFormValue("action")]
	if !ok {
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	id := strings.ToUpper(r.PathValue("id"))
	err := s.Videos.SetStatus(r.Context(), id, status, r.PostFormValue("note"))
	if errors.Is(err, video.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, "set status", err)
		return
	}
	http.Redirect(w, r, adminNext(r), http.StatusSeeOther)
}

// adminNext is where to go after an admin action: the form's "next" field
// if it is an admin page, otherwise the review queue.
func adminNext(r *http.Request) string {
	next := r.PostFormValue("next")
	if next == "" || !strings.HasPrefix(next, "/admin") || strings.HasPrefix(next, "//") {
		return "/admin"
	}
	return next
}

// dismissReports keeps a video up and clears its reports.
func (s *Server) dismissReports(w http.ResponseWriter, r *http.Request) {
	err := s.Videos.DismissReports(r.Context(), r.PathValue("id"))
	if errors.Is(err, video.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, "dismiss reports", err)
		return
	}
	http.Redirect(w, r, adminNext(r), http.StatusSeeOther)
}

const auditPageSize = 100

// auditLog shows every admin action and automatic moderation event, newest
// first, optionally for one video.
func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := strings.ToUpper(strings.TrimSpace(q.Get("video")))
	if len(filter) > 16 {
		filter = filter[:16]
	}
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	entries, err := db.ListAudit(r.Context(), s.DB, filter, before, auditPageSize)
	if err != nil {
		s.serverError(w, "audit log", err)
		return
	}
	counts, err := s.Videos.CountByStatus(r.Context())
	if err != nil {
		s.serverError(w, "count videos", err)
		return
	}
	d := pageData{Title: "Activity log", IsAdmin: true, Audit: entries, Filter: filter, Counts: counts}
	if len(entries) == auditPageSize {
		d.NextAuditID = entries[len(entries)-1].ID
	}
	s.render(w, r, http.StatusOK, "audit", d)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.Limiter.Allow(clientIP(r)) {
		s.render(w, r, http.StatusTooManyRequests, "login",
			pageData{Title: "Admin", Error: "Too many attempts. Wait 15 minutes and try again."})
		return
	}
	err := s.Admin.CheckPasscode(r.Context(), r.PostFormValue("passcode"))
	switch {
	case errors.Is(err, admin.ErrWrongPasscode):
		s.render(w, r, http.StatusUnauthorized, "login", pageData{Title: "Admin", Error: "Wrong passcode."})
		return
	case errors.Is(err, admin.ErrNoPasscode):
		s.render(w, r, http.StatusServiceUnavailable, "login",
			pageData{Title: "Admin", Error: "No passcode is set yet. Run `cittok init` on the server."})
		return
	case err != nil:
		s.serverError(w, "check passcode", err)
		return
	}
	token, expires, err := s.Admin.NewSession(r.Context())
	if err != nil {
		s.serverError(w, "new session", err)
		return
	}
	if err := db.Audit(r.Context(), s.DB, "signed_in", "", clientIP(r)); err != nil {
		s.Log.Error("audit sign-in", "err", err)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", Expires: expires,
		HttpOnly: true, Secure: s.Cfg.SecureCookies, SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.Admin.EndSession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.Cfg.SecureCookies, SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
