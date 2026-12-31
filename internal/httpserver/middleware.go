package httpserver

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/buadamlaz/sambly/internal/config"
)

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// requestID assigns a correlation id to every request, echoed back on the
// response and available to handlers/audit logging via the context.
func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newRequestID()
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(withRequestID(r.Context(), id)))
	})
}

// securityHeaders sets defense-in-depth headers on every response.
// script-src stays 'self' only; style-src allows 'unsafe-inline' because
// the frontend still carries inline style attributes. Nothing is loaded from another host. See
// docs/SECURITY.md for the rationale and the
// plan to tighten this once styles move to external stylesheets.
func securityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; base-uri 'self'; object-src 'none'; form-action 'self'; " +
		"frame-ancestors 'none'; script-src 'self'; " +
		"style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data:; font-src 'self'; connect-src 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), usb=()")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// recoverPanic converts a panic in a handler into a 500 response instead of
// crashing the server or leaking a stack trace to the client.
func recoverPanic(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.ErrorContext(r.Context(), "panic recovered", "error", rec, "path", r.URL.Path)
					writeJSONError(w, http.StatusInternalServerError, "internal_error", "An unexpected error occurred.", requestIDFrom(r.Context()))
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// accessLog emits one structured line per request.
func accessLog(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(sw, r)
			logger.InfoContext(r.Context(), "request",
				"method", r.Method, "path", r.URL.Path, "status", sw.status,
				"duration_ms", time.Since(start).Milliseconds(), "request_id", requestIDFrom(r.Context()))
		})
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the real connection.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// maxJSONBodyBytes caps every request body except the upload endpoint
// (which sets its own, much larger, config-driven limit via
// filesystem.max_upload_mb) at a size that's still generous for any JSON
// payload or smb.conf text this app ever sends or accepts. Without this,
// a handler that decodes the whole body into memory (e.g. PUT
// /api/v1/samba/conf, which holds the entire proposed smb.conf text) has
// no bound on how much memory or temp-file disk a single request can
// consume.
const maxJSONBodyBytes = 4 << 20 // 4 MiB

// limitBody applies maxJSONBodyBytes to every route except the upload and
// text-editor save endpoints, which manage their own limits.
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/files/upload", "/api/v1/files/write":
			// both set their own
		default:
			r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

func chain(h http.Handler, mw ...func(http.Handler) http.Handler) http.Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	return h
}

// clientIP returns the request's source address, only trusting
// X-Forwarded-For when it arrived through a configured trusted proxy.
// See docs/SECURITY.md §"Trust proxy settings" — spoofed forwarding
// headers must never influence audit IPs or rate limiting unless the
// operator has explicitly deployed a trusted reverse proxy.
func clientIP(r *http.Request, trustedProxies []string) string {
	remoteIP, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remoteIP = r.RemoteAddr
	}
	if !isTrustedProxy(trustedProxies, remoteIP) {
		return remoteIP
	}
	// Each proxy appends the address it saw, so only the end of the list is
	// trustworthy: whatever is on the left came from the client itself.
	// Walk back over our own proxies to the first address that isn't one.
	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(parts[i]))
		if ip == nil {
			break
		}
		remoteIP = ip.String()
		if !isTrustedProxy(trustedProxies, remoteIP) {
			break
		}
	}
	return remoteIP
}

func isTrustedProxy(trusted []string, ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(trusted, func(t string) bool {
		p, err := config.ParseProxy(t)
		return err == nil && p.Contains(a.Unmap().WithZone(""))
	})
}
