// Package httpapp wires HTTP routes, middleware and page rendering.
package httpapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/CITDrum/CITtok/internal/admin"
	"github.com/CITDrum/CITtok/internal/config"
	"github.com/CITDrum/CITtok/internal/db"
	"github.com/CITDrum/CITtok/internal/moderation"
	"github.com/CITDrum/CITtok/internal/video"
	"github.com/CITDrum/CITtok/web"
)

const (
	sessionCookie = "cittok_admin"
	visitorCookie = "cittok_visitor"
)

// Server holds the dependencies for every handler.
type Server struct {
	Cfg     config.Config
	DB      *sql.DB
	Admin   *admin.Store
	Videos  *video.Store
	Worker  *video.Worker
	Filter  *moderation.Filter
	Limiter *admin.Limiter // admin passcode attempts
	Uploads *admin.Limiter // uploads per device
	// UploadsIP backs up Uploads per network address, so clearing cookies
	// does not reset the upload limit.
	UploadsIP *admin.Limiter
	Reacts    *admin.Limiter // reaction taps per device
	Reports   *admin.Limiter // reports per device
	ReportsIP *admin.Limiter // reports per network address
	Log       *slog.Logger
	// Version is shown on the System page.
	Version string
	// BaseCtx ends when the server shuts down; background backups use it.
	BaseCtx context.Context

	uploadLocks   sync.Map // resumable upload token -> *sync.Mutex
	backupMu      sync.Mutex
	backupRunning string // "full" or "db" while a backup started from the web runs
	backupErr     string

	pages    map[string]*template.Template
	assetVer string // changes whenever the embedded CSS or JS changes
}

// New builds a Server and parses its templates.
func New(cfg config.Config, d *sql.DB, worker *video.Worker, log *slog.Logger) (*Server, error) {
	s := &Server{
		Cfg:     cfg,
		DB:      d,
		Admin:   &admin.Store{DB: d, TTL: cfg.SessionTTL.Duration},
		Videos:  &video.Store{DB: d},
		Worker:  worker,
		Filter:  moderation.NewFilter(cfg.BlockedWords),
		Limiter: &admin.Limiter{Max: 10, Window: 15 * time.Minute},
		Uploads: &admin.Limiter{Max: cfg.UploadsPerHour, Window: time.Hour},
		// A few devices can share an address, so the per-address limits are looser.
		UploadsIP: &admin.Limiter{Max: cfg.UploadsPerHour * 4, Window: time.Hour},
		Reacts:    &admin.Limiter{Max: 60, Window: time.Minute},
		Reports:   &admin.Limiter{Max: 10, Window: time.Hour},
		ReportsIP: &admin.Limiter{Max: 30, Window: time.Hour},
		Log:       log,
		pages:     map[string]*template.Template{},
	}
	if worker.Blocked == nil {
		f := s.Filter
		worker.Blocked = func(text string) bool { return f.Blocked(text) != "" }
	}
	funcs := template.FuncMap{
		"emojis":   func() []string { return video.Emojis },
		"duration": fmtDuration,
		"ago":      fmtAgo,
		"unix":     func(t time.Time) int64 { return t.Unix() },
		"list":     func(xs ...string) []string { return xs },
		"reasons":  func() []string { return video.ReportReasons },
		"action":   actionLabel,
		"add":      func(a, b int) int { return a + b },
		"bytes":    fmtBytes,
		"minutes":  fmtMinutes,
		"total": func(m map[string]int) int {
			n := 0
			for _, v := range m {
				n += v
			}
			return n
		},
	}
	h := sha256.New()
	for _, f := range []string{"static/app.js", "static/style.css"} {
		b, _ := fs.ReadFile(web.Static, f)
		h.Write(b)
	}
	s.assetVer = hex.EncodeToString(h.Sum(nil))[:10]
	for _, p := range []string{"gallery", "watch", "feed", "upload", "status", "login", "admin", "admin_list", "edit",
		"report", "mine", "audit", "system", "offline"} {
		t, err := template.New("").Funcs(funcs).ParseFS(web.Templates,
			"templates/layout.html", "templates/"+p+".html")
		if err != nil {
			return nil, err
		}
		s.pages[p] = t
	}
	return s, nil
}

// Handler returns the root HTTP handler with all routes and middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(web.Static, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheFor(time.Hour, http.FileServerFS(static))))
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /manifest.webmanifest", s.manifest)
	mux.HandleFunc("GET /sw.js", s.serviceWorker)
	mux.HandleFunc("GET /offline", s.offline)
	mux.Handle("GET /favicon.ico", http.RedirectHandler("/static/icons/favicon-32.png", http.StatusMovedPermanently))

	// Everyone in the classroom
	mux.HandleFunc("GET /{$}", s.gallery)
	mux.HandleFunc("GET /feed", s.feed)
	mux.HandleFunc("GET /v/{id}", s.watch)
	mux.HandleFunc("GET /upload", s.uploadForm)
	mux.HandleFunc("POST /upload", s.upload)
	mux.HandleFunc("POST /upload/sessions", s.startUpload)
	mux.HandleFunc("GET /upload/sessions/{token}", s.uploadOffset)
	mux.HandleFunc("PUT /upload/sessions/{token}", s.uploadChunk)
	mux.HandleFunc("POST /upload/sessions/{token}/finish", s.finishUpload)
	mux.HandleFunc("DELETE /upload/sessions/{token}", s.cancelUpload)
	mux.HandleFunc("GET /status/{id}", s.status)
	mux.HandleFunc("GET /media/{id}", s.media)
	mux.HandleFunc("GET /thumb/{id}", s.thumb)
	mux.HandleFunc("POST /v/{id}/react", s.react)
	mux.HandleFunc("GET /v/{id}/report", s.reportForm)
	mux.HandleFunc("POST /v/{id}/report", s.report)
	mux.HandleFunc("GET /mine", s.mine)
	mux.HandleFunc("POST /mine/{id}/remove", s.removeMine)
	mux.HandleFunc("GET /subs/{id}", s.subs)
	mux.HandleFunc("POST /v/{id}/subtitles", s.addSubtitles)
	mux.HandleFunc("POST /v/{id}/subtitles/remove", s.removeSubtitles)

	// Admin
	mux.HandleFunc("GET /admin", s.adminHome)
	mux.HandleFunc("POST /admin/login", s.login)
	mux.HandleFunc("POST /admin/logout", s.logout)
	mux.HandleFunc("GET /admin/videos", s.requireAdmin(s.adminList))
	mux.HandleFunc("GET /admin/videos/{id}", s.requireAdmin(s.editForm))
	mux.HandleFunc("POST /admin/videos/{id}", s.requireAdmin(s.saveDetails))
	mux.HandleFunc("POST /admin/videos/{id}/status", s.requireAdmin(s.changeStatus))
	mux.HandleFunc("POST /admin/videos/{id}/dismiss", s.requireAdmin(s.dismissReports))
	mux.HandleFunc("GET /admin/log", s.requireAdmin(s.auditLog))
	mux.HandleFunc("GET /admin/system", s.requireAdmin(s.systemPage))
	mux.HandleFunc("POST /admin/system/backup", s.requireAdmin(s.startBackup))
	mux.HandleFunc("GET /admin/system/backups/{name}", s.requireAdmin(s.downloadBackup))
	mux.HandleFunc("POST /admin/system/purge", s.requireAdmin(s.purgeAll))
	mux.HandleFunc("POST /admin/videos/{id}/delete-files", s.requireAdmin(s.deleteFiles))

	return s.securityHeaders(s.sameOrigin(s.visitor(mux)))
}

type pageData struct {
	SiteName string
	AssetVer string
	Title    string
	IsAdmin  bool
	Error    string
	Notice   string

	Videos      []*video.Video
	Reported    []*video.Video // published videos with open reports
	Sort        string
	NextOffset  int
	Audit       []db.AuditEntry
	NextAuditID int64
	Filter      string
	Video       *video.Video
	NextCursor  int64
	Counts      map[string]int
	Status      string
	Passthrough bool
	AutoPublish bool
	Form        map[string]string
	System      *SystemInfo
	Disk        DiskInfo // filled on admin pages for the storage warning
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, d pageData) {
	d.SiteName = s.Cfg.SiteName
	d.AssetVer = s.assetVer
	if r != nil && !d.IsAdmin {
		d.IsAdmin = s.isAdmin(r)
	}
	if d.IsAdmin {
		d.Disk = s.disk()
	}
	var buf bytes.Buffer
	if err := s.pages[page].ExecuteTemplate(&buf, "layout", d); err != nil {
		s.Log.Error("render", "page", page, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

func (s *Server) serverError(w http.ResponseWriter, what string, err error) {
	s.Log.Error(what, "err", err)
	http.Error(w, "Something went wrong. Please try again.", http.StatusInternalServerError)
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.PingContext(r.Context()); err != nil {
		http.Error(w, "db unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}

// ----- visitor identity (a random cookie, not an account) -----

type ctxKey int

const visitorKey ctxKey = 1

func (s *Server) visitor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := ""
		if c, err := r.Cookie(visitorCookie); err == nil && len(c.Value) >= 16 && len(c.Value) <= 64 {
			id = c.Value
		} else {
			b := make([]byte, 16)
			rand.Read(b)
			id = base64.RawURLEncoding.EncodeToString(b)
			http.SetCookie(w, &http.Cookie{
				Name: visitorCookie, Value: id, Path: "/", MaxAge: 365 * 24 * 3600,
				HttpOnly: true, Secure: s.Cfg.SecureCookies, SameSite: http.SameSiteLaxMode,
			})
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), visitorKey, id)))
	})
}

func visitorID(r *http.Request) string {
	v, _ := r.Context().Value(visitorKey).(string)
	return v
}

// ----- admin session -----

func (s *Server) isAdmin(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	ok, err := s.Admin.ValidSession(r.Context(), c.Value)
	if err != nil {
		s.Log.Error("validate session", "err", err)
	}
	return ok
}

func (s *Server) requireAdmin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAdmin(r) {
			http.Redirect(w, r, "/admin", http.StatusSeeOther)
			return
		}
		h(w, r)
	}
}

// ----- middleware -----

// sameOrigin rejects state-changing requests whose Origin (or Referer)
// names a different host, as a CSRF guard alongside SameSite cookies.
func (s *Server) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			src := r.Header.Get("Origin")
			if src == "" {
				src = r.Header.Get("Referer")
			}
			if src != "" {
				u, err := url.Parse(src)
				if err != nil || u.Host != r.Host {
					http.Error(w, "cross-site request refused", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy",
			"default-src 'self'; media-src 'self' blob:; img-src 'self' data:; object-src 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func cacheFor(d time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(d.Seconds())))
		next.ServeHTTP(w, r)
	})
}

// clientIP is the address of the device making the request. When the
// request comes from a reverse proxy on the same machine (a loopback
// address, as in the all-in-one Docker image, where Caddy runs beside
// CITtok), the last X-Forwarded-For entry, which that proxy added, is used
// instead. Only a program on this machine can connect from loopback, so the
// header can't be forged from the network.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			parts := strings.Split(xff[len(xff)-1], ",")
			if fwd := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); fwd != nil {
				return fwd.String()
			}
		}
	}
	return host
}

// allowByIP applies a per-address limit, except for loopback addresses:
// behind a reverse proxy on the same machine that doesn't send
// X-Forwarded-For, every request comes from 127.0.0.1, and one shared limit
// would block the whole class.
func allowByIP(l *admin.Limiter, r *http.Request) bool {
	if ip := net.ParseIP(clientIP(r)); ip != nil && ip.IsLoopback() {
		return true
	}
	return l.Allow(clientIP(r))
}

var actionLabels = map[string]string{
	"uploaded":             "Uploaded",
	"status_approved":      "Published",
	"status_rejected":      "Rejected",
	"status_removed":       "Removed",
	"status_pending":       "Sent to review",
	"edited":               "Edited details",
	"hidden_by_reports":    "Hidden by reports",
	"reports_dismissed":    "Reports dismissed",
	"removed_by_uploader":  "Removed by uploader",
	"passcode_changed":     "Passcode changed",
	"signed_in":            "Admin signed in",
	"backup_created":       "Backup written",
	"disk_low":             "Storage running low",
	"disk_ok":              "Storage OK again",
	"files_deleted":        "Files deleted for good",
	"subtitles_added":      "Subtitles added",
	"subtitles_removed":    "Subtitles removed",
	"flagged_by_screening": "Held by automatic screening",
}

func actionLabel(a string) string {
	if l, ok := actionLabels[a]; ok {
		return l
	}
	return a
}

// ----- template helpers -----

func fmtDuration(sec float64) string {
	if sec <= 0 {
		return ""
	}
	t := int(sec + 0.5)
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}

// fmtMinutes turns a number of minutes into "about 12 hours" style text.
func fmtMinutes(m int) string {
	switch {
	case m < 120:
		return fmt.Sprintf("about %d minutes", m)
	case m < 48*60:
		return fmt.Sprintf("about %d hours", m/60)
	}
	return fmt.Sprintf("about %d days", m/60/24)
}

func fmtAgo(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return t.Format("Jan 2")
	}
}
