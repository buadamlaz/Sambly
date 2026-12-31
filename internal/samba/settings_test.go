package samba

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

func testShare(t *testing.T, content, name string) Share {
	t.Helper()
	sh, ok := FindShare(content, name)
	if !ok {
		t.Fatalf("share %q is gone from:\n%s", name, content)
	}
	return sh
}

func TestSyncFileAuditFollowsTheServerWideSetting(t *testing.T) {
	const base = `[global]
   workgroup = NOVA

[plain]
   path = /srv/plain

[bin]
   path = /srv/bin
   # kept
   vfs objects = recycle
   recycle:keeptree = yes

[own]
   path = /srv/own
   vfs objects = recycle full_audit
   full_audit:success = mkdirat renameat unlinkat write
`
	on := SyncFileAudit(base, ApplySetGlobalDirectives(base, SetFileAuditAll(GlobalDirectives(base), true)))
	if !FileAuditAll(on) {
		t.Fatalf("not on:\n%s", on)
	}
	for _, want := range []string{"   vfs objects = recycle full_audit\n   recycle:keeptree", "# kept", "full_audit:success = " + FullAuditSuccessOps} {
		if !strings.Contains(on, want) {
			t.Errorf("missing %q in:\n%s", want, on)
		}
	}
	if strings.Contains(on, legacyFullAuditOps+"\n") {
		t.Errorf("the old operation list, which records no writes, is still there:\n%s", on)
	}
	// Only [own] chose auditing itself.
	for name, want := range map[string]bool{"plain": false, "bin": false, "own": true} {
		if got := testShare(t, on, name).Audit; got != want {
			t.Errorf("%s: Audit = %v, want %v", name, got, want)
		}
	}
	// Editing a share meanwhile must not drop it out of the auditing.
	edited, _ := ApplyUpdateShare(on, testShare(t, on, "bin"))
	edited = SyncFileAudit(edited, edited)
	if d := parseDirectives(splitBlocks(edited)[3].raw); d["vfs objects"] != "recycle full_audit" || d["full_audit:success"] != "" {
		t.Errorf("edited share: %v", d)
	}

	off := SyncFileAudit(on, ApplySetGlobalDirectives(on, SetFileAuditAll(GlobalDirectives(on), false)))
	if want := strings.Replace(base, legacyFullAuditOps, FullAuditSuccessOps, 1); off != want {
		t.Errorf("on and off again changed the file:\n%s\nwant:\n%s", off, want)
	}
}

func TestParseFileOps(t *testing.T) {
	const out = `{"MESSAGE":"ayse|10.0.0.5|pwrite_send|ok|/srv/a|b.bin","__REALTIME_TIMESTAMP":"1798629690617281"}
{"MESSAGE":"ayse|10.0.0.5|pwrite_send|ok|/srv/a|b.bin","__REALTIME_TIMESTAMP":"1798629690000000"}
{"MESSAGE":"pam_unix(samba:session): session closed for user ayse","__REALTIME_TIMESTAMP":"1"}
{"MESSAGE":"ayse|10.0.0.5|renameat|ok|/srv/x|/srv/.recycle/./x","__REALTIME_TIMESTAMP":"2"}
{"MESSAGE":"ayse|10.0.0.5|renameat|ok|/srv/x|/srv/y","__REALTIME_TIMESTAMP":"2"}
{"MESSAGE":[97,124,98,124,117,110,108,105,110,107,97,116,124,111,107,124,47,255],"__REALTIME_TIMESTAMP":"3"}
{"MESSAGE":"cut o`
	ops := parseFileOps(out)
	if len(ops) != 4 {
		t.Fatalf("%d operations: %+v", len(ops), ops)
	}
	if o := ops[0]; o.Op != "write" || o.Count != 2 || o.Path != "/srv/a|b.bin" || o.Time.Unix() != 1798629690 {
		t.Errorf("write: %+v", o)
	}
	if o := ops[1]; o.Op != "delete" || o.To != "/srv/.recycle/x" {
		t.Errorf("into the recycle bin: %+v", o)
	}
	if o := ops[2]; o.Op != "rename" || o.Path != "/srv/x" || o.To != "/srv/y" {
		t.Errorf("rename: %+v", o)
	}
	if o := ops[3]; o.Op != "delete" || o.Path != "/\uFFFD" {
		t.Errorf("non-UTF-8 name: %+v", o)
	}
}

// Every case was checked against smbd 4.23 with "bind interfaces only".
func TestNetInterfaceMatchesLikeSmbd(t *testing.T) {
	eth := NetInterface{Name: "eth0", Addrs: []netip.Prefix{netip.MustParsePrefix("192.0.2.2/24")}}
	for entry, want := range map[string]bool{
		"eth0": true, "ETH0": true, "eth*": true, "192.0.2.2": true, "192.0.2.2/24": true, "192.0.2.0/24": true,
		"192.0.2.2/32": true, "192.0.2.0/255.255.255.0": true, "192.0.0.0/16": true, "192.0.2.0/25": true,
		"eth1": false, "192.0.2.99": false, "192.0.2.99/24": false, "192.0.2.0/16": false, "10.88.0.0/24": false, "192.0.2.2/33": false,
	} {
		if got := eth.Matches(entry); got != want {
			t.Errorf("%q: %v, want %v", entry, got, want)
		}
	}
}

func TestNetInterfaceKind(t *testing.T) {
	for name, want := range map[string]string{
		"eth0": "lan", "enp3s0": "lan", "br0": "lan", "br-lan": "lan", "docker0": "docker", "br-d74be77e5ed3": "docker",
		"tailscale0": "vpn", "wg0": "vpn",
	} {
		n := NetInterface{Name: name, Addrs: []netip.Prefix{netip.MustParsePrefix("172.23.182.4/20")}}
		if n.Kind() != want || n.Network() != "172.23.176.0/20" {
			t.Errorf("%s: %s %s, want %s", name, n.Kind(), n.Network(), want)
		}
	}
	if k := (NetInterface{Name: "lo", Addrs: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")}}).Kind(); k != "loopback" {
		t.Errorf("lo: %s", k)
	}
}

func TestValidHostEntry(t *testing.T) {
	for entry, want := range map[string]bool{
		"192.168.1.20": true, "192.168.1.0/24": true, "192.168.1.20/32": true, "192.168.1.0/255.255.255.0": true, "192.168.1.": true,
		"10.": true, "fe80::1": true, "::1": true, "EXCEPT": true, "ALL": true, "pc.example.com": true, ".example.com": true,
		"192.168.1.0/33": false, "192.168.1.300": false, "192.168.1": false, "x/24": false, "1.2.3.4.5": false, "1.2.3.4.": false, "fe80::zz": false,
	} {
		if got := ValidHostEntry(entry); got != want {
			t.Errorf("%q: %v, want %v", entry, got, want)
		}
	}
}

func TestStartTime(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	stat := "42 (smbd: a) b) S 1 42 42 0 -1 4 1 1 0 0 1 1 0 0 20 0 1 0 90000 1 1"
	got, ok := startTime(stat, "1000.00 5.0", now)
	if want := now.Add(-100 * time.Second); !ok || !got.Equal(want) {
		t.Errorf("%v %v, want %v", got, ok, want)
	}
	if _, ok := startTime("garbage", "1", now); ok {
		t.Error("garbage accepted")
	}
}

func TestRenameSplitWithBarsInNames(t *testing.T) {
	for in, want := range map[string]string{
		"/srv/a|/srv/b":           "/srv/b",
		"/srv/odd|/x|/srv/odd|/y": "/srv/odd|/y",
		"/a|/b":                   "/b",
	} {
		i := renameSplit(in)
		if i < 0 || in[i+1:] != want {
			t.Errorf("%q split at %d", in, i)
		}
	}
}

func TestContinuedLineIsNoSection(t *testing.T) {
	blocks := splitBlocks("[global]\n   workgroup = A \\\n[s]\n[real]\n; note \\\n[after]\n")
	var names []string
	for _, b := range blocks {
		names = append(names, b.name)
	}
	if got := strings.Join(names, ","); got != ",global,real,after" {
		t.Errorf("sections: %q", got)
	}
}

func TestShareNamesCannotLookLikeOptions(t *testing.T) {
	if ValidShareName("-x") || !ValidShareName("x-") || !ValidShareName("_x") {
		t.Error("leading dash rule")
	}
}

func TestOpenLogTakesOnlyRegularFiles(t *testing.T) {
	if _, _, err := OpenLog(t.TempDir()); err == nil {
		t.Error("a directory was opened as a log")
	}
	if _, _, err := OpenLog("/dev/zero"); err == nil {
		t.Error("a device was opened as a log")
	}
}
