package locales

import (
	"encoding/json"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	placeholder = regexp.MustCompile(`\{[a-z]+\}`)
	pluralForm  = regexp.MustCompile(`_(zero|one|two|few|many)$`)
)

func load(t *testing.T, lang string) map[string]string {
	t.Helper()
	files, err := fs.Glob(FS, lang+"/*.json")
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{}
	for _, f := range files {
		data, err := FS.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var kv map[string]string
		if err := json.Unmarshal(data, &kv); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for k, v := range kv {
			all[strings.TrimPrefix(f, lang+"/")+" "+k] = v
		}
	}
	return all
}

// Every language has every text of the English one, with the same
// placeholders, and nothing else but plural forms of its own.
func TestLanguagesAreComplete(t *testing.T) {
	en := load(t, "en")
	dirs, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		got := load(t, d.Name())
		for k, want := range en {
			v, ok := got[k]
			if !ok && !pluralForm.MatchString(k) {
				t.Errorf("%s: %s is missing", d.Name(), k)
			}
			if ok && strings.TrimSpace(v) == "" {
				t.Errorf("%s: %s is empty", d.Name(), k)
			}
			if ok && !pluralForm.MatchString(k) && !slices.Equal(placeholders(want), placeholders(v)) {
				t.Errorf("%s: %s: placeholders %v, want %v", d.Name(), k, placeholders(v), placeholders(want))
			}
		}
		for k := range got {
			base := pluralForm.ReplaceAllString(k, "")
			if _, ok := en[k]; !ok && en[base] == "" {
				t.Errorf("%s: %s is unknown", d.Name(), k)
			}
		}
	}
	// The interface's own list (frontend/src/i18n.js) names the same ones.
	src, err := os.ReadFile("../frontend/src/i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	var listed, have []string
	for _, m := range regexp.MustCompile(`\['([a-zA-Z-]+)', '`).FindAllStringSubmatch(string(src), -1) {
		listed = append(listed, m[1])
	}
	for _, d := range dirs {
		have = append(have, d.Name())
	}
	slices.Sort(listed)
	if !slices.Equal(listed, have) {
		t.Errorf("i18n.js lists %v, there are %v", listed, have)
	}
}

func placeholders(s string) []string {
	p := placeholder.FindAllString(s, -1)
	slices.Sort(p)
	return p
}
