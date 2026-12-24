package engine

import (
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/config"
)

func TestShouldRunBhavcopyAutoSync(t *testing.T) {
	cfg := config.DefaultSettings()
	cfg.BhavcopyAutoSync = true
	cfg.BhavcopySyncHHMM = "19:00"

	// 1. Disabled -> never runs.
	cfgOff := cfg
	cfgOff.BhavcopyAutoSync = false
	if due, _ := ShouldRunBhavcopyAutoSync(time.Date(2026, 12, 22, 19, 30, 0, 0, clock.IST), cfgOff, BhavcopySchedulerState{}); due {
		t.Fatalf("expected auto-sync skipped when bhavcopy_auto_sync=false")
	}

	// 2. Weekend (Saturday) and NSE holiday (Dec 25 Christmas) -> never runs.
	if due, _ := ShouldRunBhavcopyAutoSync(time.Date(2026, 12, 26, 19, 30, 0, 0, clock.IST), cfg, BhavcopySchedulerState{}); due {
		t.Fatalf("expected auto-sync skipped on Saturday")
	}
	if due, _ := ShouldRunBhavcopyAutoSync(time.Date(2026, 12, 25, 19, 30, 0, 0, clock.IST), cfg, BhavcopySchedulerState{}); due {
		t.Fatalf("expected auto-sync skipped on Christmas NSE holiday")
	}

	// 3. During market hours (12:30 / 15:40) and before 19:00 (18:30) -> never runs.
	for _, tm := range []time.Time{
		time.Date(2026, 12, 22, 12, 30, 0, 0, clock.IST),
		time.Date(2026, 12, 22, 15, 40, 0, 0, clock.IST),
		time.Date(2026, 12, 22, 18, 30, 0, 0, clock.IST),
	} {
		if due, _ := ShouldRunBhavcopyAutoSync(tm, cfg, BhavcopySchedulerState{}); due {
			t.Fatalf("expected auto-sync skipped at %s", tm)
		}
	}

	// 4. At 19:05 IST on trading day -> initial attempt due!
	t1905 := time.Date(2026, 12, 22, 19, 5, 0, 0, clock.IST)
	if due, isRetry := ShouldRunBhavcopyAutoSync(t1905, cfg, BhavcopySchedulerState{}); !due || isRetry {
		t.Fatalf("expected initial attempt due at 19:05 IST, got due=%v retry=%v", due, isRetry)
	}

	// 5. After initial miss, respect +60m retry wait, allow 1 retry, then STOP (no 3rd spam attempt).
	miss1 := BhavcopySchedulerState{
		LastAttemptDate: "2026-12-22",
		AttemptCount:    1,
		NextRetryAt:     t1905.Add(60 * time.Minute).Format(time.RFC3339),
	}
	if due, _ := ShouldRunBhavcopyAutoSync(t1905.Add(30*time.Minute), cfg, miss1); due {
		t.Fatalf("expected retry blocked before +60m")
	}
	if due, isRetry := ShouldRunBhavcopyAutoSync(t1905.Add(61*time.Minute), cfg, miss1); !due || !isRetry {
		t.Fatalf("expected single retry due after +60m, got due=%v retry=%v", due, isRetry)
	}
	miss2 := BhavcopySchedulerState{LastAttemptDate: "2026-12-22", AttemptCount: 2}
	if due, _ := ShouldRunBhavcopyAutoSync(t1905.Add(3*time.Hour), cfg, miss2); due {
		t.Fatalf("expected no 3rd retry attempt on same day")
	}

	// 6. Already synced today -> skipped cleanly.
	done := BhavcopySchedulerState{SyncedTodayDate: "2026-12-22", LastAttemptDate: "2026-12-22", AttemptCount: 1}
	if due, _ := ShouldRunBhavcopyAutoSync(t1905.Add(2*time.Hour), cfg, done); due {
		t.Fatalf("expected auto-sync skipped when already synced today")
	}
}
