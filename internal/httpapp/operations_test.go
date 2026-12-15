package httpapp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CITDrum/CITtok/internal/video"
)

type sessionReply struct {
	Token  string `json:"token"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	Chunk  int64  `json:"chunk"`
	URL    string `json:"url"`
	ID     string `json:"id"`
	Error  string `json:"error"`
}

func call(t *testing.T, c *http.Client, method, u string, body []byte, ct string) (int, sessionReply) {
	t.Helper()
	req, _ := http.NewRequest(method, u, bytes.NewReader(body))
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var r sessionReply
	json.NewDecoder(res.Body).Decode(&r)
	return res.StatusCode, r
}

func startSession(t *testing.T, c *http.Client, base string, fields url.Values) (int, sessionReply) {
	return call(t, c, "POST", base+"/upload/sessions", []byte(fields.Encode()), "application/x-www-form-urlencoded")
}

// A big upload arrives in pieces, survives a dropped piece and a "page
// reload", and becomes a normal video.
func TestResumableUpload(t *testing.T) {
	clip := makeClip(t)
	s, ts := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Worker.AutoPublish = true
	go s.Worker.Run(ctx)
	student := newClient(t)

	code, r := startSession(t, student, ts.URL, url.Values{
		"title": {"Resumed"}, "filename": {"clip.mp4"}, "type": {"video/mp4"},
		"size": {fmt.Sprint(len(clip))},
	})
	if code != 200 || r.Token == "" || r.Offset != 0 {
		t.Fatalf("start = %d %+v", code, r)
	}
	sess := ts.URL + "/upload/sessions/" + r.Token
	half := len(clip) / 2

	// First half arrives.
	code, r2 := call(t, student, "PUT", sess+"?offset=0", clip[:half], "application/octet-stream")
	if code != 200 || r2.Offset != int64(half) {
		t.Fatalf("chunk 1 = %d %+v", code, r2)
	}
	// The browser retries the same piece (its reply was lost): the server
	// says where to carry on instead of storing it twice.
	code, r2 = call(t, student, "PUT", sess+"?offset=0", clip[:half], "application/octet-stream")
	if code != http.StatusConflict || r2.Offset != int64(half) {
		t.Fatalf("repeated chunk = %d %+v", code, r2)
	}
	// Another browser cannot see or add to this upload.
	if code, _ := call(t, newClient(t), "GET", sess, nil, ""); code != http.StatusNotFound {
		t.Fatalf("other browser saw the upload: %d", code)
	}
	// Finishing early is refused.
	if code, _ := call(t, student, "POST", sess+"/finish", nil, ""); code != http.StatusConflict {
		t.Fatalf("early finish = %d", code)
	}
	// After a "reload" the browser asks how far it got.
	code, r2 = call(t, student, "GET", sess, nil, "")
	if code != 200 || r2.Offset != int64(half) || r2.Size != int64(len(clip)) {
		t.Fatalf("offset = %d %+v", code, r2)
	}
	// Sending past the end is refused and nothing extra is kept.
	big := append(append([]byte{}, clip[half:]...), 1, 2, 3)
	if code, _ := call(t, student, "PUT", sess+fmt.Sprintf("?offset=%d", half), big, "application/octet-stream"); code != http.StatusBadRequest {
		t.Fatalf("oversized chunk = %d", code)
	}
	code, r2 = call(t, student, "PUT", sess+fmt.Sprintf("?offset=%d", half), clip[half:], "application/octet-stream")
	if code != 200 || r2.Offset != int64(len(clip)) {
		t.Fatalf("chunk 2 = %d %+v", code, r2)
	}
	code, r2 = call(t, student, "POST", sess+"/finish", nil, "")
	if code != 200 || r2.URL != "/status/"+r2.ID {
		t.Fatalf("finish = %d %+v", code, r2)
	}
	v := waitStatus(t, s, r2.ID, video.StatusApproved)
	if v.Title != "Resumed" || v.UploaderID == "" || v.ThumbFile == "" {
		t.Fatalf("video = %+v", v)
	}
	if m, _ := filepath.Glob(filepath.Join(s.Worker.UploadDir(), "*.resume")); len(m) != 0 {
		t.Fatalf("leftover resume files: %v", m)
	}
	if code, _ := call(t, student, "GET", sess, nil, ""); code != http.StatusNotFound {
		t.Fatalf("finished session still open: %d", code)
	}
}

func TestResumableUploadChecksDetailsFirst(t *testing.T) {
	s, ts := newTestServer(t)
	c := newClient(t)
	for _, tc := range []struct {
		fields url.Values
		want   int
	}{
		{url.Values{"filename": {"a.mp4"}, "size": {"0"}}, 400},
		{url.Values{"filename": {"notes.txt"}, "type": {"text/plain"}, "size": {"10"}}, 400},
		{url.Values{"filename": {"a.mp4"}, "size": {"10"}, "title": {strings.Repeat("x", 81)}}, 400},
		{url.Values{"filename": {"a.mp4"}, "size": {"10"}, "nickname": {"shit"}}, 400},
		{url.Values{"filename": {"a.mp4"}, "size": {"999999999999999"}}, http.StatusInsufficientStorage},
	} {
		if code, r := startSession(t, c, ts.URL, tc.fields); code != tc.want || r.Error == "" {
			t.Errorf("%v = %d %q, want %d", tc.fields, code, r.Error, tc.want)
		}
	}
	// Starting an upload counts toward the hourly limit.
	s.Uploads.Max = 1
	ok := url.Values{"filename": {"a.mp4"}, "size": {"10"}}
	if code, _ := startSession(t, c, ts.URL, ok); code != 200 {
		t.Fatalf("first start = %d", code)
	}
	if code, _ := startSession(t, c, ts.URL, ok); code != http.StatusTooManyRequests {
		t.Fatalf("second start = %d", code)
	}
}

func TestStaleUploadsAreCleaned(t *testing.T) {
	s, ts := newTestServer(t)
	c := newClient(t)
	_, r := startSession(t, c, ts.URL, url.Values{"filename": {"a.mp4"}, "size": {"10"}})
	call(t, c, "PUT", ts.URL+"/upload/sessions/"+r.Token+"?offset=0", []byte("12345"), "application/octet-stream")
	if n, _ := s.cleanStaleUploads(); n != 0 {
		t.Fatalf("fresh upload cleaned: %d", n)
	}
	old := time.Now().Add(-72 * time.Hour).Unix()
	s.DB.Exec(`UPDATE upload_sessions SET updated_at = ?`, old)
	if n, _ := s.cleanStaleUploads(); n != 1 {
		t.Fatalf("stale upload not cleaned: %d", n)
	}
	if _, err := os.Stat(s.resumePath(r.Token)); !os.IsNotExist(err) {
		t.Fatal("resume file left behind")
	}
}

func TestSystemPageBackupAndPurge(t *testing.T) {
	clip := makeClip(t)
	s, ts := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.BaseCtx = ctx
	s.Worker.AutoPublish = true
	go s.Worker.Run(ctx)

	res := doUpload(t, newClient(t), ts.URL, map[string]string{"title": "keep me"}, "clip.mp4", clip)
	res.Body.Close()
	id := strings.TrimPrefix(res.Request.URL.Path, "/status/")
	v := waitStatus(t, s, id, video.StatusApproved)

	admin := signIn(t, ts.URL)
	page := get(t, admin, ts.URL+"/admin/system")
	for _, want := range []string{"Storage", "free", "No backup has been made yet", "Back up now", "media"} {
		if !strings.Contains(page, want) {
			t.Errorf("system page lacks %q", want)
		}
	}
	if r, _ := newClient(t).Get(ts.URL + "/admin/system"); !strings.HasSuffix(r.Request.URL.Path, "/admin") {
		t.Fatal("system page open to students")
	}

	// Back up from the web page and wait for it.
	res, err := admin.PostForm(ts.URL+"/admin/system/backup", url.Values{"kind": {"full"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	deadline := time.Now().Add(30 * time.Second)
	for {
		page = get(t, admin, ts.URL+"/admin/system")
		if strings.Contains(page, "Last backup:") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("backup never finished: %s", page)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(page, "same disk") {
		t.Error("no warning that backups share the video disk")
	}
	name := between(page, `/admin/system/backups/`, `"`)
	dl, err := admin.Get(ts.URL + "/admin/system/backups/" + name)
	if err != nil || dl.StatusCode != 200 || dl.ContentLength < int64(len(clip))/2 {
		t.Fatalf("download backup %q: %v %v", name, err, dl)
	}
	dl.Body.Close()
	if r, _ := admin.Get(ts.URL + "/admin/system/backups/..%2Fcittok.db"); r.StatusCode != 404 {
		t.Fatalf("path traversal not refused: %d", r.StatusCode)
	}

	// Published videos can't be deleted for good; removed ones can.
	if r, _ := admin.PostForm(ts.URL+"/admin/videos/"+id+"/delete-files", nil); r.StatusCode != 400 {
		t.Fatalf("delete files of a published video = %d", r.StatusCode)
	}
	admin.PostForm(ts.URL+"/admin/videos/"+id+"/status", url.Values{"action": {"remove"}})
	page = get(t, admin, ts.URL+"/admin/system")
	if !strings.Contains(page, "delete 1 removed") {
		t.Fatalf("no purge offer on the system page")
	}
	res, _ = admin.PostForm(ts.URL+"/admin/system/purge", nil)
	res.Body.Close()
	if _, err := os.Stat(filepath.Join(s.Worker.MediaDir(), v.MediaFile)); !os.IsNotExist(err) {
		t.Fatal("media file not deleted")
	}
	v, _ = s.Videos.Get(ctx, id)
	if v.MediaFile != "" || v.ThumbFile != "" {
		t.Fatalf("video still points at files: %+v", v)
	}
	// A video without files can't be published again.
	if r, _ := admin.PostForm(ts.URL+"/admin/videos/"+id+"/status", url.Values{"action": {"restore"}}); r.StatusCode != 404 {
		t.Fatalf("restore of a deleted video = %d", r.StatusCode)
	}
	if log := get(t, admin, ts.URL+"/admin/log"); !strings.Contains(log, "Files deleted for good") || !strings.Contains(log, "Backup written") {
		t.Error("activity log lacks backup or delete entries")
	}
}

func TestLowDiskWarning(t *testing.T) {
	s, ts := newTestServer(t)
	admin := signIn(t, ts.URL)
	if page := get(t, admin, ts.URL+"/admin"); strings.Contains(page, "Storage is running low") {
		t.Fatal("warning shown with plenty of space")
	}
	s.Cfg.WarnFreeDiskMB = 1 << 40 // more than any disk
	if page := get(t, admin, ts.URL+"/admin"); !strings.Contains(page, "Storage is running low") {
		t.Fatal("no low-storage warning")
	}
	s.Cfg.MinFreeDiskMB = 1 << 40
	if page := get(t, admin, ts.URL+"/admin"); !strings.Contains(page, "Storage is full") {
		t.Fatal("no storage-full warning")
	}
	if page := get(t, newClient(t), ts.URL+"/"); strings.Contains(page, "Storage") {
		t.Fatal("students see the storage warning")
	}
}

func between(s, a, b string) string {
	i := strings.Index(s, a)
	if i < 0 {
		return ""
	}
	s = s[i+len(a):]
	if j := strings.Index(s, b); j >= 0 {
		return s[:j]
	}
	return s
}
