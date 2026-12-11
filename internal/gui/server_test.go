package gui

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGuard(t *testing.T) {
	s := &server{token: "abc"}
	h := s.guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	try := func(method, url, cookie, header, host string) int {
		r := httptest.NewRequest(method, url, nil)
		r.Host = host
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "v2t", Value: cookie})
		}
		if header != "" {
			r.Header.Set("X-V2T", header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	cases := []struct {
		name                           string
		method, url, cookie, hdr, host string
		want                           int
	}{
		{"no token", "GET", "/api/info", "", "", "127.0.0.1:1", 403},
		{"wrong token", "GET", "/api/info", "x", "", "127.0.0.1:1", 403},
		{"cookie", "GET", "/api/info", "abc", "", "127.0.0.1:1", 200},
		{"post without header", "POST", "/api/runs", "abc", "", "127.0.0.1:1", 403},
		{"post with header", "POST", "/api/runs", "abc", "1", "127.0.0.1:1", 200},
		{"other host", "GET", "/api/info", "abc", "", "evil.example:1", 403},
		{"token in address", "GET", "/?t=abc", "", "", "localhost:1", 302},
	}
	for _, c := range cases {
		if got := try(c.method, c.url, c.cookie, c.hdr, c.host); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{"my video": "my video", "../x": "_x", "a/b\\c": "a_b_c", "": "project", "..": "project"} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}
