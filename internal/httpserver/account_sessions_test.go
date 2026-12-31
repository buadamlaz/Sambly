package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/buadamlaz/sambly/internal/auth"
)

func TestAccountSessions(t *testing.T) {
	a := newTestApp(t).setup()
	login := func() (*testApp, string) {
		b := &testApp{t: t, srv: a.srv, h: a.h, remote: "10.0.0.7:4000", headers: map[string]string{"User-Agent": "B"}}
		if code, out := b.json("POST", "/api/v1/auth/login", map[string]string{"username": "admin", "password": testPassword}); code != 200 {
			t.Fatal(code, out)
		}
		_, out := b.json("GET", "/api/v1/account/sessions", nil)
		for _, s := range out["sessions"].([]any) {
			if m := s.(map[string]any); m["current"] == true {
				if m["ip"] != "10.0.0.7" || m["user_agent"] != "B" {
					t.Errorf("%v", m)
				}
				return b, m["id"].(string)
			}
		}
		t.Fatal("own session missing")
		return nil, ""
	}
	count := func(x *testApp) int {
		_, out := x.json("GET", "/api/v1/account/sessions", nil)
		list, _ := out["sessions"].([]any)
		return len(list)
	}
	b, idB := login()
	c, _ := login()
	if n := count(a); n != 3 {
		t.Fatal(n)
	}
	if code, _ := b.json("DELETE", "/api/v1/account/sessions/"+idB, nil); code != 404 {
		t.Error("closed its own session", code)
	}
	if code, _ := a.json("DELETE", "/api/v1/account/sessions/nope", nil); code != 404 {
		t.Error(code)
	}
	if code, out := a.json("DELETE", "/api/v1/account/sessions/"+idB, nil); code != 200 || out["closed"] != 1.0 {
		t.Error(code, out)
	}
	if code, _ := b.json("GET", "/api/v1/account/sessions", nil); code != 401 {
		t.Error("still signed in", code)
	}
	if code, out := a.json("DELETE", "/api/v1/account/sessions", nil); code != 200 || out["closed"] != 1.0 {
		t.Error(code, out)
	}
	if code, _ := c.json("GET", "/api/v1/account/sessions", nil); code != 401 || count(a) != 1 {
		t.Error("others not closed", code)
	}
}

// A request whose client has gone still does all of its work.
func TestHangingUpDoesNotStopAChange(t *testing.T) {
	a := newTestApp(t).setup()
	b := &testApp{t: t, srv: a.srv, h: a.h, remote: "10.0.0.7:4000", headers: map[string]string{}}
	b.json("POST", "/api/v1/auth/login", map[string]string{"username": "admin", "password": testPassword})

	r := httptest.NewRequest("DELETE", "http://localhost/api/v1/account/sessions", nil)
	r.RemoteAddr = a.remote
	r.AddCookie(a.cookie)
	r.Header.Set(auth.CSRFHeaderName, a.csrf)
	// Gone as soon as the session has been checked.
	ctx, cancel := context.WithCancel(r.Context())
	h := a.srv.requireSession(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		a.srv.requireCSRF(a.srv.handleCloseAccountSessions)(w, r)
	})
	h(httptest.NewRecorder(), r.WithContext(ctx))
	if code, _ := b.json("GET", "/api/v1/account/sessions", nil); code != 401 {
		t.Error("the other session is still open", code)
	}
}
