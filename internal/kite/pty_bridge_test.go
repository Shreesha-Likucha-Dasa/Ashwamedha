package kite

import "testing"

func TestDetectPromptRejectsErrors(t *testing.T) {
	bad := []string{
		"Invalid password: please try again",
		"Incorrect TOTP: authentication failed",
		"error: Kite login request failed: dns error",
		"Session expired — login again:",
	}
	for _, line := range bad {
		if f, _, _ := detectPrompt(line); f != "" {
			t.Fatalf("expected error line %q NOT to trigger prompt, got field=%q", line, f)
		}
	}
	good := []struct {
		line   string
		want   string
		secret bool
	}{
		{"User ID:", "user_id", false},
		{"Password:", "password", true},
		{"2FA method?", "method", false},
		{"TOTP code:", "otp", true},
	}
	for _, tc := range good {
		f, _, s := detectPrompt(tc.line)
		if f != tc.want || s != tc.secret {
			t.Fatalf("detectPrompt(%q) = (%q, %v), want (%q, %v)", tc.line, f, s, tc.want, tc.secret)
		}
	}
}
