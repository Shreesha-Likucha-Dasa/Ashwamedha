package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/config"
	"kite-edge/internal/feed"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
	"kite-edge/internal/scanner"
	"kite-edge/internal/strategy"
)

func TestPlaceOrderErrorNoPhantomLeg(t *testing.T) {
	eng, paths, st := setupTestEngine(t, false, false, 10000)
	// Create a fake kite executable that ALWAYS fails orders place (simulating RMS rejection).
	fakeKite := filepath.Join(paths.DataDir, "fake_kite.sh")
	script := "#!/bin/sh\necho '{\"error\":\"RMS: Margin shortfall\"}' >&2\nexit 1\n"
	if err := os.WriteFile(fakeKite, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	eng.kiteClient = kite.NewClient(fakeKite, paths.KiteConfig, false, func() bool { return false })
	eng.mode = models.ModeLiveDry
	eng.activeClk = eng.realClk

	intent := models.OrderIntent{
		Tag: "FAIL123", Strategy: models.StrategyP1, GroupID: "GRP1",
		Exchange: "NFO", Tradingsymbol: "NIFTY29DEC2625500CE", Strike: 25500, OptionType: "CE",
		Expiry: "2026-12-29", TransactionType: "SELL", OrderType: "LIMIT",
		Product: models.ProductMIS, Quantity: 65, Lots: 1, LimitPrice: 120.0, Reason: "TEST_REJECT",
	}
	eng.executeIntent(context.Background(), nil, eng.cfgMgr.Get(), intent)

	if len(eng.State(context.Background(), false).Positions) != 0 {
		t.Fatalf("expected ZERO phantom openLegs after PlaceOrder failure!")
	}
	ords, _ := st.ListOrdersByMode(models.ModeLiveDry, 10)
	if len(ords) != 1 || ords[0].Status != "REJECTED" || !strings.Contains(ords[0].Error, "Margin shortfall") {
		t.Fatalf("expected 1 REJECTED order recording exact error, got %+v", ords)
	}
}

func TestChasingExitSequenceAndIlliquidManualBanner(t *testing.T) {
	// 1. SequenceExitLegs strictly places SELL positions (buybacks) BEFORE BUY protective wings.
	legs := []models.PositionLeg{
		{Tradingsymbol: "WING_CE", Side: "BUY"},
		{Tradingsymbol: "SHORT_PE", Side: "SELL"},
		{Tradingsymbol: "WING_PE", Side: "BUY"},
		{Tradingsymbol: "SHORT_CE", Side: "SELL"},
	}
	ordered := SequenceExitLegs(legs)
	if ordered[0].Side != "SELL" || ordered[1].Side != "SELL" || ordered[2].Side != "BUY" || ordered[3].Side != "BUY" {
		t.Fatalf("expected SELL legs (buybacks) strictly before BUY wings, got %+v", ordered)
	}

	// 2. ComputeChasingLimit snaps to 0.05 tick and clamps to ±25% LTP.
	lim := ComputeChasingLimit("BUY", 99, 100, 100, 0.30)
	if lim != 125.0 {
		t.Fatalf("expected NSE LPP clamp at 125.00 (+25%% of LTP 100), got %.2f", lim)
	}

	// 3. Stress Scenario #5: `illiquid_exit` triggers EXIT_PENDING_MANUAL + CRITICAL + locked Kill Switch.
	eng, _, st := setupTestEngine(t, false, false, 3000)
	eng.StartStress(models.ScenarioIlliquidExit, 0, models.AIModeMock, true)
	eng.StopLoop()
	if err := eng.RunToCompletion(context.Background()); err != nil {
		t.Fatalf("illiquid_exit run: %v", err)
	}
	state := eng.State(context.Background(), false)
	if state.ExitPendingManualCount == 0 {
		t.Fatalf("expected EXIT_PENDING_MANUAL legs on illiquid_exit vacuum, got count=%d positions=%+v", state.ExitPendingManualCount, state.Positions)
	}
	if !state.KillSwitch.Tripped {
		t.Fatalf("expected Kill Switch to remain locked when exits are pending manual action")
	}
	evs, _, _ := st.QueryEventsByMode(string(models.ModeStress), 50, 0, "EXIT", "CRITICAL", "")
	if len(evs) == 0 {
		t.Fatalf("expected CRITICAL EXIT event logged on zero-liquidity failure")
	}
}

func TestLiquidityGuardBlocksWideSpreadAndShallowBook(t *testing.T) {
	cfg := config.DefaultSettings()
	wide := models.OptionQuote{
		Tradingsymbol: "RELIANCE29DEC261300CE",
		LTP:           50.0,
		BuyDepth:      []models.DepthLevel{{Price: 45.0, Quantity: 5000}},
		SellDepth:     []models.DepthLevel{{Price: 55.0, Quantity: 5000}},
	}
	if res := risk.CheckEntryLiquidity(wide, "BUY", 500, true, cfg); res.Allowed {
		t.Fatalf("expected wide 20%% spread to be blocked, got %+v", res)
	}

	shallow := models.OptionQuote{
		Tradingsymbol: "INFY29DEC261800CE",
		LTP:           40.0,
		BuyDepth:      []models.DepthLevel{{Price: 39.8, Quantity: 100}},
		SellDepth:     []models.DepthLevel{{Price: 40.2, Quantity: 100}, {Price: 40.3, Quantity: 100}},
	}
	if res := risk.CheckEntryLiquidity(shallow, "BUY", 400, true, cfg); res.Allowed {
		t.Fatalf("expected shallow L1-L3 book (200 < 400) to be blocked, got %+v", res)
	}

	healthy := models.OptionQuote{
		Tradingsymbol: "NIFTY29DEC2625500CE",
		LTP:           120.0,
		BuyDepth:      []models.DepthLevel{{Price: 119.6, Quantity: 1000}},
		SellDepth:     []models.DepthLevel{{Price: 120.2, Quantity: 1000}},
	}
	res := risk.CheckEntryLiquidity(healthy, "BUY", 65, false, cfg)
	if !res.Allowed || res.CappedLimit != 120.2 {
		t.Fatalf("expected healthy NIFTY depth to pass with capped limit 120.20, got %+v", res)
	}
}

func TestNSEExpiryCalendarMonthlyVsWeekly(t *testing.T) {
	mon := time.Date(2026, 12, 7, 10, 0, 0, 0, clock.IST)
	nExp, nDTE := feed.NextExpiryForUnderlying(mon, "NIFTY", "nearest", models.ProductMIS, 1)
	if nExp != "2026-12-08" || nDTE != 1 {
		t.Fatalf("expected NIFTY weekly Tuesday 2026-12-08 (1d), got %s (%dd)", nExp, nDTE)
	}
	// Last Tuesday of December 2026 is 2026-12-29.
	bnExp, _ := feed.NextExpiryForUnderlying(mon, "BANKNIFTY", "nearest", models.ProductMIS, 1)
	relExp, _ := feed.NextExpiryForUnderlying(mon, "RELIANCE", "nearest", models.ProductMIS, 1)
	if bnExp != "2026-12-29" || relExp != "2026-12-29" {
		t.Fatalf("expected BANKNIFTY & RELIANCE monthly last-Tuesday 2026-12-29, got bn=%s rel=%s", bnExp, relExp)
	}
}

func TestSideAwarePhysicalDeliveryCutoffs(t *testing.T) {
	cfg := config.DefaultSettings()
	exp := "2026-12-29" // Tuesday

	// Friday 2026-12-25 is Christmas (NSE holiday), so Tuesday 2026-12-22 is E-4 trading days
	// before Tuesday 2026-12-29 (Wed23, Thu24, Mon28, Tue29 = 4 TD).
	e4Morning := time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)
	e4Close := time.Date(2026, 12, 22, 15, 20, 0, 0, clock.IST)
	e1Close := time.Date(2026, 12, 28, 15, 20, 0, 0, clock.IST)

	// Stock LONG: blocked at E-4, force-exit at E-4 15:15 IST.
	if dv := risk.CheckDelivery(e4Morning, true, "BUY", exp, cfg); dv.AllowEntry || dv.ForceExit {
		t.Fatalf("expected Stock Long entry blocked (no exit yet) at E-4 10:00, got %+v", dv)
	}
	if dv := risk.CheckDelivery(e4Close, true, "BUY", exp, cfg); !dv.ForceExit {
		t.Fatalf("expected Stock Long force exit at E-4 15:20 IST, got %+v", dv)
	}

	// Stock SHORT: ALLOWED at E-4 (exempt from E-4..E-2 ramp!), force-exit at E-1 15:15 IST.
	if dv := risk.CheckDelivery(e4Morning, true, "SELL", exp, cfg); !dv.AllowEntry || dv.ForceExit {
		t.Fatalf("expected Stock Short allowed at E-4 10:00, got %+v", dv)
	}
	if dv := risk.CheckDelivery(e1Close, true, "SELL", exp, cfg); !dv.ForceExit {
		t.Fatalf("expected Stock Short force exit at E-1 15:20 IST, got %+v", dv)
	}

	// Cash-settled INDEX: still clear at E-4.
	if dv := risk.CheckDelivery(e4Close, false, "BUY", exp, cfg); !dv.AllowEntry || dv.ForceExit {
		t.Fatalf("expected cash-settled Index clear at E-4, got %+v", dv)
	}
}

func TestPhoenixBudgeterAutoDownscalesWithoutDistortingSL(t *testing.T) {
	cfg := config.DefaultSettings()
	cfg.MaxDailyLossINR = 250000
	cfg.PhoenixMinRounds = 2
	// Realistic capital (4.2L): fits downscaled rounds on NIFTY (notional ~16.6L), NOT full 8R (~10L+ reserve).
	plan := risk.PlanPhoenixBudget(models.StrategyP2, "NIFTY", 25500, 65, 1, 300, 0.50, 19500, 420000, cfg)
	if !plan.Allowed {
		t.Fatalf("expected Phoenix auto-downscale to fit 4.2L capital, got %+v", plan)
	}
	if plan.RoundsPlanned >= plan.RoundsOriginal {
		t.Fatalf("expected rounds downscaled from %d, got %d", plan.RoundsOriginal, plan.RoundsPlanned)
	}
	// Very tight capital (1.8L < 2R reserve ~2.62L) -> cleanly skip with exact gap message.
	tiny := risk.PlanPhoenixBudget(models.StrategyP2, "RELIANCE", 1300, 500, 1, 60, 0.50, 30000, 20000, cfg)
	if tiny.Allowed || !strings.Contains(tiny.Reason, "RELIANCE") || !strings.Contains(tiny.Reason, "needs") {
		t.Fatalf("expected clear skip gap reason for tiny capital, got %+v", tiny)
	}
}

func TestScannerRankAndFallbackToSecondCandidate(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, clock.IST)
	cfg := config.DefaultSettings()
	cfg.MinScannerScore = 60
	cfg.MaxDailyLossINR = 250000
	cfg.EnabledStrategies = map[string]bool{"P1": true, "P2": false, "P3": false, "P4": false, "P5": false, "S0": true, "S1": false, "S2": false, "S3": false}

	// Candidate #1 NIFTY has a wide illiquid spread -> rejected; Candidate #2 RELIANCE passes -> promoted!
	inputs := []scanner.Stage2Input{
		{
			Metrics: scanner.SpotMetrics{Info: models.InstrumentInfo{Symbol: "NIFTY", Category: "INDEX", DefaultLotSize: 65}, Spot: 25500, VIX: 14, Expiry: "2026-12-29", DTE: 12, TradingDTE: 7},
			CE:      &models.OptionQuote{Tradingsymbol: "NCE", LTP: 100, BuyDepth: []models.DepthLevel{{Price: 90, Quantity: 1000}}, SellDepth: []models.DepthLevel{{Price: 110, Quantity: 1000}}},
			PE:      &models.OptionQuote{Tradingsymbol: "NPE", LTP: 100, BuyDepth: []models.DepthLevel{{Price: 99, Quantity: 1000}}, SellDepth: []models.DepthLevel{{Price: 101, Quantity: 1000}}},
		},
		{
			Metrics: scanner.SpotMetrics{Info: models.InstrumentInfo{Symbol: "RELIANCE", Category: "STOCK", DefaultLotSize: 500}, Spot: 1300, VIX: 14, Expiry: "2026-12-29", DTE: 12, TradingDTE: 7},
			CE:      &models.OptionQuote{Tradingsymbol: "RCE", LTP: 30, BuyDepth: []models.DepthLevel{{Price: 29.8, Quantity: 2000}}, SellDepth: []models.DepthLevel{{Price: 30.2, Quantity: 2000}}},
			PE:      &models.OptionQuote{Tradingsymbol: "RPE", LTP: 30, BuyDepth: []models.DepthLevel{{Price: 29.8, Quantity: 2000}}, SellDepth: []models.DepthLevel{{Price: 30.2, Quantity: 2000}}},
		},
	}
	ranked := scanner.RankStage2(now, inputs, cfg, models.RegimeRangeBound, 500000)
	if len(ranked) < 2 || !ranked[0].Eligible || ranked[0].Underlying != "RELIANCE" {
		t.Fatalf("expected RELIANCE promoted to #1 eligible when NIFTY fails depth guard, got %+v", ranked)
	}
}

func TestS1GroupNetCreditAndS2GroupPeakMTM(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)
	cfg := config.DefaultSettings()
	cfg.CombinedTargetPct = 0.40
	snap := &models.MarketSnapshot{Timestamp: now, Underlying: "NIFTY", Expiry: "2026-12-29", DTE: 7, StepIndex: 10, Quotes: map[string]models.OptionQuote{}}

	// S1: Only 1 surviving short leg remains after the other hit SL, yet GroupNetCredit=10000 is preserved.
	s1 := strategy.NewS1IronFly()
	s1Exit := s1.Evaluate(strategy.EvalContext{
		Now: now, Snapshot: snap, Settings: cfg, Product: models.ProductMIS,
		OpenLegs: []models.PositionLeg{{
			ID: "l1", GroupID: "G1", Strategy: models.StrategyS1, Product: models.ProductMIS,
			Tradingsymbol: "NIFTY_CE", Side: "SELL", Quantity: 65, EntryPrice: 100, CurrentPrice: 35,
			UnrealizedPnL: 4225, GroupNetCredit: 10000, Status: "OPEN", Expiry: "2026-12-29",
		}},
	})
	if len(s1Exit) != 1 || s1Exit[0].Reason != "COMBINED_TARGET" {
		t.Fatalf("expected S1 persisted GroupNetCredit to trigger COMBINED_TARGET, got %+v", s1Exit)
	}

	// S2: Individual PeakPrices sum way higher than combined peak, but GroupPeakMTM stays below 20% activation!
	s2 := strategy.NewS2LongStraddle()
	s2Stay := s2.Evaluate(strategy.EvalContext{
		Now: now, Snapshot: snap, Settings: cfg, Product: models.ProductMIS,
		OpenLegs: []models.PositionLeg{
			{ID: "c1", GroupID: "G2", Strategy: models.StrategyS2, Product: models.ProductMIS, Side: "BUY", Quantity: 65, EntryPrice: 100, PeakPrice: 140, UnrealizedPnL: 200, GroupPeakMTM: 1200, Status: "OPEN", OpenedAt: now, Expiry: "2026-12-29"},
			{ID: "p1", GroupID: "G2", Strategy: models.StrategyS2, Product: models.ProductMIS, Side: "BUY", Quantity: 65, EntryPrice: 100, PeakPrice: 140, UnrealizedPnL: 200, GroupPeakMTM: 1200, Status: "OPEN", OpenedAt: now, Expiry: "2026-12-29"},
		},
	})
	if len(s2Stay) != 0 {
		t.Fatalf("expected S2 NOT to prematurely exit when true combined GroupPeakMTM < 20%%, got %+v", s2Stay)
	}
}

func TestSessionExpiryDetectionBefore6AMIST(t *testing.T) {
	now := time.Date(2026, 12, 23, 9, 0, 0, 0, clock.IST)
	yesterday := time.Date(2026, 12, 22, 18, 0, 0, 0, clock.IST)
	todayFresh := time.Date(2026, 12, 23, 8, 45, 0, 0, clock.IST)
	if !kite.IsConfigStaleBefore6AMIST(yesterday, now) {
		t.Fatalf("expected yesterday token to be flagged stale before 06:00 IST")
	}
	if kite.IsConfigStaleBefore6AMIST(todayFresh, now) {
		t.Fatalf("expected 08:45 IST token to be considered fresh")
	}
}

func TestSanitizeTagAlphanumeric(t *testing.T) {
	tag := kite.SanitizeTag("P2-R1_25500-CE!very-long-tag-here")
	if len(tag) == 0 || len(tag) > 20 || strings.ContainsAny(tag, "-_!") {
		t.Fatalf("expected 1-20 ASCII alphanumeric tag, got %q", tag)
	}
}
