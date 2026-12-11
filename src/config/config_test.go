package config

import "testing"

func TestEnvWithFallback(t *testing.T) {
	t.Setenv("DEFAULTED_CONFIG", "")
	if got := env("DEFAULTED_CONFIG", "fallback"); got != "fallback" {
		t.Fatalf("defaulted config = %q, want fallback", got)
	}

	t.Setenv("DEFAULTED_CONFIG", "configured")
	if got := env("DEFAULTED_CONFIG", "fallback"); got != "configured" {
		t.Fatalf("defaulted config = %q, want configured value", got)
	}
}

func TestEnvIntRequiresPositiveInteger(t *testing.T) {
	for _, value := range []string{"", "invalid", "0", "-1"} {
		t.Setenv("INTEGER_CONFIG", value)
		if got := envInt("INTEGER_CONFIG", 7); got != 7 {
			t.Fatalf("envInt(%q) = %d, want fallback", value, got)
		}
	}
	t.Setenv("INTEGER_CONFIG", "12")
	if got := envInt("INTEGER_CONFIG", 7); got != 12 {
		t.Fatalf("envInt configured = %d, want 12", got)
	}
}
