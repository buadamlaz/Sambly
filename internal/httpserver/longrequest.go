package httpserver

import (
	"io"
	"net/http"
	"time"
)

// The server-wide read/write timeouts (cmd/sambly/main.go) keep a slow or
// stalled client from holding a connection open, but they count the whole
// request: any transfer or file operation longer than 30 seconds would be
// cut off. The handlers that legitimately take longer use these instead.

// stallTimeout ends a transfer that has made no progress for this long.
const stallTimeout = 60 * time.Second

// allowLongRun lifts the time limit from a handler that works on the
// server's own disk (copy, extract, ...) and answers only when done.
func allowLongRun(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	_ = rc.SetReadDeadline(time.Time{})
}

// longUpload replaces the body's fixed deadline with one that moves along
// with every read.
func longUpload(w http.ResponseWriter, body io.ReadCloser) io.ReadCloser {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	return &movingBody{body, rc}
}

type movingBody struct {
	io.ReadCloser
	rc *http.ResponseController
}

func (b *movingBody) Read(p []byte) (int, error) {
	_ = b.rc.SetReadDeadline(time.Now().Add(stallTimeout))
	return b.ReadCloser.Read(p)
}

// longDownload does the same for a response.
func longDownload(w http.ResponseWriter) http.ResponseWriter {
	return &movingWriter{w, http.NewResponseController(w)}
}

type movingWriter struct {
	http.ResponseWriter
	rc *http.ResponseController
}

func (m *movingWriter) Unwrap() http.ResponseWriter { return m.ResponseWriter }

func (m *movingWriter) Write(p []byte) (int, error) {
	_ = m.rc.SetWriteDeadline(time.Now().Add(stallTimeout))
	return m.ResponseWriter.Write(p)
}
