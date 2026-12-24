package kite

import (
	"errors"
	"testing"
)

func TestIsTokenAuthErrorExactMessages(t *testing.T) {
	positives := []string{
		`{"error":"session expired; run ` + "`kite auth login`" + `"}`,
		`error: not logged in`,
		`TokenException: Incorrect api_key or access_token`,
		`MissingSession: please authenticate`,
		`Invalid token`,
	}
	for _, msg := range positives {
		if !IsTokenAuthError(errors.New(msg)) {
			t.Fatalf("expected IsTokenAuthError=true for %q", msg)
		}
	}
	negatives := []string{
		"RMS: Margin shortfall",
		"network timeout",
		"connection reset by peer",
	}
	for _, msg := range negatives {
		if IsTokenAuthError(errors.New(msg)) {
			t.Fatalf("expected IsTokenAuthError=false for %q", msg)
		}
	}
}
