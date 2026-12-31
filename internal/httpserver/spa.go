package httpserver

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
)

// spaHandler serves the static frontend, but falls back to index.html
// for any GET/HEAD path that doesn't match a real file -- so a client-
// side route like /users survives a page refresh or a bookmark instead
// of 404ing. web/js/shell.js is the source of truth for which paths are
// real routes; this handler doesn't need to know the list, since
// anything that isn't an actual static file is, by definition, a
// client-side route (or a typo, which also gets index.html and then
// the frontend's own "not found" handling, if any).
type spaHandler struct {
	root       fs.FS
	fileServer http.Handler
	// apiNotFound answers an unmatched /api/ request with the API's own
	// localized JSON 404.
	apiNotFound http.HandlerFunc
	// htmlAttrs returns the attributes of the page's <html>.
	htmlAttrs func(*http.Request) string
}

func (h spaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A request under /api/ ever reaching this catch-all means no
	// registered route matched it for this exact method+path combination
	// -- either a real typo'd endpoint, or (the case actually found in use)
	// a wrong method against a real path, e.g. a GET against a POST-only
	// route like /api/v1/auth/login. Go's ServeMux only auto-generates a
	// 405 when two patterns share the exact same literal path under
	// different methods; a lone single-method route plus this catch-all
	// doesn't trigger that, so without this check the request fell
	// through to here and got a 200 with the HTML shell -- harmless
	// (nothing it couldn't already do by loading the page directly), but
	// wrong: an API path should never answer with an HTML document.
	// Answering the API's own JSON error shape here, rather than
	// index.html, is correct regardless of which of the two causes
	// applies.
	if strings.HasPrefix(r.URL.Path, "/api/") {
		h.apiNotFound(w, r)
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}

	// Force revalidation on every load instead of letting the browser's
	// heuristic cache serve a stale JS/CSS file after a deploy -- this
	// project's frontend changes every session. http.ServeContent (used
	// under the hood) still answers a conditional GET with a cheap 304
	// when the file genuinely hasn't changed, so this costs nothing when
	// nothing changed and guarantees fresh content when it did.
	w.Header().Set("Cache-Control", "no-cache")

	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		h.page(w, r)
		return
	}

	if f, err := h.root.Open(path); err == nil {
		f.Close()
		if strings.HasPrefix(path, "assets/") {
			// Vite names these after their content: a changed file has a
			// new name.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		h.fileServer.ServeHTTP(w, r)
		return
	}

	h.page(w, r)
}

// page sends index.html in the language and theme of this browser, so that
// it doesn't first appear in another colour until the scripts have run.
func (h spaHandler) page(w http.ResponseWriter, r *http.Request) {
	html, err := fs.ReadFile(h.root, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	html = bytes.Replace(html, []byte(`<html lang="en">`), []byte("<html "+h.htmlAttrs(r)+">"), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "Cookie")
	w.Header().Set("Content-Length", strconv.Itoa(len(html)))
	w.Write(html) // no body for HEAD: net/http sees to it
}

// htmlAttrs: only values from closed sets get into the page.
func (s *Server) htmlAttrs(r *http.Request) string {
	siteTheme := s.siteDefault(r.Context(), "default_theme")
	theme := siteTheme
	if c, err := r.Cookie(themeCookie); err == nil && validSetting("default_theme", c.Value) {
		theme = c.Value
	}
	attrs := fmt.Sprintf(`lang="%s" data-site-theme="%s" data-site-accent="%s"`,
		s.resolveLocale(r), siteTheme, s.siteDefault(r.Context(), "default_accent"))
	if theme != "system" { // without data-theme the stylesheet follows the system
		attrs += fmt.Sprintf(` data-theme="%s"`, theme)
	}
	return attrs
}
