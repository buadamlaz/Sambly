package httpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/auth"
	"github.com/buadamlaz/sambly/internal/config"
	"github.com/buadamlaz/sambly/internal/db"
	"github.com/buadamlaz/sambly/internal/i18n"
	"github.com/buadamlaz/sambly/internal/ratelimit"
	"github.com/buadamlaz/sambly/internal/store"
	"github.com/buadamlaz/sambly/locales"
)

const testPassword = "Correct-horse9"

// testApp is a server on a throw-away database, with /files as its only
// allowed directory. smb.conf points into the same directory.
type testApp struct {
	t       *testing.T
	srv     *Server
	h       http.Handler
	dir     string
	cookie  *http.Cookie
	csrf    string
	remote  string
	headers map[string]string
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Filesystem.AllowedDirs = []string{filepath.Join(dir, "files")}
	cfg.Filesystem.MaxUploadMB = 1
	cfg.Samba.ConfigPath = filepath.Join(dir, "smb.conf")
	os.Mkdir(cfg.Filesystem.AllowedDirs[0], 0755)
	os.WriteFile(cfg.Samba.ConfigPath, []byte("[global]\n"), 0644)
	sqlDB, err := db.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	bundle, err := i18n.Load(locales.FS, "en")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, auth.NewManager(sqlDB, 30*time.Minute, 12*time.Hour), store.NewUserRepo(sqlDB), store.NewManagedUserRepo(sqlDB),
		store.NewSettingsRepo(sqlDB), audit.New(sqlDB), ratelimit.NewLoginLimiter(sqlDB, 5, 15*time.Minute), bundle,
		fstest.MapFS{"index.html": {Data: []byte("<html>")}}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil, nil)
	return &testApp{t: t, srv: srv, h: srv.Handler(), dir: cfg.Filesystem.AllowedDirs[0], remote: "127.0.0.1:5000", headers: map[string]string{}}
}

func (a *testApp) do(method, path string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost"+path, body)
	r.RemoteAddr = a.remote
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	if a.cookie != nil {
		r.AddCookie(a.cookie)
	}
	if a.csrf != "" {
		r.Header.Set(auth.CSRFHeaderName, a.csrf)
	}
	for k, v := range a.headers {
		if k == "Host" {
			r.Host = v
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, r)
	return w
}

func (a *testApp) json(method, path string, body any) (int, map[string]any) {
	raw, _ := json.Marshal(body)
	w := a.do(method, path, bytes.NewReader(raw), "application/json")
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			if a.cookie = c; c.MaxAge < 0 {
				a.cookie = nil
			}
		}
	}
	if v, ok := out["csrf_token"].(string); ok {
		a.csrf = v
	}
	return w.Code, out
}

func (a *testApp) setup() *testApp {
	a.t.Helper()
	if code, out := a.json("POST", "/api/v1/setup/admin", map[string]string{"username": "admin", "password": testPassword}); code != 201 {
		a.t.Fatalf("setup: %d %v", code, out)
	}
	return a
}

// routes reads every registered pattern out of server.go, so a new one can't
// be forgotten here.
func routes(t *testing.T) (out [][2]string) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`mux\.HandleFunc\("([A-Z]+) (/api/[^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		out = append(out, [2]string{m[1], regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(m[2], "x")})
	}
	if len(out) < 60 {
		t.Fatalf("only %d routes found", len(out))
	}
	return out
}

func TestEveryRouteNeedsASessionAndEveryChangeAToken(t *testing.T) {
	public := map[string]bool{
		"GET /api/v1/setup/status": true, "POST /api/v1/setup/admin": true, "GET /api/v1/i18n/x": true,
		"GET /api/v1/settings": true, "POST /api/v1/auth/login": true, "GET /api/v1/auth/me": true,
	}
	a := newTestApp(t).setup()
	cookie, csrf := a.cookie, a.csrf
	for _, r := range routes(t) {
		if public[r[0]+" "+r[1]] {
			continue
		}
		a.cookie, a.csrf = nil, csrf
		if w := a.do(r[0], r[1], strings.NewReader("{}"), "application/json"); w.Code != 401 {
			t.Errorf("%s %s without a session: %d", r[0], r[1], w.Code)
		}
		if r[0] == "GET" {
			continue
		}
		a.cookie = cookie
		for _, token := range []string{"", "wrong"} {
			a.csrf = token
			if w := a.do(r[0], r[1], strings.NewReader("{}"), "application/json"); w.Code != 403 {
				t.Errorf("%s %s with token %q: %d", r[0], r[1], token, w.Code)
			}
		}
	}
}

func TestSessionLifetime(t *testing.T) {
	a := newTestApp(t).setup()
	in := func() bool {
		w := a.do("GET", "/api/v1/audit/recent", nil, "")
		return w.Code == 200
	}
	if !in() {
		t.Fatal("not signed in after setup")
	}
	a.srv.sessions.SetIdleTimeout(time.Nanosecond)
	if in() {
		t.Error("idle session still valid")
	}
	a.srv.sessions.SetIdleTimeout(time.Hour)
	if in() {
		t.Error("an ended session came back")
	}
	login := func() int {
		code, _ := a.json("POST", "/api/v1/auth/login", map[string]string{"username": "admin", "password": testPassword})
		return code
	}
	if login() != 200 || !in() {
		t.Fatal("login")
	}
	first, firstCSRF := a.cookie, a.csrf
	if login() != 200 {
		t.Fatal("second login")
	}
	if code, out := a.json("POST", "/api/v1/account/password", map[string]string{"current_password": testPassword, "new_password": "Other-horse9x"}); code != 200 {
		t.Fatalf("password change: %d %v", code, out)
	}
	if !in() {
		t.Error("the session that changed the password ended")
	}
	last, lastCSRF := a.cookie, a.csrf
	a.cookie, a.csrf = first, firstCSRF
	if in() {
		t.Error("another session outlived the password change")
	}
	a.cookie, a.csrf = last, lastCSRF
	if code, _ := a.json("POST", "/api/v1/auth/logout", nil); code >= 300 {
		t.Errorf("logout: %d", code)
	}
	if a.cookie = last; in() {
		t.Error("the cookie works after logout")
	}
}

func TestLoginLockout(t *testing.T) {
	a := newTestApp(t).setup()
	a.remote, a.cookie = "10.1.1.1:1", nil
	a.headers["X-Forwarded-For"] = "9.9.9.9" // not a trusted proxy
	for i := range 6 {
		code, _ := a.json("POST", "/api/v1/auth/login", map[string]string{"username": "admin", "password": "nope"})
		if want := map[bool]int{true: 401, false: 429}[i < 5]; code != want {
			t.Errorf("attempt %d: %d, want %d", i+1, code, want)
		}
	}
	if code, _ := a.json("POST", "/api/v1/auth/login", map[string]string{"username": "admin", "password": testPassword}); code != 429 {
		t.Errorf("right password while locked: %d", code)
	}
}

func TestSetupIsForTheServersOwner(t *testing.T) {
	body := map[string]string{"username": "admin", "password": testPassword}
	for name, change := range map[string]func(*testApp){
		"another computer": func(a *testApp) { a.remote = "192.168.1.7:9" },
		"through a proxy":  func(a *testApp) { a.headers["X-Forwarded-For"] = "1.2.3.4" },
		"rebound name":     func(a *testApp) { a.headers["Host"] = "evil.example"; a.headers["Origin"] = "http://evil.example" },
	} {
		a := newTestApp(t)
		change(a)
		if _, out := a.json("GET", "/api/v1/setup/status", nil); out["code_required"] != true {
			t.Errorf("%s: status %v", name, out)
		}
		if code, out := a.json("POST", "/api/v1/setup/admin", body); code != 403 {
			t.Errorf("%s: without the code %d %v", name, code, out)
		}
		with := map[string]string{"username": "admin", "password": testPassword, "code": strings.ToLower(a.srv.SetupCode()) + " "}
		if code, out := a.json("POST", "/api/v1/setup/admin", with); code != 201 {
			t.Errorf("%s: with the code %d %v", name, code, out)
		}
	}
	a := newTestApp(t)
	if _, out := a.json("GET", "/api/v1/setup/status", nil); out["code_required"] != false {
		t.Errorf("on the server itself: %v", out)
	}
	a.setup()
	if code, _ := a.json("POST", "/api/v1/setup/admin", body); code != 409 {
		t.Errorf("second setup: %d", code)
	}
}

func TestSettingsLimits(t *testing.T) {
	a := newTestApp(t)
	if _, out := a.json("GET", "/api/v1/settings", nil); len(out) != 4 {
		t.Errorf("told a stranger: %v", out)
	}
	a.setup()
	_, all := a.json("GET", "/api/v1/settings", nil)
	if len(all) != len(settingsDefaults) {
		t.Errorf("%d settings, want %d", len(all), len(settingsDefaults))
	}
	for key, allowed := range settingsAllowed {
		for v := range allowed {
			if code, _ := a.json("PUT", "/api/v1/settings", map[string]string{key: v}); code != 200 {
				t.Errorf("%s=%q: %d", key, v, code)
			}
		}
	}
	for key := range settingsDefaults {
		for _, v := range []any{"", " ", "-1", "0x10", "99999999999999999999", "TRUE", "٣", nil, 5, []string{"20"}, strings.Repeat("7", 5)} {
			if code, _ := a.json("PUT", "/api/v1/settings", map[string]any{key: v}); code != 400 {
				t.Errorf("%s=%v: %d", key, v, code)
			}
		}
	}
	for _, key := range []string{restartPendingKey, "unknown", ""} {
		if code, _ := a.json("PUT", "/api/v1/settings", map[string]string{key: "{}"}); code != 400 {
			t.Errorf("key %q: %d", key, code)
		}
	}
	// One bad key: nothing is written.
	a.json("PUT", "/api/v1/settings", map[string]string{"default_view": "list"})
	a.json("PUT", "/api/v1/settings", map[string]string{"default_view": "grid", "zzz": "1"})
	if _, out := a.json("GET", "/api/v1/settings", nil); out["default_view"] != "list" {
		t.Error("half of a refused request was applied")
	}
}

func (a *testApp) upload(parts [][3]string) (int, map[string]any) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts { // path ("" = none), file name, content
		if p[0] != "" {
			mw.WriteField("paths", p[0])
		}
		fw, _ := mw.CreateFormFile("files", p[1])
		io.WriteString(fw, p[2])
	}
	mw.Close()
	w := a.do("POST", "/api/v1/files/upload?dir="+a.dir, &buf, mw.FormDataContentType())
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestUpload(t *testing.T) {
	a := newTestApp(t).setup()
	code, out := a.upload([][3]string{
		{"sub/dir/a.txt", "a.txt", "one"}, {"../../evil", "evil", "x"}, {"b.txt", "b.txt", "two"}, {"b.txt", "b.txt", "again"},
	})
	if code != 200 || len(out["uploaded"].([]any)) != 2 || len(out["failed"].([]any)) != 2 {
		t.Fatalf("%d %v", code, out)
	}
	for name, want := range map[string]string{"sub/dir/a.txt": "one", "b.txt": "two"} {
		if got, _ := os.ReadFile(filepath.Join(a.dir, name)); string(got) != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(a.dir, "../../evil")); err == nil {
		t.Error("written outside")
	}
	if code, _ := a.upload([][3]string{{"big", "big", strings.Repeat("x", 1<<20+1)}}); code != 413 {
		t.Errorf("over the limit: %d", code)
	}
	if code, _ := a.upload(nil); code != 400 {
		t.Errorf("nothing sent: %d", code)
	}
	// Without a length the limit is noticed on the way; nothing stays behind.
	r, wr := io.Pipe()
	mw := multipart.NewWriter(wr)
	go func() {
		fw, _ := mw.CreateFormFile("files", "c.bin")
		io.Copy(fw, io.LimitReader(zeros{}, 2<<20))
		mw.Close()
		wr.Close()
	}()
	if w := a.do("POST", "/api/v1/files/upload?dir="+a.dir, r, mw.FormDataContentType()); w.Code != 413 {
		t.Errorf("chunked over the limit: %d %s", w.Code, w.Body)
	}
	left, _ := filepath.Glob(filepath.Join(a.dir, ".sambly-*"))
	if _, err := os.Stat(filepath.Join(a.dir, "c.bin")); err == nil || len(left) > 0 {
		t.Error("a refused upload left something behind")
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }
