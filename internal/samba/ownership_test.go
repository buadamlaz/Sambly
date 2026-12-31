package samba

import "testing"

func TestForceGroupNameDeterministicAndDistinct(t *testing.T) {
	a1 := ForceGroupName("SSL")
	a2 := ForceGroupName("SSL")
	if a1 != a2 {
		t.Fatalf("ForceGroupName not deterministic: %q vs %q", a1, a2)
	}
	if !ValidUnixName(a1) {
		t.Fatalf("ForceGroupName(%q) = %q is not a valid Unix group name", "SSL", a1)
	}

	b := ForceGroupName("ssl") // same share name, different case
	if a1 != b {
		t.Fatalf("ForceGroupName should be case-insensitive on the share name: %q vs %q", a1, b)
	}

	c := ForceGroupName("Ali_Veli")
	if a1 == c {
		t.Fatalf("different share names collided: both got %q", a1)
	}
}

func TestForceGroupNameFitsUnixGroupNameLimit(t *testing.T) {
	// Share names can be up to 32 chars (shareNamePattern); the derived
	// group name must still fit Unix's own 32-char/lowercase limit
	// (unixNamePattern) regardless of how long the input is.
	longest := "ThisIsExactlyThirtyTwoCharsLong."
	got := ForceGroupName(longest)
	if !ValidUnixName(got) {
		t.Fatalf("ForceGroupName(%d-char name) = %q is not a valid Unix group name", len(longest), got)
	}
}

func TestDedupeStringsPreservesFirstOccurrenceOnly(t *testing.T) {
	got := dedupeStrings([]string{"a", "b", "a", "", "c", "b"})
	want := []string{"a", "b", "c"}
	if len(got) != len(want) {
		t.Fatalf("dedupeStrings(...) = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dedupeStrings(...) = %v, want %v", got, want)
		}
	}
}
