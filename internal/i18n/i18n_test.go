package i18n

import (
	"strings"
	"testing"

	"github.com/buadamlaz/sambly/locales"
)

// A language without a form for "one" must get its own plain text for it, not
// the English one.
func TestPluralFormsDontComeFromEnglish(t *testing.T) {
	b, err := Load(locales.FS, "en")
	if err != nil {
		t.Fatal(err)
	}
	for k := range b.All("ja") {
		if strings.HasSuffix(k, "_one") {
			t.Error(k)
		}
	}
	if b.All("en")["users.member_count_one"] == "" || b.All("xx")["app.cancel"] != "Cancel" {
		t.Error("English is not complete")
	}
}
