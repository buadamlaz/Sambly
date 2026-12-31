package httpserver

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/buadamlaz/sambly/internal/config"
)

func TestRestartSelf(t *testing.T) {
	a := newTestApp(t).setup()
	path := filepath.Join(t.TempDir(), "sambly.yaml")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const start = "filesystem:\n  allowed_dirs: [\"/srv\"]\n"
	write(start)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	restarts, ready := 0, true
	a.srv.cfg, a.srv.ConfigPath = cfg, path
	a.srv.Restart = func() bool {
		if ready {
			restarts++
		}
		return ready
	}

	if code, got := a.json("GET", "/api/v1/sambly", nil); code != http.StatusOK || len(got["changed"].([]any)) != 0 || got["config_error"] != "" || got["config_path"] != path {
		t.Fatalf("unchanged file: %d %v", code, got)
	}

	write("filesystem:\n  alowed_dirs: [\"/srv\"]\n")
	if _, got := a.json("GET", "/api/v1/sambly", nil); got["config_error"] != "line 2: field alowed_dirs not found" {
		t.Errorf("message: %q", got["config_error"])
	}
	if code, got := a.json("POST", "/api/v1/sambly/restart", nil); code != http.StatusConflict || got["code"] != "own_config_invalid" || restarts != 0 {
		t.Errorf("restart with a broken file: %d %v, %d restarts", code, got, restarts)
	}
	write("filesystem:\n\tallowed_dirs: x\n")
	if _, got := a.json("GET", "/api/v1/sambly", nil); !strings.HasPrefix(got["config_error"].(string), "line 2: ") {
		t.Errorf("message: %q", got["config_error"])
	}

	write(start + "  max_upload_mb: 7\n")
	if _, got := a.json("GET", "/api/v1/sambly", nil); len(got["changed"].([]any)) != 1 || got["changed"].([]any)[0] != "filesystem.max_upload_mb" {
		t.Errorf("changed: %v", got)
	}
	ready = false
	if code, got := a.json("POST", "/api/v1/sambly/restart", nil); code != http.StatusConflict || got["code"] != "restart_not_now" {
		t.Errorf("while an update is on trial: %d %v", code, got)
	}
	ready = true
	if code, _ := a.json("POST", "/api/v1/sambly/restart", nil); code != http.StatusAccepted || restarts != 1 {
		t.Errorf("restart: %d, %d restarts", code, restarts)
	}
}
