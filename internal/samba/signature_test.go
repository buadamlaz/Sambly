package samba

import (
	"maps"
	"strings"
	"testing"
)

func canonicalTop() string {
	return strings.TrimRight(confHeader, "\n") + "\n\n" + globalSettingsLine + "\n\n"
}

const signatureBody = "[global]\n   # a comment inside [global] stays\n   workgroup = WORKGROUP\n\n" + sharesLine + "\n\n[Films]\n   path = /srv/films\n"

func TestApplySignature(t *testing.T) {
	damaged := strings.Replace(canonicalTop(), "# ", "", 3)
	cases := map[string]string{
		"no top at all":           "",
		"already canonical":       canonicalTop(),
		"damaged banner":          damaged,
		"half the banner deleted": canonicalTop()[len(canonicalTop())/2:],
		"debian introduction": "#\n# Sample configuration file for the Samba suite for Debian GNU/Linux.\n#\n" +
			"# errors.\n\n#======================= Global Settings =======================\n\n",
		"banner followed by the debian introduction": strings.TrimRight(confHeader, "\n") + "\n\n#\n# Sample configuration file\n; x = y\n\n",
		"duplicated banner":                          canonicalTop() + canonicalTop(),
	}
	want := canonicalTop() + signatureBody
	for name, top := range cases {
		got := ApplySignature(top + signatureBody)
		if got != want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
		if again := ApplySignature(got); again != got {
			t.Errorf("%s: not idempotent", name)
		}
	}
}

// A setting above the first section is a real [global] setting to Samba.
// Losing it silently would change the server's behavior.
func TestApplySignatureKeepsSettingsAboveFirstSection(t *testing.T) {
	got := ApplySignature("# intro\nserver min protocol = SMB3\n# note\nhosts allow = 10.0.0.0/8 \\\n   192.168.0.0/16\n\n" + signatureBody)
	want := canonicalTop() + "server min protocol = SMB3\nhosts allow = 10.0.0.0/8 \\\n   192.168.0.0/16\n\n" + signatureBody
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if again := ApplySignature(got); again != got {
		t.Error("not idempotent")
	}
}

// Losing this header would silently turn the share's settings into
// [global] ones.
func TestApplySignatureNeverDropsASectionHeader(t *testing.T) {
	for _, head := range []string{"[films] ; note", "[films] # note"} {
		body := head + "\n   path = /srv/films\n"
		if got := ApplySignature("# intro\n" + body); got != canonicalTop()+body {
			t.Errorf("%q: got %q", head, got)
		}
	}
	malformed := "# intro\n[films\n   path = /srv/films\n\n[global]\n"
	if got := ApplySignature(malformed); got != malformed {
		t.Errorf("malformed header: file was changed: %q", got)
	}
}

func TestDeleteShareStopsAtCommentedHeader(t *testing.T) {
	got, ok := ApplyDeleteShare("[global]\n\n[a]\n   path = /a\n\n[b] ; keep\n   path = /b\n", "a")
	if !ok || !strings.Contains(got, "[b] ; keep") || strings.Contains(got, "/a") {
		t.Errorf("ok=%v got %q", ok, got)
	}
}

func TestApplySignatureLeavesSharesReadable(t *testing.T) {
	out := ApplySignature(sampleConf)
	if a, b := len(ListShares(sampleConf)), len(ListShares(out)); a != b {
		t.Errorf("shares: %d before, %d after", a, b)
	}
	if a, b := GlobalDirectives(sampleConf)["workgroup"], GlobalDirectives(out)["workgroup"]; a != b {
		t.Errorf("workgroup: %q before, %q after", a, b)
	}
}

// The project link is part of the banner, indented exactly like the
// "IMPORTANT:" line, and comes back when someone removes or damages it.
func TestBannerCarriesTheProjectLink(t *testing.T) {
	const link = "https://github.com/buadamlaz/Sambly"
	indent := func(text, word string) string {
		for _, line := range strings.Split(text, "\n") {
			if before, _, ok := strings.Cut(line, word); ok {
				return before
			}
		}
		return "missing"
	}
	good := ApplySignature("[global]\n   workgroup = W\n")
	if got, want := indent(good, link), indent(good, "IMPORTANT:"); got != want {
		t.Errorf("link indented with %q, IMPORTANT with %q", got, want)
	}
	for _, damaged := range []string{
		strings.Replace(good, link, "", 1),
		strings.Replace(good, "\t\t\t"+link, " "+link, 1),
		strings.Replace(good, link, "https://example.com", 1),
	} {
		if ApplySignature(damaged) != good {
			t.Errorf("not repaired:\n%s", damaged)
		}
	}
}

func TestCleanComments(t *testing.T) {
	src := "# Ubuntu intro\n\n[global] ; note\n\n   # about\n   workgroup = W   \n; off = yes\n   server string = a # b ; c\n   hosts allow = 10.0.0. \\\n#not a comment here\n# a comment never continues \\\n   log level = 1\n\n\n\n#=== Shares ===\n[x]\n   path = /x"
	got := CleanComments(src)
	body := "[global]\n   workgroup = W\n   server string = a # b ; c\n   hosts allow = 10.0.0. \\\n#not a comment here\n   log level = 1\n\n" + sharesLine + "\n\n[x]\n   path = /x\n"
	if got != ApplySignature(body) {
		t.Errorf("got\n%s", got)
	}
	if CleanComments(got) != got {
		t.Error("not stable")
	}
	if !strings.HasPrefix(got, strings.TrimRight(confHeader, "\n")) {
		t.Error("the banner must be there even though the source had none")
	}
	if !maps.Equal(GlobalDirectives(src), GlobalDirectives(got)) {
		t.Error("a setting changed")
	}
}

func TestSharesLine(t *testing.T) {
	const g = "[global]\n   workgroup = W\n"
	const want = g + "\n" + sharesLine + "\n\n"
	for name, c := range map[string]struct{ in, out string }{
		"added":        {g + "[x]\n   path = /x\n", want + "[x]\n   path = /x\n"},
		"ubuntu's own": {g + "\n#======================= Share Definitions =======================\n\n# about x\n[x]\n", want + "# about x\n[x]\n"},
		"comment kept": {g + "\n# global note\n\n# about x\n[x]\n", g + "\n# global note\n\n" + sharesLine + "\n\n# about x\n[x]\n"},
		"misplaced":    {"[global]\n" + sharesLine + "\n   workgroup = W\n\n[x]\n\n" + sharesLine + "\n[y]\n", want + "[x]\n\n[y]\n"},
		"doubled":      {want + sharesLine + "\n[x]\n", want + "[x]\n"},
		"no share":     {want, g},
		"only global":  {g, g},
	} {
		got := ApplySignature(c.in)
		got = got[strings.Index(got, "[global]"):]
		if got != c.out {
			t.Errorf("%s: got\n%q\nwant\n%q", name, got, c.out)
		}
		if again := ApplySignature(got); again[strings.Index(again, "[global]"):] != got {
			t.Errorf("%s: not stable", name)
		}
	}
	// Creating and deleting the only share, and a new global setting.
	c := ApplySignature(ApplyCreateShare(ApplySignature(g), Share{Name: "x", Path: "/x"}))
	if strings.Count(c, sharesLine) != 1 || strings.Index(c, sharesLine) > strings.Index(c, "[x]") {
		t.Errorf("after create:\n%s", c)
	}
	set := ApplySignature(ApplySetGlobalDirectives(c, []Directive{{"log level", "1"}}))
	if strings.Index(set, "log level") > strings.Index(set, sharesLine) {
		t.Errorf("a global setting landed under Shares:\n%s", set)
	}
	if d, _ := ApplyDeleteShare(c, "x"); ApplySignature(d) != ApplySignature(g) {
		t.Errorf("after delete:\n%q", ApplySignature(d))
	}
}
