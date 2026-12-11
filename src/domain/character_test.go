package domain

import (
	"strings"
	"testing"
)

func TestValidateCharacterName(t *testing.T) {
	tests := []struct {
		name  string
		valid bool
	}{
		{"Aria", true},
		{"  Rowan  ", true},
		{"ab", false},
		{"name\x1b[2J", false},
		{"this name is much too long", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ValidateCharacterName(test.name)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v, error=%v", test.valid, err)
			}
		})
	}
}

func TestCharacterNameKeyMatchesEqualFold(t *testing.T) {
	names := []string{
		"  Σage", "σAGE", "ςage  ", "Kelvin", "Kelvin", "ſage", "SAGE",
		"Straße", "STRASSE", "İpek", "ipek", "Café", "Cafe\u0301",
	}
	for _, a := range names {
		for _, b := range names {
			want := strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
			if got := CharacterNameKey(a) == CharacterNameKey(b); got != want {
				t.Errorf("key equality for %q and %q = %t, want %t", a, b, got, want)
			}
		}
	}
}

func TestValidateCharacterRole(t *testing.T) {
	for _, role := range []CharacterRole{
		CharacterRoleUser,
		CharacterRoleModerator,
		CharacterRoleAdmin,
	} {
		if err := ValidateCharacterRole(role); err != nil {
			t.Fatalf("valid role %q rejected: %v", role, err)
		}
	}
	if err := ValidateCharacterRole("owner"); err == nil {
		t.Fatal("unsupported role was accepted")
	}
}
