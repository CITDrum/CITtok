// Package loadtest simulates a class of students browsing CITtok at once:
// each simulated viewer opens the gallery, loads thumbnails, opens the swipe
// feed and watches the start of a few videos. It prints response times and
// errors per kind of request.
package loadtest

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

// Options for one run.
type Options struct {
	URL      string
	Viewers  int
	Duration time.Duration
	Think    time.Duration // average pause between actions
	WatchMB  int           // bytes of each video to download, in MB
	React    bool          // also tap reactions (each tap is undone)
}

// Main parses flags and runs a load test, writing the report to out.
func Main(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("loadtest", flag.ContinueOnError)
	var o Options
	fs.StringVar(&o.URL, "url", "http://localhost:8080", "CITtok address to test")
	fs.IntVar(&o.Viewers, "viewers", 30, "how many students browse at the same time")
	fs.DurationVar(&o.Duration, "duration", time.Minute, "how long to run")
	fs.DurationVar(&o.Think, "think", time.Second, "average pause between a viewer's actions")
	fs.IntVar(&o.WatchMB, "watch-mb", 4, "MB of each video a viewer downloads (about 30 s of 720p)")
	fs.BoolVar(&o.React, "react", false, "also tap emoji reactions (every tap is undone straight away)")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: cittok loadtest [-url http://server:8080] [-viewers 30] [-duration 1m] [-react]")
		fmt.Fprintln(fs.Output(), "Simulates a class browsing at once. Only reads, unless -react is given.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rep, err := Run(context.Background(), o)
	if err != nil {
		return err
	}
	rep.Print(out)
	return nil
}

// Stat is the result for one kind of request.
type Stat struct {
	Kind     string
	Times    []time.Duration
	Errors   int
	Limited  int // turned away by a rate limit (HTTP 429), which is expected
	Bytes    int64
	LastFail string
}

// Report is the result of a run.
type Report struct {
	Options Options
	Videos  int
	Elapsed time.Duration
	Stats   map[string]*Stat
}

var idRe = regexp.MustCompile(`/v/([A-Z2-9]{8})`)

type runner struct {
	o     Options
	base  *url.URL
	mu    sync.Mutex
	stats map[string]*Stat
}

// limited counts a request the server's rate limiter turned away.
func (r *runner) limited(kind string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.stats[kind]
	if s == nil {
		s = &Stat{Kind: kind}
		r.stats[kind] = s
	}
	s.Limited++
}

func (r *runner) record(kind string, d time.Duration, n int64, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.stats[kind]
	if s == nil {
		s = &Stat{Kind: kind}
		r.stats[kind] = s
	}
	s.Bytes += n
	if err != nil {
		s.Errors++
		s.LastFail = err.Error()
		return
	}
	s.Times = append(s.Times, d)
}

// get fetches path and reads at most limit bytes of the body (0 = all).
func (r *runner) do(ctx context.Context, c *http.Client, kind, method, path string, hdr map[string]string, body string, limit int64) ([]byte, error) {
	u := r.base.ResolveReference(&url.URL{Path: path})
	if i := strings.IndexByte(path, '?'); i >= 0 {
		u = r.base.ResolveReference(&url.URL{Path: path[:i], RawQuery: path[i+1:]})
	}
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	start := time.Now()
	res, err := c.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			r.record(kind, 0, 0, err)
		}
		return nil, err
	}
	defer res.Body.Close()
	var src io.Reader = res.Body
	if limit > 0 {
		src = io.LimitReader(res.Body, limit)
	}
	keep := kind == "gallery" || kind == "feed"
	var b []byte
	var n int64
	if keep {
		b, err = io.ReadAll(src)
		n = int64(len(b))
	} else {
		n, err = io.Copy(io.Discard, src)
	}
	d := time.Since(start)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil && res.StatusCode == http.StatusTooManyRequests {
		r.limited(kind)
		return b, nil
	}
	if err == nil && res.StatusCode >= 400 {
		err = fmt.Errorf("HTTP %d", res.StatusCode)
	}
	r.record(kind, d, n, err)
	return b, err
}

// Run performs the load test.
func Run(ctx context.Context, o Options) (*Report, error) {
	base, err := url.Parse(strings.TrimRight(o.URL, "/") + "/")
	if err != nil || base.Host == "" {
		return nil, fmt.Errorf("bad -url %q", o.URL)
	}
	if o.Viewers <= 0 {
		o.Viewers = 1
	}
	r := &runner{o: o, base: base, stats: map[string]*Stat{}}

	// Check the server answers and has videos before starting.
	probe := &http.Client{Timeout: 10 * time.Second}
	page, err := r.do(ctx, probe, "gallery", "GET", "/", nil, "", 0)
	if err != nil {
		return nil, fmt.Errorf("cannot reach %s: %w", o.URL, err)
	}
	videos := len(uniqueIDs(page))
	r.stats = map[string]*Stat{}

	ctx, cancel := context.WithTimeout(ctx, o.Duration)
	defer cancel()
	transport := &http.Transport{MaxIdleConnsPerHost: o.Viewers * 2}
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < o.Viewers; i++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			r.viewer(ctx, transport, rand.New(rand.NewSource(seed)))
		}(time.Now().UnixNano() + int64(i))
		// Students don't all click at the same millisecond.
		time.Sleep(20 * time.Millisecond)
	}
	wg.Wait()
	return &Report{Options: o, Videos: videos, Elapsed: time.Since(start), Stats: r.stats}, nil
}

func uniqueIDs(page []byte) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range idRe.FindAllSubmatch(page, -1) {
		id := string(m[1])
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (r *runner) pause(ctx context.Context, rng *rand.Rand) {
	d := r.o.Think/2 + time.Duration(rng.Int63n(int64(r.o.Think)+1))
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// viewer is one student: gallery, thumbnails, feed, then watching a few clips.
func (r *runner) viewer(ctx context.Context, t *http.Transport, rng *rand.Rand) {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Transport: t, Timeout: 2 * time.Minute}
	watch := int64(r.o.WatchMB) << 20
	for ctx.Err() == nil {
		page, err := r.do(ctx, c, "gallery", "GET", "/", nil, "", 0)
		if err != nil {
			r.pause(ctx, rng)
			continue
		}
		ids := uniqueIDs(page)
		for i, id := range ids {
			if i >= 12 || ctx.Err() != nil {
				break
			}
			r.do(ctx, c, "thumbnail", "GET", "/thumb/"+id, nil, "", 0)
		}
		r.pause(ctx, rng)
		if feed, err := r.do(ctx, c, "feed", "GET", "/feed", nil, "", 0); err == nil {
			if f := uniqueIDs(feed); len(f) > 0 {
				ids = f
			}
		}
		for k := 0; k < 3 && len(ids) > 0 && ctx.Err() == nil; k++ {
			id := ids[rng.Intn(len(ids))]
			r.do(ctx, c, "video start", "GET", "/media/"+id, map[string]string{"Range": "bytes=0-"}, "", watch)
			if r.o.React && k == 0 { // a tap and an undo, once per round, like a real student
				body := "emoji=%F0%9F%94%A5"
				h := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"}
				r.do(ctx, c, "reaction", "POST", "/v/"+id+"/react", h, body, 0)
				r.do(ctx, c, "reaction", "POST", "/v/"+id+"/react", h, body, 0)
			}
			r.pause(ctx, rng)
		}
	}
}

func pct(ts []time.Duration, p float64) time.Duration {
	if len(ts) == 0 {
		return 0
	}
	i := int(float64(len(ts)-1) * p)
	return ts[i]
}

// Print writes a human-readable report.
func (rep *Report) Print(w io.Writer) {
	o := rep.Options
	fmt.Fprintf(w, "CITtok load test: %d viewers for %s against %s (%d videos in the gallery)\n\n",
		o.Viewers, rep.Elapsed.Round(time.Second), o.URL, rep.Videos)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "request\tcount\terrors\tlimited\tmedian\t95th pct\tslowest\tMB\t")
	kinds := make([]string, 0, len(rep.Stats))
	for k := range rep.Stats {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	var total, errs int
	var bytes int64
	for _, k := range kinds {
		s := rep.Stats[k]
		sort.Slice(s.Times, func(a, b int) bool { return s.Times[a] < s.Times[b] })
		total += len(s.Times) + s.Errors + s.Limited
		errs += s.Errors
		bytes += s.Bytes
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%s\t%s\t%s\t%.0f\t\n", k, len(s.Times)+s.Errors+s.Limited, s.Errors, s.Limited,
			ms(pct(s.Times, .5)), ms(pct(s.Times, .95)), ms(pct(s.Times, 1)), float64(s.Bytes)/1e6)
	}
	tw.Flush()
	secs := rep.Elapsed.Seconds()
	fmt.Fprintf(w, "\n%d requests (%.1f a second), %d errors, %.0f MB sent (%.1f MB/s, %.0f Mbit/s)\n",
		total, float64(total)/secs, errs, float64(bytes)/1e6, float64(bytes)/1e6/secs, float64(bytes)*8/1e6/secs)
	for _, k := range kinds {
		if s := rep.Stats[k]; s.Errors > 0 {
			fmt.Fprintf(w, "last %s error: %s\n", k, s.LastFail)
		}
	}
	limited := 0
	for _, s := range rep.Stats {
		limited += s.Limited
	}
	if limited > 0 {
		fmt.Fprintln(w, "\"limited\" requests were turned away by CITtok's own rate limits, which is expected, not a failure.")
	}
	if rep.Videos == 0 {
		fmt.Fprintln(w, "\nNote: the gallery has no videos, so only pages were tested. Upload a few first.")
	}
}

func ms(d time.Duration) string {
	if d < 10*time.Millisecond {
		return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000)
	}
	return fmt.Sprintf("%d ms", d.Milliseconds())
}
