package httpserver

import "testing"

// TestShareRequestValidateRejectsNewlineInPath guards against smb.conf
// injection via the path field: a path containing an embedded newline
// followed by a well-formed "[Section]\n   directive = value" block would
// otherwise pass CleanSharePath/PathAllowed's prefix check unchanged, and
// land verbatim in the "path = " line smb.conf writes -- closing the
// current share's block and opening an attacker-controlled one. comment
// already rejected \r\n; path did not.
func TestShareRequestValidateRejectsNewlineInPath(t *testing.T) {
	allowed := []string{"/mnt/storage"}
	req := &shareRequest{
		Name:       "evil",
		Path:       "/mnt/storage/legit\n[Injected]\n   path = /\n   guest ok = yes",
		Mode:       "0770",
		ValidUsers: []string{"someuser"},
	}
	_, code := req.validate(allowed, nil)
	if code != "text_invalid" {
		t.Fatalf("expected text_invalid for a newline-embedded path, got code=%q", code)
	}
}

func TestShareRequestValidateAcceptsCleanPath(t *testing.T) {
	allowed := []string{"/mnt/storage"}
	req := &shareRequest{
		Name:       "fine",
		Path:       "/mnt/storage/projects",
		Mode:       "0770",
		ValidUsers: []string{"someuser"},
	}
	sh, code := req.validate(allowed, nil)
	if code != "" {
		t.Fatalf("expected a clean path to validate, got code=%q", code)
	}
	if sh.Path != "/mnt/storage/projects" {
		t.Fatalf("unexpected normalized path: %q", sh.Path)
	}
}

// TestShareRequestValidateRejectsReadWriteOverrideNotInValidUsers guards the
// read_users/write_users <-> valid_users invariant: an override for someone
// who isn't even a member of the share would silently diverge from what
// valid_users says, so it must be rejected rather than accepted and later
// rendered into smb.conf as a dangling read/write list entry.
func TestShareRequestValidateRejectsReadWriteOverrideNotInValidUsers(t *testing.T) {
	allowed := []string{"/mnt/storage"}
	req := &shareRequest{
		Name: "team", Path: "/mnt/storage/team", Mode: "0770",
		ValidUsers: []string{"alice"}, WriteUsers: []string{"bob"},
	}
	_, code := req.validate(allowed, nil)
	if code != "validation_error" {
		t.Fatalf("expected validation_error for a write_users entry outside valid_users, got code=%q", code)
	}
}

func TestShareRequestValidateAcceptsReadWriteOverrides(t *testing.T) {
	allowed := []string{"/mnt/storage"}
	req := &shareRequest{
		Name: "team", Path: "/mnt/storage/team", Mode: "0770",
		ValidUsers: []string{"alice", "bob", "@editors"},
		ReadUsers:  []string{"bob"}, WriteUsers: []string{"@editors"},
	}
	sh, code := req.validate(allowed, nil)
	if code != "" {
		t.Fatalf("expected valid read/write overrides to validate, got code=%q", code)
	}
	if len(sh.ReadUsers) != 1 || sh.ReadUsers[0] != "bob" {
		t.Errorf("read users = %+v, want [bob]", sh.ReadUsers)
	}
	if len(sh.WriteUsers) != 1 || sh.WriteUsers[0] != "@editors" {
		t.Errorf("write users = %+v, want [@editors]", sh.WriteUsers)
	}
}

func TestShareRequestRejectsTextThatBreaksTheFile(t *testing.T) {
	for _, bad := range []string{`ends with \`, "a\x00b", "a\nb", "a\tb"} {
		req := shareRequest{Name: "x", Path: "/srv/x", Mode: "0770", ValidUsers: []string{"ali"}, Comment: bad}
		if _, code := req.validate([]string{"/srv"}, nil); code != "text_invalid" {
			t.Errorf("comment %q: got %q", bad, code)
		}
	}
	req := shareRequest{Name: "x", Path: "/srv/x", Mode: "0770", ValidUsers: []string{"ali"}, Comment: `a\b`}
	if _, code := req.validate([]string{"/srv"}, nil); code != "" {
		t.Errorf("a backslash inside is fine, got %q", code)
	}
}

func TestGuestShareNeedsNoUsers(t *testing.T) {
	req := shareRequest{Name: "x", Path: "/srv/x", Mode: "0770"}
	if _, code := req.validate([]string{"/srv"}, nil); code != "share_access_required" {
		t.Errorf("got %q", code)
	}
	req.Guest = true
	if _, code := req.validate([]string{"/srv"}, nil); code != "" {
		t.Errorf("got %q", code)
	}
}

func TestCreateMaskCannotExceedMode(t *testing.T) {
	req := shareRequest{Name: "x", Path: "/srv/x", Mode: "0750", CreateMask: "0660", ValidUsers: []string{"ali"}}
	sh, code := req.validate([]string{"/srv"}, nil)
	if code != "" || sh.CreateMask != "0640" {
		t.Errorf("got %q %q", sh.CreateMask, code)
	}
}
