// Package httpapp wires HTTP routes, middleware and page rendering.
package httpapp

import (
	"bytes"
	"database/sql"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/CITDrum/CITtok/internal/admin"
	"github.com/CITDrum/CITtok/internal/config"
	"github.com/CITDrum/CITtok/web"
)

const sessionCookie = "cittok_admin"

// Server holds the dependencies for every handler.
type Server struct {
	Cfg     config.Config
	DB      *sql.DB
	Admin   *admin.Store
	Limiter *admin.Limiter
	Log     *slog.Logger

	pages map[string]*template.Template
}

// New builds a Server and parses its templates.
func New(cfg config.Config, d *sql.DB, log *slog.Logger) (*Server, error) {
	s := &Server{
		Cfg:     cfg,
		DB:      d,
		Admin:   &admin.Store{DB: d, TTL: cfg.SessionTTL.Duration},
		Limiter: &admin.Limiter{Max: 10, Window: 15 * time.Minute},
		Log:     log,
		pages:   map[string]*template.Template{},
	}
	for _, p := range []string{"feed", "login", "admin"} {
		t, err := template.ParseFS(web.Templates, "templates/layout.html", "templates/"+p+".html")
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
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /{$}", s.feed)
	mux.HandleFunc("GET /admin", s.adminHome)
	mux.HandleFunc("POST /admin/login", s.login)
	mux.HandleFunc("POST /admin/logout", s.logout)
	return s.securityHeaders(s.sameOrigin(mux))
}

type pageData struct {
	SiteName string
	Title    string
	IsAdmin  bool
	Error    string
}

func (s *Server) render(w http.ResponseWriter, status int, page string, d pageData) {
	d.SiteName = s.Cfg.SiteName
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

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.PingContext(r.Context()); err != nil {
		http.Error(w, "db unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}

func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	s.render(w, http.StatusOK, "feed", pageData{IsAdmin: s.isAdmin(r)})
}

func (s *Server) adminHome(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		s.render(w, http.StatusOK, "login", pageData{Title: "Admin"})
		return
	}
	s.render(w, http.StatusOK, "admin", pageData{Title: "Review queue", IsAdmin: true})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.Limiter.Allow(clientIP(r)) {
		s.render(w, http.StatusTooManyRequests, "login",
			pageData{Title: "Admin", Error: "Too many attempts. Wait 15 minutes and try again."})
		return
	}
	err := s.Admin.CheckPasscode(r.Context(), r.PostFormValue("passcode"))
	switch {
	case errors.Is(err, admin.ErrWrongPasscode):
		s.render(w, http.StatusUnauthorized, "login", pageData{Title: "Admin", Error: "Wrong passcode."})
		return
	case errors.Is(err, admin.ErrNoPasscode):
		s.render(w, http.StatusServiceUnavailable, "login",
			pageData{Title: "Admin", Error: "No passcode is set yet. Run `cittok init` on the server."})
		return
	case err != nil:
		s.Log.Error("check passcode", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	token, expires, err := s.Admin.NewSession(r.Context())
	if err != nil {
		s.Log.Error("new session", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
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

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
