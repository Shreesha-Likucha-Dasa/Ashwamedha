package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/feed"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
)

func TestV24_SessionExpiryAutoPauseAndResume(t *testing.T) {
	eng, paths, st := setupTestEngine(t, false, false, 5000)

	// Fake kite CLI counts how many times it is invoked and returns exact session-expired error.
	countFile := filepath.Join(paths.DataDir, "cli_calls.txt")
	fakeKite := filepath.Join(paths.DataDir, "fake_kite_expired.sh")
	script := "#!/bin/sh\necho x >> " + countFile + "\necho '{\"error\":\"session expired; run `kite auth login`\"}' >&2\nexit 1\n"
	if err := os.WriteFile(fakeKite, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.KiteConfig, []byte(`{"user_id":"AB1234","access_token":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	oldMod := time.Now().Add(-2 * time.Minute)
	_ = os.Chtimes(paths.KiteConfig, oldMod, oldMod)

	eng.kiteClient = kite.NewClient(fakeKite, paths.KiteConfig, false, func() bool { return false })
	eng.mode = models.ModeLiveDry
	eng.activeClk = eng.realClk
	eng.activeFeed = feed.NewLiveDryFeed(eng.realClk, eng.kiteClient, "NIFTY", 65, 0.5, nil, eng.expiryPrefs)

	// Run 5 consecutive Step() calls: CLI should be called ONCE, emitting EXACTLY 1 WARN event.
	for i := 0; i < 5; i++ {
		if _, err := eng.Step(context.Background()); err != nil {
			t.Fatalf("expected paused Step to return nil error, got %v", err)
		}
	}
	rawCalls, _ := os.ReadFile(countFile)
	callCount := len(strings.Fields(string(rawCalls)))
	if callCount != 1 {
		t.Fatalf("expected fake kite CLI called strictly 1 time before auto-pause, got %d", callCount)
	}
	evs, _, _ := st.QueryEventsByMode(string(models.ModeLiveDry), 20, 0, "KITE", "WARN", "live polling paused")
	if len(evs) != 1 {
		t.Fatalf("expected EXACTLY 1 session-expired WARN event, got %d (%+v)", len(evs), evs)
	}
	if !eng.liveAuthPaused {
		t.Fatalf("expected liveAuthPaused=true")
	}

	// Updating kite_config.json ModTime MUST auto-resume without requiring restart.
	if err := os.WriteFile(paths.KiteConfig, []byte(`{"user_id":"AB1234","access_token":"fresh"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	nowMod := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(paths.KiteConfig, nowMod, nowMod)

	eng.mu.Lock()
	resumed := eng.checkAutoResumeLiveAuthLocked()
	eng.mu.Unlock()
	if !resumed || eng.liveAuthPaused {
		t.Fatalf("expected auto-resume after fresh kite_config.json ModTime, resumed=%v paused=%v", resumed, eng.liveAuthPaused)
	}
}

func TestV24_ScheduledCadenceAndMarketHoursSleep(t *testing.T) {
	cps := []string{"09:25", "12:30", "15:05"}

	// Weekend (Saturday 2026-12-26 12:30 IST) -> NOT market hours, checkpoint NOT due.
	sat := time.Date(2026, 12, 26, 12, 30, 0, 0, clock.IST)
	if IsWithinMarketHoursIST(sat) {
		t.Fatalf("expected Saturday outside market hours")
	}
	if _, _, due := DueCheckpointKey(sat, cps, ""); due {
		t.Fatalf("expected checkpoint NOT due on Saturday")
	}

	// NSE Holiday (Christmas Friday 2026-12-25 12:30 IST) -> NOT market hours.
	hol := time.Date(2026, 12, 25, 12, 30, 0, 0, clock.IST)
	if IsWithinMarketHoursIST(hol) {
		t.Fatalf("expected Christmas holiday outside market hours")
	}

	// Outside 09:15-15:45 IST (Tue 2026-12-22 08:50, 15:46, and 16:00 IST) -> NOT market hours.
	if IsWithinMarketHoursIST(time.Date(2026, 12, 22, 8, 50, 0, 0, clock.IST)) ||
		IsWithinMarketHoursIST(time.Date(2026, 12, 22, 15, 46, 0, 0, clock.IST)) ||
		IsWithinMarketHoursIST(time.Date(2026, 12, 22, 16, 0, 0, 0, clock.IST)) {
		t.Fatalf("expected pre-09:15 and post-15:45 outside market hours")
	}
	if !IsWithinMarketHoursIST(time.Date(2026, 12, 22, 15, 40, 0, 0, clock.IST)) {
		t.Fatalf("expected 15:40 IST inside NSE F&O hours (09:15-15:45)")
	}

	// Between checkpoints (Tue 2026-12-22 10:15 IST) -> NOT due.
	if _, _, due := DueCheckpointKey(time.Date(2026, 12, 22, 10, 15, 0, 0, clock.IST), cps, ""); due {
		t.Fatalf("expected 10:15 IST NOT due between checkpoints")
	}

	// At checkpoint (Tue 2026-12-22 12:30 IST) -> due once, NOT twice with same key!
	at1230 := time.Date(2026, 12, 22, 12, 30, 0, 0, clock.IST)
	key, lbl, due := DueCheckpointKey(at1230, cps, "")
	if !due || lbl != "12:30" {
		t.Fatalf("expected 12:30 IST checkpoint due, got key=%q lbl=%q due=%v", key, lbl, due)
	}
	if _, _, dueAgain := DueCheckpointKey(at1230.Add(30*time.Second), cps, key); dueAgain {
		t.Fatalf("expected 12:30 IST checkpoint NOT to re-fire within same window")
	}
}

func TestV24_EvalSLEODOnlySkipsMiddayWhipsaw(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 50000)
	cfg := eng.cfgMgr.Get()
	cfg.LiveCadenceMode = "scheduled"
	cfg.EvalSLEODOnly = true
	cfg.EODDecisionHHMM = "15:05"
	cfg.ScannerEnabled = false
	cfg.NRMLMaxDailyLossINR = 50000
	_, _ = eng.cfgMgr.Update(cfg)

	eng.mode = models.ModeLiveDry
	eng.product = models.ProductNRML
	sess := eng.sessLocked()

	// Open NIFTY P1 short CE whose StopLossPrice (120) is BREACHED at 12:30 IST (price 150)!
	midday := time.Date(2026, 12, 22, 12, 30, 0, 0, clock.IST)
	ceSym := feed.FormatZerodhaNFOSymbol("NIFTY", "2026-12-29", 25500, "CE")
	sess.openLegs = []models.PositionLeg{{
		ID: "p1_eod_sl", GroupID: "P1EOD", Strategy: models.StrategyP1, Mode: models.ModeLiveDry,
		Product: models.ProductNRML, Underlying: "NIFTY", Exchange: "NFO",
		Tradingsymbol: ceSym, Strike: 25500, OptionType: "CE", Expiry: "2026-12-29",
		Side: "SELL", Quantity: 65, Lots: 1, EntryPrice: 100, CurrentPrice: 150,
		StopLossPrice: 120, GroupNetCredit: 15000, Status: "OPEN", OpenedAt: midday.Add(-2 * time.Hour),
	}}
	snapMid := &models.MarketSnapshot{
		Timestamp: midday, Underlying: "NIFTY", Spot: 25550, VIX: 14,
		Expiry: "2026-12-29", DTE: 7, TradingDTE: 4, LotSize: 65, StrikeStep: 50,
		Quotes: map[string]models.OptionQuote{
			ceSym: {
				Tradingsymbol: ceSym, LTP: 150, Bid: 149.5, Ask: 150.5,
				BuyDepth:  []models.DepthLevel{{Price: 149.5, Quantity: 500}},
				SellDepth: []models.DepthLevel{{Price: 150.5, Quantity: 500}},
			},
		},
		Source: "live-dry", StepIndex: 5,
	}
	eng.activeClk = fixedClock{t: midday, virtual: true}
	eng.activeFeed = &singleSnapFeed{snap: snapMid}
	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sess.openLegs) != 1 {
		t.Fatalf("expected leg SL SKIPPED at 12:30 IST when eval_sl_eod_only=true, got openLegs=%d", len(sess.openLegs))
	}

	// At 15:05 IST EOD decision checkpoint, leg SL MUST fire cleanly!
	eod := time.Date(2026, 12, 22, 15, 5, 0, 0, clock.IST)
	snapEOD := *snapMid
	snapEOD.Timestamp = eod
	snapEOD.StepIndex = 6
	eng.activeClk = fixedClock{t: eod, virtual: true}
	eng.activeFeed = &singleSnapFeed{snap: &snapEOD}
	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sess.openLegs) != 0 {
		t.Fatalf("expected leg SL EXECUTED at 15:05 IST EOD checkpoint, got %+v", sess.openLegs)
	}
}
