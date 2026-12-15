package httpapp

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/CITDrum/CITtok/internal/video"
)

// uploadAndPublish uploads a clip from c and waits for it to go live.
func uploadAndPublish(t *testing.T, s *Server, c *http.Client, base string, fields map[string]string, clip []byte) string {
	t.Helper()
	res := doUpload(t, c, base, fields, "clip.mp4", clip)
	res.Body.Close()
	id := strings.TrimPrefix(res.Request.URL.Path, "/status/")
	waitStatus(t, s, id, video.StatusApproved)
	return id
}

// Phase 2: report reasons, the "reported but visible" queue, dismissing
// reports, the activity log, My uploads and the Most loved sort.
func TestCommunityFeatures(t *testing.T) {
	clip := makeClip(t)
	s, ts := newTestServer(t)
	s.Worker.AutoPublish = true
	s.Cfg.ReportThreshold = 3
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Worker.Run(ctx)

	alice, bob := newClient(t), newClient(t)
	a := uploadAndPublish(t, s, alice, ts.URL, map[string]string{"title": "Alice clip", "nickname": "alice"}, clip)
	b := uploadAndPublish(t, s, bob, ts.URL, map[string]string{"title": "Bob clip"}, clip)
	// Make Alice's video clearly the older one.
	if _, err := s.DB.Exec(`UPDATE videos SET created_at = created_at - 60 WHERE id = ?`, a); err != nil {
		t.Fatal(err)
	}

	// My uploads shows only this browser's videos.
	if page := get(t, alice, ts.URL+"/mine"); !strings.Contains(page, "Alice clip") || strings.Contains(page, "Bob clip") {
		t.Fatal("My uploads should list only Alice's video")
	}

	// Most loved puts the video with more reactions first, even though it is older.
	postJSON(t, bob, ts.URL+"/v/"+a+"/react", url.Values{"emoji": {"❤️"}})
	postJSON(t, alice, ts.URL+"/v/"+a+"/react", url.Values{"emoji": {"🔥"}})
	top := get(t, bob, ts.URL+"/?sort=top")
	if ia, ib := strings.Index(top, "/v/"+a), strings.Index(top, "/v/"+b); ia < 0 || ib < 0 || ia > ib {
		t.Fatal("Most loved should list the most reacted video first")
	}
	newest := get(t, bob, ts.URL+"/")
	if ia, ib := strings.Index(newest, "/v/"+a), strings.Index(newest, "/v/"+b); ia < ib {
		t.Fatal("Newest should list the newest video first")
	}

	// The report page offers reasons; a report with a reason shows up for the admin.
	if page := get(t, bob, ts.URL+"/v/"+a+"/report"); !strings.Contains(page, "Mean or bullying") {
		t.Fatal("report page has no reasons")
	}
	data := postJSON(t, bob, ts.URL+"/v/"+a+"/report", url.Values{"reason": {"Mean or bullying"}})
	if data["hidden"] != false {
		t.Fatal("one report should not hide a video")
	}
	postJSON(t, newClient(t), ts.URL+"/v/"+a+"/report", url.Values{"reason": {"made up reason"}})

	adm := signIn(t, ts.URL)
	queue := get(t, adm, ts.URL+"/admin")
	if !strings.Contains(queue, "Reported but still visible") || !strings.Contains(queue, "Mean or bullying") ||
		!strings.Contains(queue, "Not school appropriate") {
		t.Fatal("admin queue should list the reported video with its reasons")
	}

	// Keep it: reports are cleared and the video stays up.
	postForm(t, adm, ts.URL+"/admin/videos/"+a+"/dismiss", url.Values{"next": {"/admin"}})
	if queue := get(t, adm, ts.URL+"/admin"); strings.Contains(queue, "Reported but still visible") {
		t.Fatal("dismissed reports still listed")
	}
	if v, _ := s.Videos.Get(ctx, a); v.Status != video.StatusApproved {
		t.Fatalf("dismissed video status = %s", v.Status)
	}

	// A video hidden by reports comes back when the reports are dismissed.
	for i := 0; i < 3; i++ {
		postJSON(t, newClient(t), ts.URL+"/v/"+b+"/report", url.Values{})
	}
	if v, _ := s.Videos.Get(ctx, b); v.Status != video.StatusPending {
		t.Fatalf("video should be hidden after 3 reports, status = %s", v.Status)
	}
	postForm(t, adm, ts.URL+"/admin/videos/"+b+"/dismiss", url.Values{})
	if v, _ := s.Videos.Get(ctx, b); v.Status != video.StatusApproved {
		t.Fatalf("video should be published again, status = %s", v.Status)
	}

	// Only the uploader's browser can take a video down.
	if code := postStatus(t, bob, ts.URL+"/mine/"+a+"/remove", nil); code != http.StatusNotFound {
		t.Fatalf("another browser removed the video: %d", code)
	}
	postForm(t, alice, ts.URL+"/mine/"+a+"/remove", nil)
	if v, _ := s.Videos.Get(ctx, a); v.Status != video.StatusRemoved {
		t.Fatalf("uploader removal status = %s", v.Status)
	}
	if page := get(t, alice, ts.URL+"/mine"); !strings.Contains(page, "Taken down") {
		t.Fatal("My uploads should show the video as taken down")
	}

	// The activity log records all of it, and can be filtered by video.
	log := get(t, adm, ts.URL+"/admin/log")
	for _, want := range []string{"Uploaded", "Reports dismissed", "Hidden by reports", "Removed by uploader", "Admin signed in"} {
		if !strings.Contains(log, want) {
			t.Errorf("activity log missing %q", want)
		}
	}
	if only := get(t, adm, ts.URL+"/admin/log?video="+strings.ToLower(b)); strings.Contains(only, "Removed by uploader") {
		t.Error("filtered log shows another video's entries")
	}
	if r, _ := (&http.Client{CheckRedirect: noRedirect}).Get(ts.URL + "/admin/log"); r.StatusCode != http.StatusSeeOther {
		t.Errorf("activity log without sign-in = %d", r.StatusCode)
	}
}

func TestReportRateLimit(t *testing.T) {
	s, ts := newTestServer(t)
	s.Reports.Max = 1
	c := newClient(t)
	// The video does not exist, but the limit is checked first.
	postStatus(t, c, ts.URL+"/v/NOPE1234/report", nil)
	if code := postStatus(t, c, ts.URL+"/v/NOPE1234/report", nil); code != http.StatusTooManyRequests {
		t.Fatalf("second report status %d, want 429", code)
	}
}
