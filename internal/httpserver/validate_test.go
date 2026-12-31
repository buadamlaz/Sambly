package httpserver

import "testing"

func TestValidPasswordStrength(t *testing.T) {
	cases := []struct {
		name     string
		password string
		want     bool
	}{
		{"seven characters", "Ab1!ab1", false},
		{"eight characters", "Ab1!ab1!", true},
		{"no uppercase", "lowercase1!only", false},
		{"no lowercase", "UPPERCASE1!ONLY", false},
		{"no special character", "OnlyLettersAndDigits123", false},
		{"digits alone never satisfy special", "Abcdefghij1234567890", false},
		{"valid: mixed case plus punctuation", "Correct-Horse1", true},
		{"valid: unicode special character counts", "Şifreyeni1$", true},
		{"valid: space counts as special", "Correct Horse1", true},
		{"empty", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := validPasswordStrength(c.password); got != c.want {
				t.Errorf("validPasswordStrength(%q) = %v, want %v", c.password, got, c.want)
			}
		})
	}
}
