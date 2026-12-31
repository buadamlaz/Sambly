package samba

import (
	"testing"
	"time"
)

const sampleSmbstatusOutput = `Samba version 4.17.12-Debian
smb_conf: /etc/samba/smb.conf

PID     Username     Group        Machine                                  Protocol Version  Encryption           Signing
----------------------------------------------------------------------------------------------------------------------------------
1234    alice     alice     192.168.1.50 (ipv4:192.168.1.50:54321)   SMB3_11           -                    AES-128-CMAC
5678    guest        nogroup      192.168.1.51 (ipv4:192.168.1.51:445)     SMB2_10           -                    -

Service      pid     Machine       Connected at                     Encryption   Signing
---------------------------------------------------------------------------------------------
Documents    1234    192.168.1.50  Sat Sep 14 01:00:00 2026 CEST     -            AES-128-CMAC
Media        5678    192.168.1.51  Sun Sep  7 09:05:00 2026 CEST     -            -

Locked files:
Pid          User(ID)   DenyMode   Access      R/W        Oplock           SharePath   Name              Time
--------------------------------------------------------------------------------------------------------------
1234         1000       DENY_NONE  0x100081    RDONLY     NONE             /mnt/data   report.docx       Sat Sep 14 01:05:00 2026 CEST
5678         65534      DENY_WRITE  0x120089   WRONLY     LEVEL_II         /mnt/media  movie.mkv         Sun Sep  7 09:06:12 2026 CEST
`

// realProductionSmbstatusOutput is captured verbatim (SSH, 2026-09-14)
// from the actual production server this app targets. Its timestamp
// format -- 12-hour AM/PM plus a bare 2-digit numeric UTC offset ("Mon
// Sep 14 09:23:56 PM 2026 +03") -- differs entirely from the 24-hour/
// named-timezone ctime style sampleSmbstatusOutput above assumed, and
// its Signing column value ("partial(AES-128-CMAC)") is a form that
// never showed up in that hand-written fixture either. Both would have
// silently made every connection/lock row fail to parse before
// ctimeLayouts grew multiple formats to try.
const realProductionSmbstatusOutput = `
Samba version 4.17.12-Debian
PID     Username     Group        Machine                                   Protocol Version  Encryption           Signing
----------------------------------------------------------------------------------------------------------------------------------------
3298206 alice     alice     192.168.1.101 (ipv4:192.168.1.101:10110)  SMB3_11           -                    partial(AES-128-CMAC)

Service      pid     Machine       Connected at                     Encryption   Signing
---------------------------------------------------------------------------------------------
SSL          3298206 192.168.1.101 Mon Sep 14 09:23:56 PM 2026 +03  -            -
IPC$         3298206 192.168.1.101 Mon Sep 14 09:23:42 PM 2026 +03  -            -

No locked files
`

func TestParseSmbStatusRealProductionFormat(t *testing.T) {
	st := ParseSmbStatus(realProductionSmbstatusOutput)
	if len(st.Sessions) != 1 {
		t.Fatalf("got %d sessions, want 1: %+v", len(st.Sessions), st.Sessions)
	}
	s := st.Sessions[0]
	if s.Username != "alice" || s.Protocol != "SMB3_11" {
		t.Fatalf("session = %+v", s)
	}
	if s.Signing != "partial(AES-128-CMAC)" {
		t.Fatalf("session.Signing = %q, want the real partial(...) form intact", s.Signing)
	}
	if s.IP != "192.168.1.101" {
		t.Fatalf("session.IP = %q", s.IP)
	}

	if len(st.Connections) != 2 {
		t.Fatalf("got %d connections, want 2 (SSL, IPC$): %+v", len(st.Connections), st.Connections)
	}
	c := st.Connections[0]
	if c.Service != "SSL" || c.PID != "3298206" || c.Machine != "192.168.1.101" {
		t.Fatalf("connection 0 = %+v", c)
	}
	if c.ConnectedAt.IsZero() {
		t.Fatalf("connection 0 ConnectedAt did not parse the real 12h/+offset format, raw=%q", c.ConnectedAtRaw)
	}
	if c.ConnectedAt.Year() != 2026 || c.ConnectedAt.Month().String() != "September" || c.ConnectedAt.Day() != 14 {
		t.Fatalf("connection 0 ConnectedAt = %v, want 2026-09-14", c.ConnectedAt)
	}
	if c.ConnectedAt.Hour() != 21 || c.ConnectedAt.Minute() != 23 { // 09:23 PM -> 21:23
		t.Fatalf("connection 0 ConnectedAt = %v, want 21:23 (09:23 PM)", c.ConnectedAt)
	}
}

func TestParseSmbStatusSessions(t *testing.T) {
	st := ParseSmbStatus(sampleSmbstatusOutput)
	if st.Version != "4.17.12-Debian" {
		t.Fatalf("version = %q", st.Version)
	}
	if len(st.Sessions) != 2 {
		t.Fatalf("got %d sessions, want 2: %+v", len(st.Sessions), st.Sessions)
	}
	s0 := st.Sessions[0]
	if s0.PID != "1234" || s0.Username != "alice" || s0.Group != "alice" {
		t.Fatalf("session 0 = %+v", s0)
	}
	if s0.Protocol != "SMB3_11" || s0.Encryption != "-" || s0.Signing != "AES-128-CMAC" {
		t.Fatalf("session 0 protocol fields = %+v", s0)
	}
	if s0.IP != "192.168.1.50" {
		t.Fatalf("session 0 IP = %q, want 192.168.1.50", s0.IP)
	}

	s1 := st.Sessions[1]
	if s1.Username != "guest" || s1.Protocol != "SMB2_10" {
		t.Fatalf("session 1 = %+v", s1)
	}
}

func TestParseSmbStatusConnections(t *testing.T) {
	st := ParseSmbStatus(sampleSmbstatusOutput)
	if len(st.Connections) != 2 {
		t.Fatalf("got %d connections, want 2: %+v", len(st.Connections), st.Connections)
	}
	c0 := st.Connections[0]
	if c0.Service != "Documents" || c0.PID != "1234" || c0.Machine != "192.168.1.50" {
		t.Fatalf("connection 0 = %+v", c0)
	}
	wantTime := time.Date(2026, time.September, 14, 1, 0, 0, 0, time.UTC)
	if c0.ConnectedAt.IsZero() {
		t.Fatalf("connection 0 ConnectedAt did not parse, raw=%q", c0.ConnectedAtRaw)
	}
	if c0.ConnectedAt.Year() != wantTime.Year() || c0.ConnectedAt.Month() != wantTime.Month() || c0.ConnectedAt.Day() != wantTime.Day() {
		t.Fatalf("connection 0 ConnectedAt = %v, want date matching %v", c0.ConnectedAt, wantTime)
	}

	// The single-digit-day case ("Sep  7", double space from ctime padding)
	// is the whole reason splitTrailingCtime exists -- confirm it doesn't
	// get misread as an extra column boundary.
	c1 := st.Connections[1]
	if c1.Service != "Media" || c1.PID != "5678" || c1.Machine != "192.168.1.51" {
		t.Fatalf("connection 1 = %+v (single-digit-day ctime likely mis-split)", c1)
	}
	if c1.ConnectedAt.IsZero() || c1.ConnectedAt.Day() != 7 {
		t.Fatalf("connection 1 ConnectedAt = %v, raw=%q, want day 7", c1.ConnectedAt, c1.ConnectedAtRaw)
	}
}

func TestParseSmbStatusLocks(t *testing.T) {
	st := ParseSmbStatus(sampleSmbstatusOutput)
	if len(st.Locks) != 2 {
		t.Fatalf("got %d locks, want 2: %+v", len(st.Locks), st.Locks)
	}
	l0 := st.Locks[0]
	if l0.PID != "1234" || l0.SharePath != "/mnt/data" || l0.Name != "report.docx" {
		t.Fatalf("lock 0 = %+v", l0)
	}
	if l0.RW != "RDONLY" || l0.Oplock != "NONE" {
		t.Fatalf("lock 0 mode/oplock = %+v", l0)
	}

	l1 := st.Locks[1]
	if l1.PID != "5678" || l1.SharePath != "/mnt/media" || l1.Name != "movie.mkv" {
		t.Fatalf("lock 1 = %+v (single-digit-day ctime likely mis-split)", l1)
	}
	if l1.OpenedAt.IsZero() || l1.OpenedAt.Day() != 7 {
		t.Fatalf("lock 1 OpenedAt = %v, raw=%q, want day 7", l1.OpenedAt, l1.OpenedRaw)
	}
}

func TestParseSmbStatusEmpty(t *testing.T) {
	st := ParseSmbStatus("Samba version 4.17.12-Debian\nsmb_conf: /etc/samba/smb.conf\n\nNo locked files\n")
	if len(st.Sessions) != 0 || len(st.Connections) != 0 || len(st.Locks) != 0 {
		t.Fatalf("expected all-empty status for no active sessions, got %+v", st)
	}
	if st.Version != "4.17.12-Debian" {
		t.Fatalf("version = %q", st.Version)
	}
}

func TestCloseShareRejectsNonNumericPID(t *testing.T) {
	if err := CloseShare(t.Context(), "smbd", "Documents"); err == nil {
		t.Fatal("expected an error for a non-numeric pid (must never broadcast to every smbd)")
	}
}

func TestCloseShareRejectsEmptyService(t *testing.T) {
	if err := CloseShare(t.Context(), "1234", ""); err == nil {
		t.Fatal("expected an error for an empty service name")
	}
}

func TestRowsWithoutTwoBlanks(t *testing.T) {
	st := ParseSmbStatus(`Samba version 4.19.5-Ubuntu
PID     Username     Group        Machine                                   Protocol Version  Encryption           Signing
----------------------------------------------------------------------------------------------------------------------------------------
3298206 muhasebe-ali muhasebe-ekibi 192.168.1.50 (ipv4:192.168.1.50:50000)  SMB3_11           partial(AES-128-GCM) partial(AES-128-GMAC)
77      ali          domain users 192.168.1.51 (ipv6:fe80::1:50000)         SMB3_11           -                    AES-128-GMAC

Service      pid     Machine       Connected at                     Encryption   Signing
---------------------------------------------------------------------------------------------
Eski Belgeler 2026 3298206 192.168.1.50  Mon Dec 14 09:23:56 PM 2026 +03  AES-128-GCM  AES-128-GMAC
a            77      192.168.1.51  Sun Dec  6 09:05:00 2026 CET     -            -
`)
	if len(st.Sessions) != 2 || len(st.Connections) != 2 {
		t.Fatalf("%+v", st)
	}
	if s := st.Sessions[0]; s.Username != "muhasebe-ali" || s.Group != "muhasebe-ekibi" || s.IP != "192.168.1.50" || s.Encryption != "partial(AES-128-GCM)" || s.Signing != "partial(AES-128-GMAC)" {
		t.Errorf("%+v", s)
	}
	if s := st.Sessions[1]; s.Username != "ali" || s.Group != "domain users" {
		t.Errorf("%+v", s)
	}
	if c := st.Connections[0]; c.Service != "Eski Belgeler 2026" || c.PID != "3298206" || c.Machine != "192.168.1.50" || c.Encryption != "AES-128-GCM" || c.ConnectedAt.IsZero() {
		t.Errorf("%+v", c)
	}
	if c := st.Connections[1]; c.Service != "a" || c.PID != "77" || c.Encryption != "-" {
		t.Errorf("%+v", c)
	}
}

func TestStatusFromJSON(t *testing.T) {
	st, ok := parseSmbStatusJSON(`{"version": "4.19.5-Ubuntu", "sessions": {
 "1": {"session_id": "1", "server_id": {"pid": "207"}, "username": "ali", "groupname": "domain users", "remote_machine": "E 1 X", "hostname": "ipv4:10.0.0.7:52482", "session_dialect": "SMB3_11", "encryption": {"cipher": "AES-128-GCM", "degree": "partial"}, "signing": {"cipher": "-", "degree": "none"}},
 "2": {"session_id": "2", "server_id": {"pid": "207"}, "username": "veli", "groupname": "veli", "remote_machine": "x", "hostname": "ipv4:10.0.0.7:52482", "session_dialect": "SMB3_11"}},
 "tcons": {"9": {"service": "Eski Belgeler", "server_id": {"pid": "207"}, "session_id": "2", "machine": "ortak 751 evil 4242", "connected_at": "2026-12-31T01:00:28.424092+00:00", "encryption": {"cipher": "-", "degree": "none"}, "signing": {"cipher": "-", "degree": "none"}}}}`)
	if !ok || len(st.Sessions) != 2 || len(st.Connections) != 1 {
		t.Fatalf("%v %+v", ok, st)
	}
	if s := st.Sessions[0]; s.Username != "ali" || s.PID != "207" || s.IP != "10.0.0.7" || s.Encryption != "partial(AES-128-GCM)" {
		t.Errorf("%+v", s)
	}
	if c := st.Connections[0]; c.Service != "Eski Belgeler" || c.PID != "207" || c.SessionID != "2" || c.ConnectedAt.IsZero() {
		t.Errorf("%+v", c)
	}
	if _, ok := parseSmbStatusJSON("smbstatus: unknown option"); ok {
		t.Error("not JSON")
	}
}

// The machine's name is the client's own choice. It must not be able to pass
// for another process, or make its connection disappear.
func TestMachineNameCannotPretendAnotherPID(t *testing.T) {
	for _, machine := range []string{"751 evil 4242", "e x", "4242", "a 207"} {
		st := ParseSmbStatus("PID     Username     Group        Machine                                   Protocol Version  Encryption           Signing\n---\n" +
			"207     bob          bob          " + machine + " (ipv4:10.0.0.7:52482)          SMB3_11           -                    -\n" +
			"4242    ali          ali          b (ipv4:10.0.0.8:52482)          SMB3_11           -                    -\n\n" +
			"Service      pid     Machine       Connected at                     Encryption   Signing\n---\n" +
			"ortak        207     " + machine + "     Thu Dec 31 01:00:28 2026 UTC     -            -\n")
		if len(st.Sessions) != 2 || len(st.Connections) != 1 || st.Connections[0].PID != "207" || st.Connections[0].Service != "ortak" || st.Sessions[0].Username != "bob" {
			t.Errorf("%q: %+v", machine, st)
		}
	}
}
