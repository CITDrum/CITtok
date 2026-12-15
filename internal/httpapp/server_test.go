package httpapp

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CITDrum/CITtok/internal/config"
	"github.com/CITDrum/CITtok/internal/db"
	"github.com/CITDrum/CITtok/internal/video"
)

func newTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	cfg := config.Defaults()
	cfg.DataDir = t.TempDir()
	d, err := db.Open(context.Background(), filepath.Join(cfg.DataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := video.NewWorker(d, cfg.DataDir, cfg.FFmpeg, cfg.FFprobe, log)
	s, err := New(cfg, d, w, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Admin.SetPasscode(context.Background(), "letmein123"); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func TestPublicPages(t *testing.T) {
	_, ts := newTestServer(t)
	for _, path := range []string{"/", "/feed", "/healthz", "/static/style.css", "/static/app.js", "/admin", "/upload"} {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d", path, res.StatusCode)
		}
	}
}

func TestLoginFlow(t *testing.T) {
	_, ts := newTestServer(t)
	c := &http.Client{CheckRedirect: noRedirect}

	res, err := c.PostForm(ts.URL+"/admin/login", url.Values{"passcode": {"wrong-pass"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong passcode status = %d", res.StatusCode)
	}

	res, err = c.PostForm(ts.URL+"/admin/login", url.Values{"passcode": {"letmein123"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status = %d", res.StatusCode)
	}
	var cookie *http.Cookie
	for _, ck := range res.Cookies() {
		if ck.Name == sessionCookie {
			cookie = ck
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie missing or weak: %+v", cookie)
	}

	req, _ := http.NewRequest("GET", ts.URL+"/admin", nil)
	req.AddCookie(cookie)
	res, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), "Needs review") || !strings.Contains(string(body), "Nothing needs review") {
		t.Fatal("signed-in admin page not shown")
	}
}

func TestCrossSitePostRefused(t *testing.T) {
	_, ts := newTestServer(t)
	req, _ := http.NewRequest("POST", ts.URL+"/admin/login", strings.NewReader("passcode=letmein123"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site POST status = %d, want 403", res.StatusCode)
	}
}

func TestLoginRateLimited(t *testing.T) {
	s, ts := newTestServer(t)
	s.Limiter.Max = 2
	var last int
	for i := 0; i < 3; i++ {
		res, err := http.PostForm(ts.URL+"/admin/login", url.Values{"passcode": {"nope-nope"}})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		last = res.StatusCode
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("third attempt status = %d, want 429", last)
	}
}
