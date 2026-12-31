package httpserver

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/buadamlaz/sambly/internal/i18n"
	"github.com/buadamlaz/sambly/locales"
)

// TestEveryAPIErrorCodeHasATranslation guards against exactly the bug this
// test was added for: a new apiError(...) call introducing a code with no
// matching "errors.<code>" key in one or both locale files. Bundle.T falls
// back to returning the raw "errors.<code>" key when a translation is
// missing, which is not a Go error and would otherwise only surface as an
// ugly literal string in the API response of whatever endpoint hit it --
// exactly what happened with share_path_is_file before this test existed.
func TestEveryAPIErrorCodeHasATranslation(t *testing.T) {
	codes := apiErrorCodesInPackage(t)
	if len(codes) == 0 {
		t.Fatal("found zero apiError(...) call sites -- the scanning regex is probably broken")
	}

	bundle, err := i18n.Load(locales.FS, "en")
	if err != nil {
		t.Fatalf("loading locale bundle: %v", err)
	}

	for _, code := range codes {
		key := "errors." + code
		for _, locale := range []string{"en", "tr"} {
			if got := bundle.T(locale, key, nil); got == key {
				t.Errorf("missing %s translation for error code %q (apiError falls back to the literal key %q)", locale, code, key)
			}
		}
	}
}

var apiErrorCallPattern = regexp.MustCompile(`apiError\([^,]+,[^,]+,\s*http\.Status\w+,\s*"([a-z_]+)"`)

// apiErrorCodesInPackage scans every non-test .go file in this package's
// directory for apiError(w, r, http.StatusXxx, "code", ...) call sites and
// returns the distinct set of string-literal codes found.
func apiErrorCodesInPackage(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	var codes []string
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range apiErrorCallPattern.FindAllStringSubmatch(string(content), -1) {
			code := m[1]
			if !seen[code] {
				seen[code] = true
				codes = append(codes, code)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking package source: %v", err)
	}
	return codes
}
