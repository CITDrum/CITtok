package httpapp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CITDrum/CITtok/internal/video"
)

// makeClip renders a 2-second test video with ffmpeg, or skips the test.
func makeClip(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "clip.mp4")
	cmd := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=320x568:rate=15",
		"-f", "lavfi", "-i", "sine=frequency=440", "-t", "2", "-shortest", "-c:v", "libx264", "-c:a", "aac", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make clip: %v %s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newClient(t *testing.T) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func uploadBody(t *testing.T, fields map[string]string, filename string, data []byte) (io.Reader, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	if filename != "" {
		fw, _ := mw.CreateFormFile("file", filename)
		fw.Write(data)
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func doUpload(t *testing.T, c *http.Client, base string, fields map[string]string, filename string, data []byte) *http.Response {
	t.Helper()
	body, ct := uploadBody(t, fields, filename, data)
	res, err := c.Post(base+"/upload", ct, body)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func signIn(t *testing.T, base string) *http.Client {
	t.Helper()
	c := newClient(t)
	res, err := c.PostForm(base+"/admin/login", url.Values{"passcode": {"letmein123"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return c
}

func waitStatus(t *testing.T, s *Server, id, want string) *video.Video {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		v, err := s.Videos.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if v.Status == want {
			return v
		}
		if v.Status == video.StatusFailed {
			t.Fatalf("video failed to process")
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("video %s never reached %s", id, want)
	return nil
}

// With require_approval on, uploads wait in the review queue.
func TestUploadApproveReactReport(t *testing.T) {
	clip := makeClip(t)
	s, ts := newTestServer(t)
	s.Worker.AutoPublish = false
	s.Cfg.ReportThreshold = 2
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Worker.Run(ctx)

	student := newClient(t)

	// Upload anonymously with a caption.
	res := doUpload(t, student, ts.URL, map[string]string{"caption": "our science project"}, "clip.mp4", clip)
	res.Body.Close()
	if !strings.Contains(res.Request.URL.Path, "/status/") {
		t.Fatalf("upload did not redirect to status page: %s (%d)", res.Request.URL, res.StatusCode)
	}
	id := strings.TrimPrefix(res.Request.URL.Path, "/status/")

	v := waitStatus(t, s, id, video.StatusPending)
	if v.MediaFile == "" || v.ThumbFile == "" || v.Width == 0 || v.DurationS < 1 {
		t.Fatalf("processed video missing details: %+v", v)
	}
	if _, err := os.Stat(filepath.Join(s.Worker.UploadDir(), id+".mp4")); !os.IsNotExist(err) {
		t.Error("raw upload should be deleted after conversion")
	}

	// Pending videos are invisible to other students, but the uploader's
	// own browser can still play them.
	if r, _ := newClient(t).Get(ts.URL + "/media/" + id); r.StatusCode != http.StatusNotFound {
		t.Fatalf("pending media visible to another student: %d", r.StatusCode)
	}
	if r, _ := student.Get(ts.URL + "/media/" + id); r.StatusCode != http.StatusOK {
		t.Fatalf("uploader can't play their pending video: %d", r.StatusCode)
	}
	if body := get(t, student, ts.URL+"/"); strings.Contains(body, id) {
		t.Fatal("pending video shown in feed")
	}

	// The admin sees it in the queue and approves it.
	adminC := signIn(t, ts.URL)
	if body := get(t, adminC, ts.URL+"/admin"); !strings.Contains(body, id) {
		t.Fatal("pending video not in review queue")
	}
	postForm(t, adminC, ts.URL+"/admin/videos/"+id+"/status", url.Values{"action": {"approve"}})

	if body := get(t, student, ts.URL+"/feed"); !strings.Contains(body, "v-"+id) || !strings.Contains(body, "our science project") {
		t.Fatal("approved video not in feed")
	}
	if r, _ := student.Get(ts.URL + "/media/" + id); r.StatusCode != http.StatusOK || r.Header.Get("Content-Type") != "video/mp4" {
		t.Fatalf("approved media not served: %d %s", r.StatusCode, r.Header.Get("Content-Type"))
	}

	// React twice with the same emoji: on, then off.
	for i, want := range []bool{true, false} {
		data := postJSON(t, student, ts.URL+"/v/"+id+"/react", url.Values{"emoji": {"🔥"}})
		if data["on"] != want {
			t.Fatalf("reaction %d: on=%v want %v", i, data["on"], want)
		}
	}
	if r := postStatus(t, student, ts.URL+"/v/"+id+"/react", url.Values{"emoji": {"💩"}}); r != http.StatusBadRequest {
		t.Fatalf("disallowed emoji status %d", r)
	}

	// Admin edits the details.
	postForm(t, adminC, ts.URL+"/admin/videos/"+id, url.Values{"title": {"Volcano"}, "caption": {"fixed caption"}, "nickname": {""}})
	v, _ = s.Videos.Get(context.Background(), id)
	if v.Title != "Volcano" || v.Caption != "fixed caption" || v.EditedAt == nil {
		t.Fatalf("details not saved: %+v", v)
	}

	// Two reports from different devices hide it again.
	postJSON(t, student, ts.URL+"/v/"+id+"/report", url.Values{})
	data := postJSON(t, newClient(t), ts.URL+"/v/"+id+"/report", url.Values{})
	if data["hidden"] != true {
		t.Fatal("video not hidden after reaching the report threshold")
	}
	if body := get(t, student, ts.URL+"/feed"); strings.Contains(body, "v-"+id) {
		t.Fatal("reported video still in feed")
	}
	if body := get(t, student, ts.URL+"/"); strings.Contains(body, "/v/"+id) {
		t.Fatal("reported video still in gallery")
	}
	if body := get(t, adminC, ts.URL+"/admin"); !strings.Contains(body, "Reported 2×") {
		t.Fatal("review queue does not flag the reported video")
	}
}

// By default, videos are published as soon as they are processed and show
// up in the gallery, on their own page and in the swipe feed.
func TestAutoPublishGalleryAndFeed(t *testing.T) {
	clip := makeClip(t)
	s, ts := newTestServer(t)
	s.Worker.AutoPublish = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Worker.Run(ctx)

	c := newClient(t)
	res := doUpload(t, c, ts.URL, map[string]string{"title": "Lava lamp", "nickname": "kai"}, "clip.mp4", clip)
	res.Body.Close()
	id := strings.TrimPrefix(res.Request.URL.Path, "/status/")
	waitStatus(t, s, id, video.StatusApproved)

	gallery := get(t, c, ts.URL+"/")
	if !strings.Contains(gallery, `href="/v/`+id+`"`) || !strings.Contains(gallery, "Lava lamp") || !strings.Contains(gallery, "/thumb/"+id) {
		t.Fatal("published video not in gallery")
	}
	if page := get(t, c, ts.URL+"/v/"+id); !strings.Contains(page, "/media/"+id) || !strings.Contains(page, "@kai") {
		t.Fatal("video page missing player or nickname")
	}
	if feed := get(t, c, ts.URL+"/feed"); !strings.Contains(feed, "v-"+id) {
		t.Fatal("published video not in swipe feed")
	}
	if r, _ := c.Get(ts.URL + "/v/NOPE1234"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown video page = %d", r.StatusCode)
	}
}

func TestUploadRejectsBlockedWordsAndNonVideo(t *testing.T) {
	_, ts := newTestServer(t)
	c := newClient(t)

	res := doUpload(t, c, ts.URL, map[string]string{"caption": "this is sh1t"}, "clip.mp4", []byte("fake video bytes"))
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "school appropriate") {
		t.Fatalf("blocked word accepted: %d", res.StatusCode)
	}

	res = doUpload(t, c, ts.URL, nil, "notes.txt", []byte("hello"))
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-video accepted: %d", res.StatusCode)
	}

	res = doUpload(t, c, ts.URL, map[string]string{"title": "no file"}, "", nil)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("upload without file accepted: %d", res.StatusCode)
	}
}

func TestUploadRateLimit(t *testing.T) {
	s, ts := newTestServer(t)
	s.Uploads.Max = 1
	c := newClient(t)
	res := doUpload(t, c, ts.URL, nil, "a.mp4", []byte("x"))
	res.Body.Close()
	res = doUpload(t, c, ts.URL, nil, "b.mp4", []byte("x"))
	res.Body.Close()
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second upload status %d, want 429", res.StatusCode)
	}
}

func TestAdminPagesRequireSignIn(t *testing.T) {
	_, ts := newTestServer(t)
	c := &http.Client{CheckRedirect: noRedirect}
	for _, p := range []string{"/admin/videos", "/admin/videos/ABC"} {
		res, err := c.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusSeeOther {
			t.Errorf("GET %s without sign-in = %d", p, res.StatusCode)
		}
	}
	res, _ := c.PostForm(ts.URL+"/admin/videos/ABC/status", url.Values{"action": {"approve"}})
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("approve without sign-in = %d", res.StatusCode)
	}
}

func get(t *testing.T, c *http.Client, u string) string {
	t.Helper()
	res, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func postForm(t *testing.T, c *http.Client, u string, v url.Values) {
	t.Helper()
	res, err := c.PostForm(u, v)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode >= 400 {
		t.Fatalf("POST %s = %d", u, res.StatusCode)
	}
}

func postStatus(t *testing.T, c *http.Client, u string, v url.Values) int {
	t.Helper()
	res, err := c.PostForm(u, v)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func postJSON(t *testing.T, c *http.Client, u string, v url.Values) map[string]any {
	t.Helper()
	req, _ := http.NewRequest("POST", u, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatalf("POST %s: status %d, bad JSON: %v", u, res.StatusCode, err)
	}
	return out
}
