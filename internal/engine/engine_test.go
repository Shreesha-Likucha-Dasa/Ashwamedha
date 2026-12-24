package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"kite-edge/internal/config"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/store"
)

func setupTestEngine(t *testing.T, unsafeLive, allowLive bool, lossLimit float64) (*Engine, config.Paths, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	paths, err := config.ResolvePaths(dir)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	cfgMgr, err := config.NewManager(paths)
	if err != nil {
		t.Fatalf("config manager: %v", err)
	}
	cfg := cfgMgr.Get()
	cfg.AllowLive = allowLive
	// Pin legacy v1/v2.0 defaults explicitly so existing test fixtures preserve exact original scenarios.
	cfg.DefaultProduct = models.ProductMIS
	cfg.MarginCapitalINR = 200000
	cfg.MaxConcurrentBaskets = 1
	cfg.PhoenixMaxCycleLossINR = 30000
	cfg.NRMLMaxDailyLossINR = 15000
	cfg.P5CombSLPct = 35.0
	cfg.EnabledStrategies = map[string]bool{
		"P1": true, "P2": true, "P3": true, "P4": true, "P5": true,
		"S0": true, "S1": true, "S2": true, "S3": true,
	}
	cfg.MaxDailyLossINR = lossLimit
	cfg.BaseLots = 2
	cfg.MaxLots = 4
	cfg.SelectionMode = models.SelectManual
	cfg.ManualStrategy = models.StrategyS1
	cfg.AIMode = models.AIModeMock
	if _, err := cfgMgr.Update(cfg); err != nil {
		t.Fatalf("update config: %v", err)
	}
	st, err := store.Open(paths.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	kc := kite.NewClient("/nonexistent/kite", paths.KiteConfig, unsafeLive, func() bool {
		return cfgMgr.Get().AllowLive
	})
	eng := New(paths, cfgMgr, st, kc, unsafeLive)
	return eng, paths, st
}

func TestDryRunHardSafetyLock(t *testing.T) {
	intent := models.OrderIntent{
		Tag: "TEST1", Exchange: "NFO", Tradingsymbol: "NIFTY26DEC24000CE",
		TransactionType: "SELL", OrderType: "LIMIT", Product: models.ProductMIS,
		Quantity: 75, Lots: 1, LimitPrice: 120.5,
	}

	cases := []struct {
		name       string
		unsafeFlag bool
		allowLive  bool
		wantDryRun bool
	}{
		{"default both false", false, false, true},
		{"only unsafe flag true", true, false, true},
		{"only allow_live config true", false, true, true},
		{"both gates true", true, true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kc := kite.NewClient("kite", "/tmp/kite_config.json", tc.unsafeFlag, func() bool { return tc.allowLive })
			args := kc.BuildPlaceOrderArgs(intent)
			hasConfirm := slices.Contains(args, "--confirm")
			hasDryRun := slices.Contains(args, "--dry-run")
			if tc.wantDryRun && (hasConfirm || !hasDryRun) {
				t.Fatalf("expected strict dry-run args, got %v", args)
			}
			if !tc.wantDryRun && (!hasConfirm || hasDryRun) {
				t.Fatalf("expected --confirm only when both gates true, got %v", args)
			}
		})
	}
}

func TestStressFlashCrashTripsKillSwitch(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 3000)
	// Force S1 Iron Fly entry before flash crash hits at minute 20.
	eng.StartStress(models.ScenarioFlashCrash, 0, models.AIModeMock, true)
	eng.StopLoop() // Run synchronously for deterministic assertion.
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("flash_crash failed: %v", err)
	}

	state := eng.State(context.Background(), false)
	if !state.KillSwitch.Tripped {
		t.Fatalf("expected kill switch to trip on flash_crash (final MTM=%.2f, limit=%.2f)", state.MTM, state.KillSwitch.LossLimit)
	}
	if _, err := os.Stat(state.KillSwitch.LockFile); err != nil {
		t.Fatalf("expected persistent lock file at %s: %v", state.KillSwitch.LockFile, err)
	}
	if val, ok, _ := st.GetFlag("kill_switch_tripped:stress"); !ok || val == "" {
		t.Fatalf("expected SQLite kill_switch_tripped:stress flag to be set")
	}
	if len(state.Positions) != 0 {
		t.Fatalf("expected all open positions squared off after kill switch, found %d", len(state.Positions))
	}
	// Reset requires explicit acknowledgment.
	if err := eng.ResetKillSwitch(false); err == nil {
		t.Fatalf("expected ResetKillSwitch(false) to fail")
	}
	if err := eng.ResetKillSwitch(true); err != nil {
		t.Fatalf("expected ResetKillSwitch(true) to succeed: %v", err)
	}
	if eng.State(context.Background(), false).KillSwitch.Tripped {
		t.Fatalf("kill switch should be cleared after human acknowledgment")
	}
}

func TestStressVIXSurgeBlocksS1AndManagesRisk(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 15000)
	_ = eng.SetControl(models.SelectAutoAI, models.StrategyS0, models.ProductMIS)
	eng.StartStress(models.ScenarioVIXSurge, 0, models.AIModeMock, true)
	eng.StopLoop()
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("vix_surge failed: %v", err)
	}
	regs, _ := st.ListRegimes(50)
	sawHazardOrVol := false
	for _, r := range regs {
		if r.Regime == models.RegimeNoTradeHazard || r.Regime == models.RegimeVolExpansion {
			sawHazardOrVol = true
		}
	}
	if !sawHazardOrVol {
		t.Fatalf("expected AI regime supervisor to flag VIX surge hazard/expansion, got %+v", regs)
	}
}

func TestStressWhipsawChopCompletesDeterministically(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 10000)
	_ = eng.SetControl(models.SelectAutoAI, models.StrategyS0, models.ProductMIS)
	eng.StartStress(models.ScenarioWhipsawChop, 0, models.AIModeMock, true)
	eng.StopLoop()
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("whipsaw_chop failed: %v", err)
	}
	st1 := eng.State(context.Background(), false)

	// Re-run identically to prove strict VirtualClock determinism (zero time.Now() drift).
	eng.StartStress(models.ScenarioWhipsawChop, 0, models.AIModeMock, true)
	eng.StopLoop()
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("second whipsaw_chop failed: %v", err)
	}
	st2 := eng.State(context.Background(), false)
	if st1.MTM != st2.MTM {
		t.Fatalf("expected deterministic MTM across replays: %.2f vs %.2f", st1.MTM, st2.MTM)
	}
}

func TestStressAIOutageFailsClosedToS0Cash(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 10000)
	_ = eng.SetControl(models.SelectAutoAI, models.StrategyS0, models.ProductMIS)
	eng.StartStress(models.ScenarioAIOutage, 0, models.AIModeMock, true)
	eng.StopLoop()
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("ai_outage failed: %v", err)
	}
	regs, _ := st.ListRegimes(50)
	foundFallback := false
	for _, r := range regs {
		if r.Fallback {
			foundFallback = true
			if r.Strategy != models.StrategyS0 || r.AllowNewEntries {
				t.Fatalf("expected fail-closed S0 with allow_new_entries=false, got %+v", r)
			}
		}
	}
	if !foundFallback {
		t.Fatalf("expected simulated HTTP 503 outage to emit fallback RegimeDecision")
	}
}

func TestBackupExportAndImportRoundTrip(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "settings.json"), []byte(`{"allow_live":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := store.ExportDataDir(srcDir, &buf); err != nil {
		t.Fatalf("export failed: %v", err)
	}
	if err := store.ImportDataDir(dstDir, &buf); err != nil {
		t.Fatalf("import failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dstDir, "settings.json"))
	if err != nil {
		t.Fatalf("restored file missing: %v", err)
	}
	if string(raw) != `{"allow_live":false}` {
		t.Fatalf("unexpected restored content: %s", string(raw))
	}
}

func TestReplayModeAndVirtualClock(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 15000)
	_ = eng.SetControl(models.SelectAutoAI, models.StrategyS0, models.ProductMIS)
	if err := eng.StartReplay(context.Background(), "2026-12-22", "2026-12-22", 0, models.AIModeMock, nil, true); err != nil {
		t.Fatalf("start replay: %v", err)
	}
	eng.StopLoop()
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("replay failed: %v", err)
	}
	st := eng.State(context.Background(), false)
	if !st.IsVirtualClock {
		t.Fatalf("expected virtual clock in replay mode")
	}
	if len(st.EquityCurve) == 0 {
		t.Fatalf("expected equity curve points recorded during replay")
	}
	rep := eng.GenerateDailyReport()
	if rep.Markdown == "" || !st.Now.After(time.Date(2026, 12, 22, 15, 0, 0, 0, time.FixedZone("IST", 19800)).UTC()) {
		t.Fatalf("unexpected replay end timestamp %v or empty report", st.Now)
	}
}

func TestRoomIsolationAndClear(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 3000)
	eng.StartStress(models.ScenarioFlashCrash, 0, models.AIModeMock, true)
	eng.StopLoop()
	_ = eng.RunToCompletion(context.Background())
	if !eng.State(context.Background(), false).KillSwitch.Tripped {
		t.Fatalf("expected stress room kill switch tripped")
	}

	eng.StartLiveDry()
	eng.StopLoop()
	liveSt := eng.State(context.Background(), false)
	if liveSt.MTM != 0 || liveSt.KillSwitch.Tripped || len(liveSt.EquityCurve) != 0 {
		t.Fatalf("stress state bled into live-dry: mtm=%.2f kill=%v curve=%d", liveSt.MTM, liveSt.KillSwitch.Tripped, len(liveSt.EquityCurve))
	}

	if err := eng.ClearModeData("stress"); err != nil {
		t.Fatalf("clear stress: %v", err)
	}
}

func TestNRMLDTEGuardBlocksS3Churn(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 15000)
	cfg := eng.cfgMgr.Get()
	cfg.SelectionMode = models.SelectManual
	cfg.ManualStrategy = models.StrategyS3
	cfg.DefaultProduct = models.ProductNRML
	cfg.ExpiryMode = "nearest" // Explicitly pin nearest expiry (DTE=0) to verify DTE guard + skip log.
	cfg.NRMLMinDTEExit = 1
	_, _ = eng.cfgMgr.Update(cfg)
	_ = eng.SetControl(models.SelectManual, models.StrategyS3, models.ProductNRML)

	// Tuesday 2026-12-22 has DTE = 0 (<= 1) -> zero NRML S3 orders allowed.
	_ = eng.StartReplay(context.Background(), "2026-12-22", "2026-12-22", 0, models.AIModeMock, nil, true)
	eng.StopLoop()
	_ = eng.RunToCompletion(context.Background())
	ords, _ := st.ListOrdersByMode(models.ModeReplay, 100)
	if len(ords) != 0 {
		t.Fatalf("expected 0 NRML S3 orders when DTE <= nrml_min_dte_exit, got %d", len(ords))
	}
	evs, _ := st.ListEvents(50)
	sawSkipLog := false
	for _, ev := range evs {
		if ev.Category == "RISK" && len(ev.Message) > 0 {
			sawSkipLog = true
		}
	}
	if !sawSkipLog {
		t.Fatalf("expected visible RISK skip event explaining NRML DTE block")
	}
}

func TestAutoRollExpiryRollsToNextWeek(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 15000)
	cfg := eng.cfgMgr.Get()
	cfg.DefaultProduct = models.ProductNRML
	cfg.ExpiryMode = "auto_roll"
	cfg.NRMLMinDTEExit = 1
	_, _ = eng.cfgMgr.Update(cfg)
	_ = eng.SetControl(models.SelectManual, models.StrategyS1, models.ProductNRML)

	_ = eng.StartReplay(context.Background(), "2026-12-22", "2026-12-22", 0, models.AIModeMock, nil, true)
	eng.StopLoop()
	_, _ = eng.Step(context.Background())
	st := eng.State(context.Background(), false)
	if st.Snapshot == nil || st.Snapshot.Expiry != "2026-12-29" || st.Snapshot.DTE != 7 {
		t.Fatalf("expected auto_roll on Tuesday 2026-12-22 (DTE=0) to roll to 2026-12-29 (DTE=7), got %+v", st.Snapshot)
	}
}

func TestDryRunCapitalBlocksInsufficientFunds(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 15000)
	cfg := eng.cfgMgr.Get()
	cfg.MarginCapitalINR = 10000
	_, _ = eng.cfgMgr.Update(cfg)
	eng.StartStress(models.ScenarioFlashCrash, 0, models.AIModeMock, true)
	eng.StopLoop()
	_ = eng.RunToCompletion(context.Background())
	ords, _ := st.ListOrdersByMode(models.ModeStress, 50)
	if len(ords) != 0 {
		t.Fatalf("expected 0 orders when Dry-Run capital is insufficient, got %d", len(ords))
	}
}

func TestReplayDateRange(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 15000)
	_ = eng.SetControl(models.SelectAutoAI, models.StrategyS0, models.ProductMIS)
	if err := eng.StartReplay(context.Background(), "2026-12-21", "2026-12-22", 0, models.AIModeMock, nil, true); err != nil {
		t.Fatalf("start range replay: %v", err)
	}
	eng.StopLoop()
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("range replay failed: %v", err)
	}
	st := eng.State(context.Background(), false)
	if st.Snapshot == nil || st.Snapshot.TotalSteps != 750 {
		t.Fatalf("expected 2 weekdays (750 candles), got %+v", st.Snapshot)
	}
}

func TestElapsedTimeAIScanInterval(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 15000)
	cfg := eng.cfgMgr.Get()
	cfg.AIScanIntervalMin = 20
	cfg.SelectionMode = models.SelectAutoAI
	_, _ = eng.cfgMgr.Update(cfg)
	_ = eng.SetControl(models.SelectAutoAI, models.StrategyS0, models.ProductMIS)
	_ = eng.StartReplay(context.Background(), "2026-12-22", "2026-12-22", 0, models.AIModeMock, nil, true)
	eng.StopLoop()
	_ = eng.RunToCompletion(context.Background())
	regs, _ := st.ListRegimes(100)
	// 375 minutes / 20 min = ~19 checks (never 375).
	if len(regs) < 15 || len(regs) > 22 {
		t.Fatalf("expected ~19 AI regime checks across 375 min @ 20m interval, got %d", len(regs))
	}
}

func TestTopNifty50StockUnderlyingSwitch(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 15000)
	info, err := eng.SetUnderlying("RELIANCE")
	if err != nil {
		t.Fatalf("set underlying RELIANCE: %v", err)
	}
	if info.Symbol != "RELIANCE" || info.Category != "STOCK" || info.InstrumentToken != "738561" || info.DefaultLotSize != 500 {
		t.Fatalf("unexpected RELIANCE metadata: %+v", info)
	}
	if err := eng.StartReplay(context.Background(), "2026-12-22", "2026-12-22", 0, models.AIModeMock, nil, true); err != nil {
		t.Fatalf("RELIANCE replay: %v", err)
	}
	eng.StopLoop()
	_, err = eng.Step(context.Background())
	if err != nil {
		t.Fatalf("RELIANCE replay step: %v", err)
	}
	st := eng.State(context.Background(), false)
	if st.Snapshot == nil || st.Snapshot.Underlying != "RELIANCE" || !st.Snapshot.IsStock || st.Snapshot.StrikeStep != 20 {
		t.Fatalf("unexpected RELIANCE snapshot: %+v", st.Snapshot)
	}
}

func TestSplitDateChunks55Days(t *testing.T) {
	chunks := splitDateChunks("2026-09-01", "2026-12-22", 55)
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks covering 113 calendar days @ 55d/chunk, got %+v", chunks)
	}
	if chunks[0].from != "2026-09-01" || chunks[len(chunks)-1].to != "2026-12-22" {
		t.Fatalf("unexpected chunk bounds: %+v", chunks)
	}
}

func TestSupersetCacheSlicesZeroAPICalls(t *testing.T) {
	cacheDir := t.TempDir()
	// Save a 2-day wide file covering 2026-12-21..2026-12-22.
	wide := `[{"timestamp":"2026-12-21T09:15:00+05:30","open":25000,"high":25010,"low":24990,"close":25005,"vix":13.1},` +
		`{"timestamp":"2026-12-21T09:16:00+05:30","open":25005,"high":25015,"low":25000,"close":25012,"vix":13.1},` +
		`{"timestamp":"2026-12-21T09:17:00+05:30","open":25012,"high":25020,"low":25010,"close":25018,"vix":13.2},` +
		`{"timestamp":"2026-12-21T09:18:00+05:30","open":25018,"high":25022,"low":25011,"close":25015,"vix":13.2},` +
		`{"timestamp":"2026-12-21T09:19:00+05:30","open":25015,"high":25020,"low":25008,"close":25010,"vix":13.2},` +
		`{"timestamp":"2026-12-22T09:15:00+05:30","open":25100,"high":25110,"low":25090,"close":25105,"vix":13.4},` +
		`{"timestamp":"2026-12-22T09:16:00+05:30","open":25105,"high":25112,"low":25100,"close":25108,"vix":13.4},` +
		`{"timestamp":"2026-12-22T09:17:00+05:30","open":25108,"high":25118,"low":25102,"close":25114,"vix":13.4},` +
		`{"timestamp":"2026-12-22T09:18:00+05:30","open":25114,"high":25120,"low":25108,"close":25110,"vix":13.4},` +
		`{"timestamp":"2026-12-22T09:19:00+05:30","open":25110,"high":25115,"low":25104,"close":25107,"vix":13.4},` +
		`{"timestamp":"2026-12-22T09:20:00+05:30","open":25107,"high":25112,"low":25101,"close":25109,"vix":13.4},` +
		`{"timestamp":"2026-12-22T09:21:00+05:30","open":25109,"high":25114,"low":25105,"close":25111,"vix":13.4},` +
		`{"timestamp":"2026-12-22T09:22:00+05:30","open":25111,"high":25119,"low":25108,"close":25116,"vix":13.4},` +
		`{"timestamp":"2026-12-22T09:23:00+05:30","open":25116,"high":25122,"low":25110,"close":25118,"vix":13.4},` +
		`{"timestamp":"2026-12-22T09:24:00+05:30","open":25118,"high":25125,"low":25114,"close":25120,"vix":13.4}]`
	if err := os.WriteFile(filepath.Join(cacheDir, "NIFTY_2026-12-21_2026-12-22.json"), []byte(wide), 0o644); err != nil {
		t.Fatal(err)
	}
	sliced, name, ok := tryLoadSupersetCache(cacheDir, "NIFTY", "2026-12-22", "2026-12-22")
	if !ok || name != "NIFTY_2026-12-21_2026-12-22.json" || len(sliced) != 10 {
		t.Fatalf("expected 10 sliced candles from superset cache, got ok=%v name=%q len=%d", ok, name, len(sliced))
	}
}

func TestNotionalMarginScaling(t *testing.T) {
	niftySnap := &models.MarketSnapshot{Spot: 25500, IsStock: false}
	niftyMargin := estimateRequiredMargin(models.StrategyS1, []models.OrderIntent{{Lots: 1, Quantity: 65}}, niftySnap)
	if niftyMargin < 60000 || niftyMargin > 75000 {
		t.Fatalf("expected NIFTY S1 margin ~66k (real Zerodha ~67.3k), got %.2f", niftyMargin)
	}
	relSnap := &models.MarketSnapshot{Spot: 1235, IsStock: true}
	relMargin := estimateRequiredMargin(models.StrategyS1, []models.OrderIntent{{Lots: 1, Quantity: 500}}, relSnap)
	if relMargin < 35000 || relMargin > 42000 {
		t.Fatalf("expected RELIANCE S1 stock margin ~37k, got %.2f", relMargin)
	}
}

func TestKillSwitchResetDoesNotRetripOnPriorLoss(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 3000)
	eng.StartStress(models.ScenarioFlashCrash, 0, models.AIModeMock, true)
	eng.StopLoop()
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("flash_crash: %v", err)
	}
	st1 := eng.State(context.Background(), false)
	if !st1.KillSwitch.Tripped {
		t.Fatalf("expected kill switch tripped")
	}
	if err := eng.ResetKillSwitch(true); err != nil {
		t.Fatalf("reset kill switch: %v", err)
	}
	// Run another stress tick on the same room — must NOT re-trip on prior realized loss.
	eng.StartStress(models.ScenarioWhipsawChop, 0, models.AIModeMock, false)
	eng.StopLoop()
	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatalf("step after reset: %v", err)
	}
	// Also test directly when realizedPnL is already < -limit without clearing mode data.
	eng.mu.Lock()
	s := eng.sessLocked()
	s.realizedPnL = -6500
	s.unrealizedPnL = 0
	s.dailyStartMTM = 0
	_ = s.riskGuard.TripManually("test breach", -6500, 5000)
	eng.mu.Unlock()
	if err := eng.ResetKillSwitch(true); err != nil {
		t.Fatalf("second reset: %v", err)
	}
	_, _ = eng.Step(context.Background())
	if eng.State(context.Background(), false).KillSwitch.Tripped {
		t.Fatalf("kill switch must NOT immediately re-trip on prior realized loss after human reset")
	}
}

func TestOpenLegOwnExpiryExitsDuringAutoRoll(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 15000)
	cfg := eng.cfgMgr.Get()
	cfg.DefaultProduct = models.ProductNRML
	cfg.ExpiryMode = "auto_roll"
	cfg.NRMLMinDTEExit = 1
	_, _ = eng.cfgMgr.Update(cfg)
	_ = eng.SetControl(models.SelectManual, models.StrategyS1, models.ProductNRML)

	// Run 2-week synthetic range crossing Tuesday expiry (2026-12-08 -> 2026-12-15).
	if err := eng.StartReplay(context.Background(), "2026-12-07", "2026-12-16", 0, models.AIModeMock, nil, true); err != nil {
		t.Fatalf("start replay: %v", err)
	}
	eng.StopLoop()
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("replay run: %v", err)
	}
	st := eng.State(context.Background(), false)
	for _, leg := range st.Positions {
		if leg.Expiry < "2026-12-16" {
			t.Fatalf("found stale expired/frozen open leg %s (expiry %s) after auto_roll!", leg.Tradingsymbol, leg.Expiry)
		}
	}
}

func TestEventPaginationFilterAndClear(t *testing.T) {
	_, _, st := setupTestEngine(t, false, false, 5000)
	base := time.Date(2026, 10, 1, 9, 15, 0, 0, time.UTC)
	for i := 0; i < 300; i++ {
		cat := "ENGINE"
		if i%10 == 0 {
			cat = "PRICING"
		}
		_, _ = st.InsertEvent(models.EngineEvent{
			Timestamp: base.Add(time.Duration(i) * time.Minute),
			Level:     "INFO",
			Category:  cat,
			Message:   "event line",
		})
	}
	page1, total, err := st.QueryEvents(100, 0, "", "", "")
	if err != nil || total != 300 || len(page1) != 100 {
		t.Fatalf("expected 100 of 300 events, got len=%d total=%d err=%v", len(page1), total, err)
	}
	pageOld, _, err := st.QueryEvents(100, 200, "", "", "")
	if err != nil || len(pageOld) != 100 {
		t.Fatalf("expected oldest 100 events via offset=200, got len=%d err=%v", len(pageOld), err)
	}
	pricing, pTotal, _ := st.QueryEvents(50, 0, "PRICING", "", "")
	if pTotal != 30 || len(pricing) != 30 {
		t.Fatalf("expected 30 PRICING events, got len=%d total=%d", len(pricing), pTotal)
	}
	allAsc, _ := st.ListAllEventsAsc()
	if len(allAsc) != 300 {
		t.Fatalf("expected full export of 300 events, got %d", len(allAsc))
	}
	if err := st.ClearEvents(); err != nil {
		t.Fatalf("clear events: %v", err)
	}
	after, aTotal, _ := st.QueryEvents(50, 0, "", "", "")
	if aTotal != 0 || len(after) != 0 {
		t.Fatalf("expected 0 events after ClearEvents, got %d", aTotal)
	}
}

func TestReplayAutoUnlockNextDay(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 5000)
	cfg := eng.cfgMgr.Get()
	cfg.ReplayAutoUnlockNextDay = true
	_, _ = eng.cfgMgr.Update(cfg)
	_ = eng.StartReplay(context.Background(), "2026-12-21", "2026-12-22", 0, models.AIModeMock, nil, true)
	eng.StopLoop()

	// Advance 1 step on Day 1 (2026-12-21), then simulate Kill Switch breach.
	_, _ = eng.Step(context.Background())
	eng.mu.Lock()
	s := eng.sessLocked()
	_ = s.riskGuard.TripManually("day 1 breach", -5200, 5000)
	eng.mu.Unlock()

	// Still Day 1 -> must stay tripped.
	_, _ = eng.Step(context.Background())
	if !eng.State(context.Background(), false).KillSwitch.Tripped {
		t.Fatalf("expected Kill Switch to remain tripped for rest of Day 1")
	}

	// Step through rest of Day 1 into Day 2 (2026-12-22) -> must auto-unlock!
	for i := 0; i < 400; i++ {
		more, err := eng.Step(context.Background())
		if err != nil || !more {
			break
		}
		if eng.State(context.Background(), false).Now.In(time.FixedZone("IST", 19800)).Day() == 22 {
			break
		}
	}
	if eng.State(context.Background(), false).KillSwitch.Tripped {
		t.Fatalf("expected Replay Kill Switch to auto-unlock on Day 2 when ReplayAutoUnlockNextDay=true")
	}
}
