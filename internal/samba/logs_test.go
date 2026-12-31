package samba

import "testing"

// realSmbdLogSample is captured verbatim from a real production
// log.smbd (2026-09-17), not hand-written -- see the project's own
// lesson from status_test.go and nettraffic_test.go about parsers
// written against assumed rather than real formats.
const realSmbdLogSample = `[2026/09/14 22:06:09.452030,  0] ../../source3/smbd/smb2_service.c:168(chdir_current_service)
  chdir_current_service: vfs_ChDir(/home/alice_test) failed: Permission denied. Current token: uid=1001, gid=1002, 2 groups: 1002 1004
[2026/09/13 20:03:35.622597,  0] ../../source3/modules/vfs_full_audit.c:755(smb_full_audit_connect)
  smb_full_audit_connect: Invalid success operations list. Failing connect
[2026/09/17 15:44:44.979874,  0] ../../source3/param/loadparm.c:3461(process_usershare_file)
  process_usershare_file: stat of /var/lib/samba/usershares/old-session failed. Permission denied
`

func TestParseSmbdLogRealProductionFormat(t *testing.T) {
	entries := parseSmbdLog([]byte(realSmbdLogSample))
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d: %+v", len(entries), entries)
	}

	e := entries[0]
	if e.TimeRaw != "2026/09/14 22:06:09" {
		t.Errorf("entry 0: wrong timestamp, got %q", e.TimeRaw)
	}
	if e.Time.IsZero() {
		t.Errorf("entry 0: Time failed to parse from %q", e.TimeRaw)
	}
	if e.Level != 0 {
		t.Errorf("entry 0: expected level 0, got %d", e.Level)
	}
	if e.Source != "../../source3/smbd/smb2_service.c:168" {
		t.Errorf("entry 0: wrong source, got %q", e.Source)
	}
	if e.Func != "chdir_current_service" {
		t.Errorf("entry 0: wrong func, got %q", e.Func)
	}
	if e.Service != "smb2_service" {
		t.Errorf("entry 0: wrong service, got %q", e.Service)
	}
	if e.Message != "chdir_current_service: vfs_ChDir(/home/alice_test) failed: Permission denied. Current token: uid=1001, gid=1002, 2 groups: 1002 1004" {
		t.Errorf("entry 0: wrong message, got %q", e.Message)
	}
	if e.Bucket != "error" {
		t.Errorf("entry 0: expected bucket 'error' for a level-0 permission failure, got %q", e.Bucket)
	}
}

func TestParseSmbdLogEmpty(t *testing.T) {
	if entries := parseSmbdLog([]byte("")); len(entries) != 0 {
		t.Fatalf("expected no entries from empty input, got %d", len(entries))
	}
}

func TestParseSmbdLogDropsUnattachedLeadingLines(t *testing.T) {
	// Simulates seeking into the middle of a large file and landing
	// mid-message, before any recognizable header.
	data := "  a stray continuation line with no header\n" + realSmbdLogSample
	entries := parseSmbdLog([]byte(data))
	if len(entries) != 3 {
		t.Fatalf("expected the unattached leading line to be dropped, leaving 3 entries, got %d", len(entries))
	}
}

func TestClassifyBucketAuthKeywordOverridesLevel(t *testing.T) {
	if b := classifyBucket(0, "check_ntlm_password", "authentication failed"); b != "auth" {
		t.Errorf("expected an auth-keyword message to classify as 'auth' regardless of level, got %q", b)
	}
}

func TestClassifyBucketByLevel(t *testing.T) {
	cases := map[int]string{0: "error", 1: "warn", 2: "info", 5: "info"}
	for level, want := range cases {
		if got := classifyBucket(level, "some_func", "an unremarkable message"); got != want {
			t.Errorf("level %d: expected bucket %q, got %q", level, want, got)
		}
	}
}

func TestClassifyBucketStartupBannerIsNotAnError(t *testing.T) {
	// Verbatim from a real Ubuntu 26.04 host.
	banner := "smbd version 4.23.6-Ubuntu-4.23.6+dfsg-1ubuntu2.8 started.\nCopyright Andrew Tridgell and the Samba Team 1992-2025"
	if got := classifyBucket(0, "main", banner); got != "info" {
		t.Errorf("startup banner: bucket = %q, want info", got)
	}
	if got := classifyBucket(0, "main", "smbd version mismatch, exiting"); got != "error" {
		t.Errorf("other level-0 message: bucket = %q, want error", got)
	}
}

func TestResolveLogPath(t *testing.T) {
	if got := ResolveLogPath(Smbd, map[string]string{}); got != "/var/log/samba/log.smbd" {
		t.Errorf("expected the default path with no 'log file' directive, got %q", got)
	}
	if got := ResolveLogPath(Smbd, map[string]string{"log file": "/var/log/samba/log.%m"}); got != "/var/log/samba/log.smbd" {
		t.Errorf("expected %%m resolved to smbd, got %q", got)
	}
	if got := ResolveLogPath(Nmbd, nil); got != "/var/log/samba/log.nmbd" {
		t.Errorf("nmbd's own log: got %q", got)
	}
}

func TestLevelZeroThatIsNoError(t *testing.T) {
	for msg, want := range map[string]string{
		"dump_workgroups()\ndump workgroup on subnet 192.0.2.4: netmask= 255.255.240.0:\nWORKGROUP(1) current master browser = UNKNOWN": "info",
		"queue_query_name: interface 1 has NULL IP address !":                                                                           "warn",
		"daemon 'nmbd' : No local IPv4 non-loopback interfaces available, waiting for interface ...":                                    "warn",
		"open_sockets_smbd: No sockets available to bind to.":                                                                           "error",
	} {
		if got := classifyBucket(0, "f", msg); got != want {
			t.Errorf("%q: %s, want %s", msg, got, want)
		}
	}
}
