package httpserver

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientIPUsesTheLastUntrustedHop(t *testing.T) {
	proxies := []string{"10.0.0.1", "10.0.0.2"}
	for _, c := range []struct{ remote, fwd, want string }{
		{"10.0.0.1:5", "6.6.6.6, 203.0.113.9", "203.0.113.9"},
		{"10.0.0.1:5", "6.6.6.6, 203.0.113.9, 10.0.0.2", "203.0.113.9"},
		{"10.0.0.1:5", "", "10.0.0.1"},
		{"10.0.0.1:5", "<script>", "10.0.0.1"},
		{"192.0.2.1:5", "6.6.6.6", "192.0.2.1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.fwd != "" {
			r.Header.Set("X-Forwarded-For", c.fwd)
		}
		if got := clientIP(r, proxies); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

func TestSameOrigin(t *testing.T) {
	for _, c := range []struct {
		origin, site string
		want         bool
	}{
		{"", "", true},
		{"http://example.com:7262", "", true},
		{"https://evil.test", "", false},
		{"null", "", false},
		{"http://example.com", "cross-site", false},
		{"https://public.name", "same-origin", true}, // proxy that rewrites Host
	} {
		r := httptest.NewRequest("POST", "http://example.com:7262/", nil)
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.site != "" {
			r.Header.Set("Sec-Fetch-Site", c.site)
		}
		if sameOrigin(r) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

func TestFullAuditToggleKeepsOtherModules(t *testing.T) {
	on, off := true, false
	vfs := func(req globalConfigRequest, current string) string {
		ds, code := req.directives(map[string]string{"vfs objects": current})
		if code != "" {
			t.Fatal(code)
		}
		for _, d := range ds {
			if d.Key == "vfs objects" {
				return d.Value
			}
		}
		return "?"
	}
	if got := vfs(globalConfigRequest{FullAudit: &on}, "catia, fruit"); got != "catia fruit full_audit" {
		t.Error(got)
	}
	if got := vfs(globalConfigRequest{FullAudit: &off}, "catia full_audit fruit"); got != "catia fruit" {
		t.Error(got)
	}
}

func TestCSVText(t *testing.T) {
	for in, want := range map[string]string{"=1+1": "'=1+1", "@x": "'@x", "-a": "'-a", "/srv/a": "/srv/a", "": ""} {
		if got := csvText(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestSambaPasswordLimits(t *testing.T) {
	for p, want := range map[string]bool{
		"Şifre-Uzun-1": true, strings.Repeat("ş", 127): true, strings.Repeat("a", 128): false,
		strings.Repeat("😀", 80): false, "abc\x00defghijk": false, "abc\ndefghijk": false,
	} {
		if validSambaPassword(p) != want {
			t.Errorf("%q", p)
		}
	}
}
