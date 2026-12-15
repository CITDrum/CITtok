package httpapp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CITDrum/CITtok/internal/video"
)

const testSRT = "1\n00:00:00,000 --> 00:00:01,500\nHello class\n\n2\n00:00:01,500 --> 00:00:02,000\nBye\n"

// multipartBody builds a form with text fields and named files.
func multipartBody(fields map[string]string, files map[string][2]string) (io.Reader, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	for field, f := range files { // f = {filename, content}
		fw, _ := mw.CreateFormFile(field, f[0])
		fw.Write([]byte(f[1]))
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func postMultipart(t *testing.T, c *http.Client, u string, fields map[string]string, files map[string][2]string, accept string) (*http.Response, string) {
	t.Helper()
	body, ct := multipartBody(fields, files)
	req, _ := http.NewRequest("POST", u, body)
	req.Header.Set("Content-Type", ct)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

// Phase 4: subtitles sent with an upload, shown in the player, and managed
// by the uploader and the admin.
func TestSubtitles(t *testing.T) {
	clip := makeClip(t)
	s, ts := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Worker.AutoPublish = true
	go s.Worker.Run(ctx)
	student, other := newClient(t), newClient(t)

	// Plain form upload (no JavaScript) with an .srt file.
	body, ct := multipartBody(map[string]string{"title": "With subs"},
		map[string][2]string{"subtitles": {"subs.srt", testSRT}, "file": {"clip.mp4", string(clip)}})
	res, err := student.Post(ts.URL+"/upload", ct, body)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	id := strings.TrimPrefix(res.Request.URL.Path, "/status/")
	v := waitStatus(t, s, id, video.StatusApproved)
	if v.SubtitleFile == "" {
		t.Fatal("subtitles not saved")
	}

	res, err = other.Get(ts.URL + "/subs/" + id + ".vtt")
	if err != nil {
		t.Fatal(err)
	}
	vtt, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/vtt") ||
		!strings.Contains(string(vtt), "00:00:00.000 --> 00:00:01.500\nHello class") {
		t.Fatalf("subs = %d %q %q", res.StatusCode, res.Header.Get("Content-Type"), vtt)
	}
	if page := get(t, other, ts.URL+"/v/"+id); !strings.Contains(page, `<track kind="subtitles" src="/subs/`+id+`.vtt"`) {
		t.Error("watch page has no subtitle track")
	}
	if page := get(t, other, ts.URL+"/feed"); !strings.Contains(page, `class="cc on"`) {
		t.Error("feed has no CC button")
	}

	// Someone else can't change them; the uploader can, but not with a blocked word.
	if r, _ := postMultipart(t, other, ts.URL+"/v/"+id+"/subtitles", nil,
		map[string][2]string{"subtitles": {"x.vtt", "WEBVTT\n\n00:00.000 --> 00:01.000\nhacked\n"}}, ""); r.StatusCode != 404 {
		t.Errorf("other browser changing subtitles = %d", r.StatusCode)
	}
	r, msg := postMultipart(t, student, ts.URL+"/v/"+id+"/subtitles", nil,
		map[string][2]string{"subtitles": {"x.vtt", "WEBVTT\n\n00:00.000 --> 00:01.000\nyou are a fucking idiot\n"}}, "application/json")
	if r.StatusCode != 400 || !strings.Contains(msg, "blocked word") {
		t.Errorf("blocked subtitles = %d %s", r.StatusCode, msg)
	}
	r, msg = postMultipart(t, student, ts.URL+"/v/"+id+"/subtitles", nil,
		map[string][2]string{"subtitles": {"notes.txt", "hello"}}, "")
	if r.StatusCode != 400 || !strings.Contains(msg, ".srt or .vtt") {
		t.Errorf("wrong file type = %d", r.StatusCode)
	}
	r, _ = postMultipart(t, student, ts.URL+"/v/"+id+"/subtitles", nil,
		map[string][2]string{"subtitles": {"new.vtt", "WEBVTT\n\n00:00.000 --> 00:01.000\nNew words\n"}}, "")
	if r.Request.URL.Path != "/mine" {
		t.Errorf("uploader replacing subtitles ended at %s", r.Request.URL)
	}
	if got := get(t, other, ts.URL+"/subs/"+id+".vtt"); !strings.Contains(got, "New words") {
		t.Errorf("replaced subtitles = %q", got)
	}

	// The admin removes them; the history shows every change.
	admin := signIn(t, ts.URL)
	if page := get(t, admin, ts.URL+"/admin/videos/"+id); !strings.Contains(page, "Remove subtitles") {
		t.Error("edit page has no subtitle controls")
	}
	postForm(t, admin, ts.URL+"/v/"+id+"/subtitles/remove", nil)
	if res, _ := other.Get(ts.URL + "/subs/" + id + ".vtt"); res.StatusCode != 404 {
		t.Errorf("removed subtitles still served: %d", res.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(s.Worker.SubsDir(), id+".vtt")); !os.IsNotExist(err) {
		t.Error("subtitle file left on disk")
	}
	log := get(t, admin, ts.URL+"/admin/log?video="+id)
	if strings.Count(log, "Subtitles added") < 2 || !strings.Contains(log, "Subtitles removed") {
		t.Error("activity log is missing subtitle changes")
	}
}

// Subtitles sent with a resumable upload are checked before any video data
// is sent, and attached when it finishes.
func TestResumableUploadWithSubtitles(t *testing.T) {
	clip := makeClip(t)
	s, ts := newTestServer(t)
	c := newClient(t)
	start := func(subs [2]string) (int, sessionReply) {
		body, ct := multipartBody(map[string]string{"filename": "clip.mp4", "type": "video/mp4",
			"size": itoa(len(clip))}, map[string][2]string{"subtitles": subs})
		b, _ := io.ReadAll(body)
		return call(t, c, "POST", ts.URL+"/upload/sessions", b, ct)
	}
	if code, r := start([2]string{"bad.srt", "not subtitles"}); code != 400 || r.Token != "" {
		t.Fatalf("bad subtitles started an upload: %d %+v", code, r)
	}
	code, r := start([2]string{"good.srt", testSRT})
	if code != 200 || r.Token == "" {
		t.Fatalf("start = %d %+v", code, r)
	}
	u := ts.URL + "/upload/sessions/" + r.Token
	if code, _ := call(t, c, "PUT", u+"?offset=0", clip, "application/octet-stream"); code != 200 {
		t.Fatalf("put = %d", code)
	}
	code, r = call(t, c, "POST", u+"/finish", nil, "")
	if code != 200 {
		t.Fatalf("finish = %d", code)
	}
	v, err := s.Videos.Get(context.Background(), r.ID)
	if err != nil || v.SubtitleFile == "" {
		t.Fatalf("subtitles not attached: %v %+v", err, v)
	}
	if left, _ := filepath.Glob(filepath.Join(s.Worker.UploadDir(), "*.resume-vtt")); len(left) != 0 {
		t.Errorf("pending subtitle files left: %v", left)
	}
}

// Subtitle tracks inside an uploaded file are kept automatically.
func TestSubtitlesFoundInsideVideo(t *testing.T) {
	clip := makeClip(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "in.mp4"), clip, 0o644)
	os.WriteFile(filepath.Join(dir, "in.srt"), []byte(testSRT), 0o644)
	out := filepath.Join(dir, "with-subs.mp4")
	if b, err := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", "-i", filepath.Join(dir, "in.mp4"),
		"-i", filepath.Join(dir, "in.srt"), "-map", "0", "-map", "1", "-c", "copy", "-c:s", "mov_text", out).CombinedOutput(); err != nil {
		t.Fatalf("mux subtitles: %v %s", err, b)
	}
	withSubs, _ := os.ReadFile(out)

	s, ts := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Worker.AutoPublish = true
	go s.Worker.Run(ctx)
	id := uploadAndPublish(t, s, newClient(t), ts.URL, nil, withSubs)
	v, _ := s.Videos.Get(context.Background(), id)
	if v.SubtitleFile == "" {
		t.Fatal("embedded subtitles were not kept")
	}
	if got := get(t, newClient(t), ts.URL+"/subs/"+id+".vtt"); !strings.Contains(got, "Hello class") {
		t.Errorf("embedded subtitles = %q", got)
	}
}

// The optional screening program can hold a video for the admin; a broken
// one holds videos too, rather than letting them through unchecked.
func TestAutomaticScreening(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	clip := makeClip(t)
	s, ts := newTestServer(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "screen.sh")
	os.WriteFile(script, []byte(`#!/bin/sh
echo "$#" > "`+dir+`/frames-$CITTOK_VIDEO_ID"
for f in "$@"; do [ -s "$f" ] || { echo "missing frame $f" >&2; exit 3; }; done
case "$CITTOK_TITLE" in
  *flagme*) echo "Possible unsafe content in frame 2"; exit 10 ;;
  *broken*) echo "model crashed" >&2; exit 2 ;;
esac
exit 0
`), 0o755)
	s.Worker.Screen = &video.Screener{Command: []string{script}, Frames: 3, Timeout: 30 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Worker.AutoPublish = true
	go s.Worker.Run(ctx)
	c := newClient(t)

	ok := uploadAndPublish(t, s, c, ts.URL, map[string]string{"title": "fine video"}, clip)
	if b, _ := os.ReadFile(filepath.Join(dir, "frames-"+ok)); strings.TrimSpace(string(b)) != "3" {
		t.Errorf("screener got %q frames", b)
	}

	upload := func(title string) string {
		res := doUpload(t, c, ts.URL, map[string]string{"title": title}, "clip.mp4", clip)
		res.Body.Close()
		return strings.TrimPrefix(res.Request.URL.Path, "/status/")
	}
	flagged := waitStatus(t, s, upload("please flagme"), video.StatusPending)
	if flagged.HoldReason != "Possible unsafe content in frame 2" {
		t.Errorf("hold reason = %q", flagged.HoldReason)
	}
	broken := waitStatus(t, s, upload("broken screener"), video.StatusPending)
	if !strings.Contains(broken.HoldReason, "model crashed") {
		t.Errorf("hold reason for a failing screener = %q", broken.HoldReason)
	}

	admin := signIn(t, ts.URL)
	page := get(t, admin, ts.URL+"/admin")
	if !strings.Contains(page, "Possible unsafe content in frame 2") || !strings.Contains(page, "model crashed") {
		t.Error("Needs review doesn't say why videos were held")
	}
	if !strings.Contains(get(t, admin, ts.URL+"/admin/log"), "Held by automatic screening") {
		t.Error("activity log doesn't show screening")
	}
	if !strings.Contains(get(t, admin, ts.URL+"/admin/system"), "checks every new video") {
		t.Error("System page doesn't show screening is on")
	}
	// Publishing it clears the reason.
	postForm(t, admin, ts.URL+"/admin/videos/"+flagged.ID+"/status", map[string][]string{"action": {"approve"}})
	if v, _ := s.Videos.Get(context.Background(), flagged.ID); v.Status != video.StatusApproved || v.HoldReason != "" {
		t.Errorf("after publishing: %s %q", v.Status, v.HoldReason)
	}
	if left, _ := filepath.Glob(filepath.Join(s.Worker.UploadDir(), "*-screen-*")); len(left) != 0 {
		t.Errorf("screening frames left behind: %v", left)
	}
}

// The installable-app files.
func TestInstallableApp(t *testing.T) {
	s, ts := newTestServer(t)
	res, err := http.Get(ts.URL + "/manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Name    string `json:"name"`
		Display string `json:"display"`
		Icons   []struct {
			Src, Sizes string
		} `json:"icons"`
	}
	json.NewDecoder(res.Body).Decode(&m)
	res.Body.Close()
	if m.Name != s.Cfg.SiteName || m.Display != "standalone" || len(m.Icons) < 2 {
		t.Fatalf("manifest = %+v", m)
	}
	for _, ic := range m.Icons {
		if r, err := http.Get(ts.URL + ic.Src); err != nil || r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" {
			t.Errorf("icon %s missing", ic.Src)
		}
	}
	res, _ = http.Get(ts.URL + "/sw.js")
	sw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") || !strings.Contains(string(sw), "cittok-"+s.assetVer) {
		t.Errorf("service worker = %q", res.Header.Get("Content-Type"))
	}
	if page := get(t, newClient(t), ts.URL+"/offline"); !strings.Contains(page, "You're offline") {
		t.Error("offline page")
	}
	if page := get(t, newClient(t), ts.URL+"/"); !strings.Contains(page, `rel="manifest"`) {
		t.Error("pages don't link the manifest")
	}
	if page := get(t, newClient(t), ts.URL+"/upload"); !strings.Contains(page, `id="record-btn"`) || !strings.Contains(page, `name="subtitles"`) {
		t.Error("upload page lacks recording or subtitles")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
