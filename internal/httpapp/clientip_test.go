package httpapp

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	cases := []struct {
		remote string
		xff    []string
		want   string
	}{
		{"192.0.2.7:5000", nil, "192.0.2.7"},
		// A forwarded header from the network is ignored.
		{"192.0.2.7:5000", []string{"10.0.0.9"}, "192.0.2.7"},
		// From a proxy on this machine, the last hop it added is used.
		{"127.0.0.1:5000", []string{"10.0.0.9"}, "10.0.0.9"},
		{"127.0.0.1:5000", []string{"6.6.6.6, 10.0.0.9"}, "10.0.0.9"},
		{"127.0.0.1:5000", []string{"6.6.6.6", "10.0.0.9"}, "10.0.0.9"},
		{"[::1]:5000", []string{"2001:db8::5"}, "2001:db8::5"},
		{"127.0.0.1:5000", nil, "127.0.0.1"},
		{"127.0.0.1:5000", []string{"garbage"}, "127.0.0.1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := clientIP(r); got != c.want {
			t.Errorf("remote %s xff %q: got %s, want %s", c.remote, c.xff, got, c.want)
		}
	}
}
