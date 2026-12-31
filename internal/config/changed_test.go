package config

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sambly.yaml")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const start = "server:\n  listen: \"127.0.0.1:7262\"\nfilesystem:\n  allowed_dirs: [\"/srv\"]\n"
	write(start)
	running, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()

	for name, c := range map[string]struct {
		file, want, err string
	}{
		"same":                 {start, "", ""},
		"comment and order":    {"# x\nfilesystem: {allowed_dirs: [/srv]}\nserver: {listen: \"127.0.0.1:7262\", trusted_proxies: []}\n", "", ""},
		"two settings":         {start + "  max_upload_mb: 5\nsecurity:\n  cookie_secure: true\n", "filesystem.max_upload_mb security.cookie_secure", ""},
		"other address":        {strings.Replace(start, "127.0.0.1", "0.0.0.0", 1), "server.listen", ""},
		"misspelt":             {"filesystem:\n  alowed_dirs: [\"/srv\"]\n", "", "alowed_dirs"},
		"not yaml":             {"server:\n\tlisten: x\n", "", "line 2"},
		"relative folder":      {"filesystem:\n  allowed_dirs: [\"srv\"]\n", "", "absolute"},
		"port in use":          {strings.Replace(start, "127.0.0.1:7262", taken.Addr().String(), 1), "", "address already in use"},
		"address without port": {strings.Replace(start, "127.0.0.1:7262", "127.0.0.1", 1), "", "server.listen"},
	} {
		write(c.file)
		got, err := Changed(running, path)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: error %v, want %q", name, err, c.err)
			}
			continue
		}
		if err != nil || !slices.Equal(got, strings.Fields(c.want)) {
			t.Errorf("%s: %v %v, want %q", name, got, err, c.want)
		}
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Changed(running, path); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("without a file: %v", err)
	}
}
