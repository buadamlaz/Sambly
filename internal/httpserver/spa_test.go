package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/buadamlaz/sambly/internal/i18n"
	"github.com/buadamlaz/sambly/locales"
)

func newTestSPAHandler(t *testing.T) spaHandler {
	t.Helper()
	bundle, err := i18n.Load(locales.FS, "en")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{i18n: bundle}
	root := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<html>spa shell</html>")},
	}
	return spaHandler{root: root, fileServer: http.FileServerFS(root), apiNotFound: s.handleAPINotFound, htmlAttrs: s.htmlAttrs}
}

// TestSPAHandlerRefusesAPIPathsInsteadOfServingTheShell guards a real bug
// found in use: Go's ServeMux only auto-generates a 405 when two patterns
// share the exact same literal path under different methods -- a lone
// single-method route (e.g. "POST /api/v1/auth/login") plus this
// catch-all "/" handler means a wrong-method request against that same
// path (e.g. a plain GET) falls through to here instead, and used to get
// a 200 with the HTML shell -- never a 404/405, and never JSON, for a
// path under /api/. Any unmatched /api/ request must get the API's own
// JSON error shape, never the frontend's index.html.
func TestSPAHandlerRefusesAPIPathsInsteadOfServingTheShell(t *testing.T) {
	h := newTestSPAHandler(t)

	for _, path := range []string{"/api/v1/auth/login", "/api/v1/does/not/exist"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Errorf("%s: Content-Type = %q, want JSON", path, ct)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: response body wasn't the JSON error shape: %v (%s)", path, err, rec.Body.String())
		}
		if body["code"] != "not_found" {
			t.Errorf("%s: code = %q, want not_found", path, body["code"])
		}
	}
}

// TestSPAHandlerStillServesRealRoutes guards against the fix above being
// too broad: a genuine client-side route (anything not under /api/) must
// still fall back to the real index.html shell exactly as before.
func TestSPAHandlerStillServesRealRoutes(t *testing.T) {
	h := newTestSPAHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/users", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "<html>spa shell</html>" {
		t.Errorf("body = %q, want the index.html shell", rec.Body.String())
	}
}

// TestSPAHandlerAPINotFoundIsLocalized: this 404 used to be hard-coded in
// English, and a non-GET request to an unknown API path got Go's plain
// text "404 page not found" instead of JSON.
func TestSPAHandlerAPINotFoundIsLocalized(t *testing.T) {
	h := newTestSPAHandler(t)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequest(method, "/api/v1/does/not/exist", nil)
		req.AddCookie(&http.Cookie{Name: "sambly_lang", Value: "tr"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: not JSON: %v (%s)", method, err, rec.Body.String())
		}
		if rec.Code != http.StatusNotFound || body["message"] != "İstenen kaynak bulunamadı." {
			t.Errorf("%s: %d %q, want 404 with the Turkish message", method, rec.Code, body["message"])
		}
	}
}

// The page arrives in this browser's language and theme, else in the site's,
// and a cookie can't write anything of its own into it.
func TestPageStartsInTheRightLook(t *testing.T) {
	a := newTestApp(t)
	a.setup()
	get := func(cookie string) string {
		req := httptest.NewRequest("GET", "/users", nil)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		return a.srv.htmlAttrs(req)
	}
	if got := get(""); got != `lang="en" data-site-theme="light" data-site-accent="#00BBAB" data-theme="light"` {
		t.Error("fresh:", got)
	}
	for k, v := range map[string]string{"default_locale": "tr", "default_theme": "dark", "default_accent": "#7C3AED"} {
		if code, _ := a.json("PUT", "/api/v1/settings", map[string]string{k: v}); code != 200 {
			t.Fatal(k, code)
		}
	}
	const site = `data-site-theme="dark" data-site-accent="#7C3AED"`
	for cookie, want := range map[string]string{
		"":                                    `lang="tr" ` + site + ` data-theme="dark"`,
		"sambly_lang=en; sambly_theme=light":  `lang="en" ` + site + ` data-theme="light"`,
		"sambly_theme=system":                 `lang="tr" ` + site,
		`sambly_lang=x"><b; sambly_theme=a>b`: `lang="tr" ` + site + ` data-theme="dark"`,
	} {
		if got := get(cookie); got != want {
			t.Errorf("%q: %s", cookie, got)
		}
	}
	// Messages follow the same rule, whatever the browser itself prefers.
	req := httptest.NewRequest("GET", "/api/v1/nothing", nil)
	req.Header.Set("Accept-Language", "en")
	if got := a.srv.resolveLocale(req); got != "tr" {
		t.Error("message language:", got)
	}
}
