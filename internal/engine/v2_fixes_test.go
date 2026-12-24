package engine

import (
	"context"
	"math"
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

type fixedClock struct {
	t       time.Time
	virtual bool
}

func (c fixedClock) Now() time.Time    { return c.t }
func (c fixedClock) NowIST() time.Time { return c.t.In(clock.IST) }
func (c fixedClock) IsVirtual() bool   { return c.virtual }

type singleSnapFeed struct {
	snap *models.MarketSnapshot
	sent bool
}

func (f *singleSnapFeed) Name() string               { return "single-snap-test" }
func (f *singleSnapFeed) Mode() models.ExecutionMode { return models.ModeReplay }
func (f *singleSnapFeed) Reset()                     { f.sent = false }
func (f *singleSnapFeed) Next(_ context.Context) (*models.MarketSnapshot, bool, error) {
	if f.sent {
		return nil, false, nil
	}
	f.sent = true
	return f.snap, true, nil
}

func TestV2Fix_ScannerFallbackInEngineStep(t *testing.T) {
	eng, paths, st := setupTestEngine(t, false, false, 50000)

	// Fake kite CLI: rejects orders place for RELIANCE, accepts INFY (dry-run mode).
	// Returns non-zero on market quote so snapshotForSymbol falls back to synthetic depth chain.
	fakeKite := filepath.Join(paths.DataDir, "fake_kite_fallback.sh")
	script := `#!/bin/sh
cmd="$*"
case "$cmd" in
  *"orders place"*"RELIANCE"*)
    echo '{"error":"RMS: Stock margin blocked"}' >&2
    exit 1
    ;;
  *"orders place"*)
    echo '{"order_id":"DRY123","status":"DRY_RUN"}'
    exit 0
    ;;
  *)
    exit 1
    ;;
esac
`
	if err := os.WriteFile(fakeKite, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	eng.kiteClient = kite.NewClient(fakeKite, paths.KiteConfig, false, func() bool { return false })

	// Configure AUTO AI + ScannerEnabled with default settings.
	cfg := eng.cfgMgr.Get()
	cfg.ScannerEnabled = true
	cfg.MaxConcurrentBaskets = 1
	cfg.MarginCapitalINR = 1500000
	cfg.ScannerIntervalMin = 5
	cfg.MaxEntriesPerDay = 5
	cfg.ReentryCooldownMin = 0
	if _, err := eng.cfgMgr.Update(cfg); err != nil {
		t.Fatal(err)
	}

	// Thursday 2026-12-17 10:00 IST -> exact 7 trading days to 2026-12-29 monthly expiry (Dec 25 holiday).
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, clock.IST)
	eng.mode = models.ModeLiveDry
	eng.selectionMode = models.SelectAutoAI
	eng.product = models.ProductMIS
	eng.activeClk = fixedClock{t: now, virtual: true}

	relChain := feed.BuildOptionChain(now, "RELIANCE", 1300, 14.0, "2026-12-29", 12, 0.05)
	snap := &models.MarketSnapshot{
		Timestamp: now, Underlying: "RELIANCE", Spot: 1300, SpotOpen: 1295,
		SpotHigh: 1308, SpotLow: 1292, PrevClose: 1295, VWAP: 1298,
		ORBHigh: 1302, ORBLow: 1294, VIX: 14.0, VIXOpen: 14.0,
		Expiry: "2026-12-29", DTE: 12, TradingDTE: 7, LotSize: 500, StrikeStep: 20,
		IsStock: true, Quotes: relChain, Source: "test", StepIndex: 5,
	}
	eng.activeFeed = &singleSnapFeed{snap: snap}

	sess := eng.sessLocked()
	sess.lastScanAt = now // skip RunScanner call and use ranked #1 -> #2 candidates directly
	sess.lastRegime = &models.RegimeDecision{
		Regime: models.RegimeRangeBound, Strategy: models.StrategyP1,
		Conviction: 80, RiskMultiplier: 1.0, AllowNewEntries: true,
	}
	sess.scannerCandidates = []models.ScannerCandidate{
		{Rank: 1, Underlying: "RELIANCE", Category: "STOCK", Strategy: models.StrategyP1, Score: 88, Eligible: true, Expiry: "2026-12-29", DTE: 12, TradingDTE: 7},
		{Rank: 2, Underlying: "INFY", Category: "STOCK", Strategy: models.StrategyP1, Score: 84, Eligible: true, Expiry: "2026-12-29", DTE: 12, TradingDTE: 7},
	}

	more, err := eng.Step(context.Background())
	if err != nil || !more {
		t.Fatalf("Engine.Step failed: more=%v err=%v", more, err)
	}

	openLegs := eng.State(context.Background(), false).Positions
	if len(openLegs) == 0 {
		t.Fatalf("expected #2 candidate (INFY) to fill after #1 (RELIANCE) was rejected")
	}
	for _, leg := range openLegs {
		if leg.Underlying != "INFY" {
			t.Fatalf("expected open leg underlying INFY (fallback #2), got %s (%s)", leg.Underlying, leg.Tradingsymbol)
		}
	}
	ords, _ := st.ListOrdersByMode(models.ModeLiveDry, 20)
	sawRelReject := false
	for _, o := range ords {
		if strings.Contains(o.Tradingsymbol, "RELIANCE") && o.Status == "REJECTED" {
			sawRelReject = true
		}
	}
	if !sawRelReject {
		t.Fatalf("expected RELIANCE REJECTED order recorded before fallback to INFY, got %+v", ords)
	}
}

func TestV2Fix_ZerodhaNFOSymbolFormattingAndLocalCache(t *testing.T) {
	cases := []struct {
		und, exp string
		strike   int
		ot       string
		want     string
	}{
		{"NIFTY", "2026-12-29", 25500, "CE", "NIFTY26DEC25500CE"},       // monthly last Tuesday
		{"NIFTY", "2026-12-08", 25500, "CE", "NIFTY26D0825500CE"},       // non-monthly weekly Dec
		{"NIFTY", "2026-10-06", 25000, "PE", "NIFTY26O0625000PE"},       // non-monthly weekly Oct
		{"NIFTY", "2026-11-03", 25000, "CE", "NIFTY26N0325000CE"},       // non-monthly weekly Nov
		{"NIFTY", "2026-04-07", 24000, "CE", "NIFTY2640724000CE"},       // non-monthly weekly Apr
		{"RELIANCE", "2026-12-29", 1300, "CE", "RELIANCE26DEC1300CE"},   // monthly stock
		{"NIFTY", "2026-03-30", 25500, "CE", "NIFTY26MAR25500CE"},       // holiday-shifted monthly (Mar 31 -> Mar 30)
	}
	for _, tc := range cases {
		got := feed.FormatZerodhaNFOSymbol(tc.und, tc.exp, tc.strike, tc.ot)
		if got != tc.want {
			t.Fatalf("FormatZerodhaNFOSymbol(%s, %s, %d, %s) = %q, want %q", tc.und, tc.exp, tc.strike, tc.ot, got, tc.want)
		}
	}

	// Verify shared daily cache loads <data_dir>/kite_cache/kite/instruments.json.
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "kite_cache", "kite")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	instJSON := `[{"exchange":"NFO","tradingsymbol":"NIFTY26D0825500CE","name":"NIFTY","expiry":"2026-12-08","strike":25500,"instrument_type":"CE","lot_size":75}]`
	if err := os.WriteFile(filepath.Join(cacheDir, "instruments.json"), []byte(instJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	kc := kite.NewClient("", filepath.Join(tmp, "kite_config.json"), false, func() bool { return false })
	tsym, lot, found := kc.ResolveOptionSymbol(context.Background(), "2026-12-07", "NIFTY", "2026-12-08", 25500, "CE")
	if !found || tsym != "NIFTY26D0825500CE" || lot != 75 {
		t.Fatalf("ResolveOptionSymbol failed: found=%v tsym=%q lot=%d", found, tsym, lot)
	}
}

func TestV2Fix_PhoenixCycleBudgetAndSafeRecovery(t *testing.T) {
	// 1. Default settings use dedicated phoenix_max_cycle_loss_inr (₹1,00,000), independent of intraday limit.
	cfg := config.DefaultSettings()
	if cfg.PhoenixMaxCycleLossINR != 100000 {
		t.Fatalf("expected default PhoenixMaxCycleLossINR=100000, got %.0f", cfg.PhoenixMaxCycleLossINR)
	}
	cfg.PhoenixMaxCycleLossINR = 30000 // Pin ₹30k cycle cap to verify independence from tight ₹5k intraday cap.
	cfg.MaxDailyLossINR = 5000         // tight intraday limit must NOT veto multi-week Phoenix cycle
	plan := risk.PlanPhoenixBudget(models.StrategyP2, "NIFTY", 25500, 65, 1, 300, 0.50, 19500, 420000, cfg)
	if !plan.Allowed || plan.PlannedCumSLLossINR > cfg.PhoenixMaxCycleLossINR {
		t.Fatalf("expected Phoenix plan allowed under ₹30k cycle cap even with ₹5k intraday limit, got %+v", plan)
	}

	// 2. Recovery checks per-CycleID (ignores unrelated basket), uses cycle's underlying,
	//    and does NOT advance RoundCurrent or Status when PlaceOrder rejects!
	eng, paths, _ := setupTestEngine(t, false, false, 50000)
	fakeKite := filepath.Join(paths.DataDir, "fake_kite_rec_fail.sh")
	script := "#!/bin/sh\necho '{\"error\":\"RMS: Recovery rejected\"}' >&2\nexit 1\n"
	if err := os.WriteFile(fakeKite, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	eng.kiteClient = kite.NewClient(fakeKite, paths.KiteConfig, false, func() bool { return false })
	cfg = eng.cfgMgr.Get()
	cfg.MarginCapitalINR = 1000000
	cfg.MaxConcurrentBaskets = 2
	_, _ = eng.cfgMgr.Update(cfg)

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)
	eng.mode = models.ModeLiveDry
	eng.product = models.ProductNRML
	eng.activeClk = fixedClock{t: now, virtual: true}

	sess := eng.sessLocked()
	// Unrelated open leg in ANOTHER basket/cycle must NOT block CYC1 recovery.
	sess.openLegs = []models.PositionLeg{{
		ID: "other1", GroupID: "OTHER_GRP", CycleID: "OTHER_CYC", Underlying: "BANKNIFTY",
		Tradingsymbol: "BANKNIFTY26DEC53000CE", Side: "SELL", Quantity: 30, Status: "OPEN",
	}}
	sess.phoenixCycles["CYC1"] = &models.PhoenixCycle{
		CycleID: "CYC1", Mode: models.ModeLiveDry, Strategy: models.StrategyP2,
		Underlying: "NIFTY", OptionType: "BOTH", Status: "WAITING_NEXT_DTE",
		RoundCurrent: 0, RoundMaxPlanned: 4, RoundMaxOriginal: 8, BaseLots: 1,
		LastExpiry: "2026-12-29", CumulativeLoss: 6500, BudgetedMaxLoss: 25000,
	}

	// Active snapshot is RELIANCE (different symbol!) so recovery must resolve NIFTY itself.
	activeSnap := &models.MarketSnapshot{
		Timestamp: now, Underlying: "RELIANCE", Spot: 1300, VIX: 14,
		Expiry: "2026-12-29", DTE: 7, TradingDTE: 4, LotSize: 500, IsStock: true,
		Quotes: map[string]models.OptionQuote{},
	}
	eng.maybeTriggerPhoenixRecovery(context.Background(), activeSnap, cfg)

	cyc := sess.phoenixCycles["CYC1"]
	if cyc.RoundCurrent != 0 || cyc.Status != "WAITING_NEXT_DTE" {
		t.Fatalf("expected rejected recovery NOT to advance round/status, got RoundCurrent=%d Status=%s", cyc.RoundCurrent, cyc.Status)
	}
}

func TestV2Fix_SideAwareZeroLiquidityAndNonSwallowedExitError(t *testing.T) {
	// Side-aware zero liquidity:
	// BUY exit (buyback) needs SellDepth; empty SellDepth with full BuyDepth IS zero liquidity.
	onlyBuyers := models.OptionQuote{BuyDepth: []models.DepthLevel{{Price: 50, Quantity: 100}}}
	if !isZeroLiquidity(onlyBuyers, "BUY", true, nil) {
		t.Fatalf("expected BUY exit to treat empty SellDepth as zero liquidity")
	}
	if isZeroLiquidity(onlyBuyers, "SELL", true, nil) {
		t.Fatalf("expected SELL exit NOT to treat populated BuyDepth as zero liquidity")
	}
	onlySellers := models.OptionQuote{SellDepth: []models.DepthLevel{{Price: 50, Quantity: 100}}}
	if !isZeroLiquidity(onlySellers, "SELL", true, nil) {
		t.Fatalf("expected SELL exit to treat empty BuyDepth as zero liquidity")
	}
	if isZeroLiquidity(onlySellers, "BUY", true, nil) {
		t.Fatalf("expected BUY exit NOT to treat populated SellDepth as zero liquidity")
	}

	// Dry-run PlaceOrder error on exit must NOT be swallowed -> EXIT_PENDING_MANUAL + REJECTED order!
	eng, paths, st := setupTestEngine(t, false, false, 10000)
	fakeKite := filepath.Join(paths.DataDir, "fake_kite_exit_fail.sh")
	script := "#!/bin/sh\necho '{\"error\":\"RMS: Exit rejected\"}' >&2\nexit 1\n"
	if err := os.WriteFile(fakeKite, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	eng.kiteClient = kite.NewClient(fakeKite, paths.KiteConfig, false, func() bool { return false })
	eng.mode = models.ModeLiveDry
	now := time.Date(2026, 12, 22, 14, 0, 0, 0, clock.IST)
	eng.activeClk = fixedClock{t: now, virtual: true}

	sess := eng.sessLocked()
	leg := models.PositionLeg{
		ID: "leg1", GroupID: "G1", Strategy: models.StrategyS1, Mode: models.ModeLiveDry,
		Product: models.ProductMIS, Underlying: "NIFTY", Exchange: "NFO",
		Tradingsymbol: "NIFTY26DEC25500CE", Strike: 25500, OptionType: "CE",
		Expiry: "2026-12-29", Side: "SELL", Quantity: 65, Lots: 1,
		EntryPrice: 120, CurrentPrice: 100, Status: "OPEN", OpenedAt: now,
	}
	sess.openLegs = []models.PositionLeg{leg}
	snap := &models.MarketSnapshot{
		Timestamp: now, Underlying: "NIFTY", Spot: 25500, Expiry: "2026-12-29", DTE: 7,
		Quotes: map[string]models.OptionQuote{
			"NIFTY26DEC25500CE": {
				Tradingsymbol: "NIFTY26DEC25500CE", LTP: 100, Bid: 99.5, Ask: 100.5,
				BuyDepth:  []models.DepthLevel{{Price: 99.5, Quantity: 500}},
				SellDepth: []models.DepthLevel{{Price: 100.5, Quantity: 500}},
			},
		},
	}
	exitIntent := models.OrderIntent{
		Tag: "EXIT1", Strategy: models.StrategyS1, GroupID: "G1",
		Exchange: "NFO", Tradingsymbol: "NIFTY26DEC25500CE", Underlying: "NIFTY",
		TransactionType: "BUY", OrderType: "LIMIT", Product: models.ProductMIS,
		Quantity: 65, Lots: 1, LimitPrice: 100.5, IsExit: true, Reason: "TEST_EXIT",
	}
	closed := eng.executeSmartExit(context.Background(), snap, eng.cfgMgr.Get(), exitIntent)
	if closed {
		t.Fatalf("expected executeSmartExit to return false on dry-run PlaceOrder error")
	}
	if sess.openLegs[0].Status != "EXIT_PENDING_MANUAL" {
		t.Fatalf("expected leg marked EXIT_PENDING_MANUAL, got %s", sess.openLegs[0].Status)
	}
	ords, _ := st.ListOrdersByMode(models.ModeLiveDry, 10)
	if len(ords) != 1 || ords[0].Status != "REJECTED" || !strings.Contains(ords[0].Error, "Exit rejected") {
		t.Fatalf("expected REJECTED exit order recorded, got %+v", ords)
	}

	// Verify short-buyback failure inside Engine.Step() halts wing exit (keeps hedge intact)!
	sess.openLegs = []models.PositionLeg{
		{
			ID: "s_leg", GroupID: "G_SEQ", Strategy: models.StrategyS1, Mode: models.ModeLiveDry,
			Product: models.ProductMIS, Underlying: "NIFTY", Exchange: "NFO",
			Tradingsymbol: "NIFTY26DEC25500CE", Strike: 25500, OptionType: "CE",
			Expiry: "2026-12-29", Side: "SELL", Quantity: 65, Lots: 1,
			EntryPrice: 100, CurrentPrice: 160, StopLossPrice: 128, Status: "OPEN", OpenedAt: now,
		},
		{
			ID: "w_leg", GroupID: "G_SEQ", Strategy: models.StrategyS1, Mode: models.ModeLiveDry,
			Product: models.ProductMIS, Underlying: "NIFTY", Exchange: "NFO",
			Tradingsymbol: "NIFTY26DEC25700CE", Strike: 25700, OptionType: "CE",
			Expiry: "2026-12-29", Side: "BUY", Quantity: 65, Lots: 1,
			EntryPrice: 20, CurrentPrice: 55, StopLossPrice: 2, Status: "OPEN", OpenedAt: now,
		},
	}
	snap2 := &models.MarketSnapshot{
		Timestamp: time.Date(2026, 12, 22, 15, 20, 0, 0, clock.IST), Underlying: "NIFTY", Spot: 25500,
		Expiry: "2026-12-29", DTE: 7, StepIndex: 10,
		Quotes: map[string]models.OptionQuote{
			"NIFTY26DEC25500CE": {Tradingsymbol: "NIFTY26DEC25500CE", LTP: 160, Bid: 159, Ask: 161, BuyDepth: []models.DepthLevel{{Price: 159, Quantity: 500}}, SellDepth: []models.DepthLevel{{Price: 161, Quantity: 500}}},
			"NIFTY26DEC25700CE": {Tradingsymbol: "NIFTY26DEC25700CE", LTP: 55, Bid: 54, Ask: 56, BuyDepth: []models.DepthLevel{{Price: 54, Quantity: 500}}, SellDepth: []models.DepthLevel{{Price: 56, Quantity: 500}}},
		},
	}
	eng.activeClk = fixedClock{t: snap2.Timestamp, virtual: true}
	eng.activeFeed = &singleSnapFeed{snap: snap2}
	_, _ = eng.Step(context.Background())

	wingStatus := ""
	for _, l := range sess.openLegs {
		if l.ID == "w_leg" {
			wingStatus = l.Status
		}
	}
	if wingStatus != "OPEN" {
		t.Fatalf("expected protective wing to remain OPEN when short buyback failed, got %s", wingStatus)
	}
}

func TestV2Fix_LiveDryFeedVWAPVolumeDelta(t *testing.T) {
	f := feed.NewLiveDryFeed(fixedClock{t: time.Now(), virtual: true}, nil, "RELIANCE", 500, 0.05, nil, nil)
	// First cumulative volume snapshot seeds prevCumVolume=1000.
	_ = f.UpdateVWAP(1300.0, 1000)
	// Delta 1: +200 @ 1310.0, Delta 2: +800 @ 1320.0 -> VWAP = (1310*200 + 1320*800) / 1000 = 1318.0
	_ = f.UpdateVWAP(1310.0, 1200)
	got := f.UpdateVWAP(1320.0, 2000)
	if math.Abs(got-1318.0) > 0.01 {
		t.Fatalf("expected volume-delta VWAP 1318.00, got %.4f", got)
	}
}

func TestV2Fix_BaselineLegsPopulateStrikeAcrossRolls(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 50000)
	eng.product = models.ProductNRML
	cfg := eng.cfgMgr.Get()
	sess := eng.sessLocked()

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)
	eng.activeClk = fixedClock{t: now, virtual: true}
	chain := feed.BuildOptionChain(now, "NIFTY", 25500, 14, "2026-12-29", 7, 0.05)
	snap := &models.MarketSnapshot{
		Timestamp: now, Underlying: "NIFTY", Spot: 25500, VIX: 14,
		Expiry: "2026-12-29", DTE: 7, LotSize: 65, StrikeStep: 50,
		Quotes: chain, StepIndex: 5,
	}
	_ = eng.stepBaselineLocked(sess, snap, cfg, now, "2026-12-22")
	if len(sess.baselineLegs) == 0 {
		t.Fatalf("expected baseline legs entered")
	}
	for _, l := range sess.baselineLegs {
		if l.Strike <= 0 || l.OptionType == "" || l.Underlying == "" {
			t.Fatalf("baseline leg missing Strike/OptionType/Underlying: %+v", l)
		}
	}

	// Simulate expiry roll (quotes for old expiry missing): pricing via PriceSingleOption must stay finite & positive.
	nextDay := time.Date(2026, 12, 23, 10, 0, 0, 0, clock.IST)
	rolledSnap := &models.MarketSnapshot{
		Timestamp: nextDay, Underlying: "NIFTY", Spot: 25600, VIX: 14,
		Expiry: "2027-01-05", DTE: 13, LotSize: 65, StrikeStep: 50,
		Quotes: map[string]models.OptionQuote{}, StepIndex: 10,
	}
	_ = eng.stepBaselineLocked(sess, rolledSnap, cfg, nextDay, "2026-12-23")
	for _, l := range sess.baselineLegs {
		if l.Strike <= 0 || math.IsNaN(l.CurrentPrice) || l.CurrentPrice <= 0 {
			t.Fatalf("invalid rolled baseline pricing: %+v", l)
		}
	}
}

func TestV2Fix_NSEHolidayCalendarShiftAndTDCount(t *testing.T) {
	// 2026-03-31 (Tuesday) is Shri Mahavir Jayanti -> expiry shifts backward to Monday 2026-03-30!
	mon := time.Date(2026, 3, 27, 10, 0, 0, 0, clock.IST)
	wExp, _ := feed.NextWeeklyExpiry(mon)
	mExp, _ := feed.LastTuesdayExpiry(mon)
	if wExp != "2026-03-30" || mExp != "2026-03-30" {
		t.Fatalf("expected Mahavir Jayanti holiday shift 2026-03-31 -> 2026-03-30, got weekly=%s monthly=%s", wExp, mExp)
	}

	// Christmas 2026-12-25 (Friday) is excluded from TradingDaysToExpiry.
	// From Tue 2026-12-22 to Tue 2026-12-29: Wed23, Thu24, Mon28, Tue29 = 4 TD (not 5!).
	td := risk.TradingDaysToExpiry(time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST), "2026-12-29")
	if td != 4 {
		t.Fatalf("expected 4 trading days excluding Christmas 2026-12-25, got %d", td)
	}
}

func TestV22_MultiSymbolStockDeliveryExit(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 50000)
	cfg := eng.cfgMgr.Get()
	cfg.ScannerEnabled = false
	_, _ = eng.cfgMgr.Update(cfg)

	// Tuesday 2026-12-22 15:20 IST is E-4 trading days before 2026-12-29 (excluding Christmas 2026-12-25).
	now := time.Date(2026, 12, 22, 15, 20, 0, 0, clock.IST)
	eng.mode = models.ModeReplay
	eng.product = models.ProductNRML
	eng.activeClk = fixedClock{t: now, virtual: true}

	// Open RELIANCE long P2 leg (monthly stock, requires E-4 15:15 IST force exit).
	sess := eng.sessLocked()
	relSym := feed.FormatZerodhaNFOSymbol("RELIANCE", "2026-12-29", 1300, "CE")
	sess.openLegs = []models.PositionLeg{{
		ID: "rel_long_1", GroupID: "REL_G1", Strategy: models.StrategyP2, Mode: models.ModeReplay,
		Product: models.ProductNRML, Underlying: "RELIANCE", Exchange: "NFO",
		Tradingsymbol: relSym, Strike: 1300, OptionType: "CE", Expiry: "2026-12-29",
		Side: "BUY", Quantity: 500, Lots: 1, EntryPrice: 35, CurrentPrice: 36, Status: "OPEN", OpenedAt: now.Add(-24 * time.Hour),
	}}

	// Active feed is NIFTY (IsStock: false)! Engine.Step MUST still evaluate RELIANCE with IsStock: true.
	niftyChain := feed.BuildOptionChain(now, "NIFTY", 25500, 14, "2026-12-29", 7, 0.05)
	niftySnap := &models.MarketSnapshot{
		Timestamp: now, Underlying: "NIFTY", Spot: 25500, VIX: 14,
		Expiry: "2026-12-29", DTE: 7, TradingDTE: 4, LotSize: 65, StrikeStep: 50,
		IsStock: false, Quotes: niftyChain, Source: "replay", StepIndex: 10,
	}
	eng.activeFeed = &singleSnapFeed{snap: niftySnap}

	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatalf("Engine.Step error: %v", err)
	}
	openCount := 0
	for _, l := range sess.openLegs {
		if l.Status == "OPEN" {
			openCount++
		}
	}
	if openCount != 0 {
		t.Fatalf("expected RELIANCE long leg force-closed at E-4 15:20 IST even while activeFeed is NIFTY, got %+v", sess.openLegs)
	}
	trades, _ := st.ListClosedTradesByMode(models.ModeReplay, 10)
	if len(trades) == 0 || !strings.Contains(trades[0].ExitReason, "DELIVERY") {
		t.Fatalf("expected DELIVERY exit reason for RELIANCE E-4 cutoff, got %+v", trades)
	}
}

func TestV22_AutoScanCrossSymbolEntry(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 50000)
	cfg := eng.cfgMgr.Get()
	cfg.Underlying = "NIFTY"
	cfg.ScannerEnabled = true
	cfg.MaxConcurrentBaskets = 1
	cfg.MarginCapitalINR = 1500000
	cfg.ReentryCooldownMin = 0
	if _, err := eng.cfgMgr.Update(cfg); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 17, 10, 15, 0, 0, clock.IST)
	eng.mode = models.ModeReplay
	eng.selectionMode = models.SelectAutoAI
	eng.product = models.ProductMIS
	eng.activeClk = fixedClock{t: now, virtual: true}

	niftyChain := feed.BuildOptionChain(now, "NIFTY", 25500, 14, "2026-12-29", 12, 0.05)
	niftySnap := &models.MarketSnapshot{
		Timestamp: now, Underlying: "NIFTY", Spot: 25500, SpotOpen: 25480, SpotHigh: 25550, SpotLow: 25450,
		VIX: 14, Expiry: "2026-12-29", DTE: 12, TradingDTE: 7, LotSize: 65, StrikeStep: 50,
		IsStock: false, Quotes: niftyChain, Source: "replay", StepIndex: 5,
	}
	eng.activeFeed = &singleSnapFeed{snap: niftySnap}

	sess := eng.sessLocked()
	sess.lastScanAt = now
	sess.lastRegime = &models.RegimeDecision{
		Regime: models.RegimeRangeBound, Strategy: models.StrategyP1,
		Conviction: 82, RiskMultiplier: 1.0, AllowNewEntries: true,
	}
	sess.lastStage1Metrics["RELIANCE"] = scanner.SpotMetrics{
		Info: models.InstrumentInfo{Symbol: "RELIANCE", Category: "STOCK", DefaultLotSize: 500, DefaultStrikeStep: 20},
		Spot: 1312, Open: 1290, High: 1320, Low: 1285, Close: 1288,
		VWAP: 1304, ORBHigh: 1300, ORBLow: 1288, Trend7DPct: 3.4, VIX: 14.5,
		Expiry: "2026-12-29", DTE: 12, TradingDTE: 7,
	}
	sess.scannerCandidates = []models.ScannerCandidate{
		{Rank: 1, Underlying: "RELIANCE", Category: "STOCK", Strategy: models.StrategyP1, Score: 90, Eligible: true, Expiry: "2026-12-29", DTE: 12, TradingDTE: 7},
		{Rank: 2, Underlying: "NIFTY", Category: "INDEX", Strategy: models.StrategyP1, Score: 78, Eligible: true, Expiry: "2026-12-29", DTE: 12, TradingDTE: 7},
	}

	// Verify snapshotForSymbol preserves real Stage-1 metrics (not flat Spot*1.003 / Trend7DPct=0).
	rs := eng.snapshotForSymbol(context.Background(), "RELIANCE", niftySnap, now, models.ProductMIS, cfg, models.ModeReplay)
	if rs.Trend7DPct != 3.4 || rs.VWAP != 1304 || rs.ORBHigh != 1300 || rs.SpotHigh != 1320 || !rs.IsStock {
		t.Fatalf("expected real Stage-1 metrics inside snapshotForSymbol, got %+v", rs)
	}

	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatalf("Engine.Step error: %v", err)
	}
	if eng.cfgMgr.Get().Underlying != "NIFTY" {
		t.Fatalf("expected cfg.Underlying to remain untouched as NIFTY, got %s", eng.cfgMgr.Get().Underlying)
	}
	if len(sess.openLegs) == 0 {
		t.Fatalf("expected RELIANCE auto-scan entry to fill")
	}
	expectedQty := 500 * max(1, cfg.BaseLots)
	for _, leg := range sess.openLegs {
		if leg.Underlying != "RELIANCE" || leg.Quantity != expectedQty || leg.Lots != max(1, cfg.BaseLots) || leg.Expiry != "2026-12-29" {
			t.Fatalf("unexpected open leg fields (want RELIANCE qty=%d lots=%d exp=2026-12-29): %+v", expectedQty, max(1, cfg.BaseLots), leg)
		}
	}
}

func TestV22_NoOrphanPhoenixAndPartialRollback(t *testing.T) {
	// Part A: Rejected Round-0 Phoenix entry leaves ZERO BASE_OPEN rows in phoenix_cycles.
	eng, paths, st := setupTestEngine(t, false, false, 50000)
	fakeRejectAll := filepath.Join(paths.DataDir, "fake_kite_reject_all.sh")
	if err := os.WriteFile(fakeRejectAll, []byte("#!/bin/sh\necho '{\"error\":\"RMS: Denied\"}' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	eng.kiteClient = kite.NewClient(fakeRejectAll, paths.KiteConfig, false, func() bool { return false })
	cfg := eng.cfgMgr.Get()
	cfg.MarginCapitalINR = 1500000
	cfg.PhoenixMaxCycleLossINR = 50000
	_, _ = eng.cfgMgr.Update(cfg)

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)
	eng.mode = models.ModeLiveDry
	eng.activeClk = fixedClock{t: now, virtual: true}
	sess := eng.sessLocked()
	chain := feed.BuildOptionChain(now, "NIFTY", 25500, 14, "2026-12-29", 7, 0.05)
	snap := &models.MarketSnapshot{
		Timestamp: now, Underlying: "NIFTY", Spot: 25500, VIX: 14,
		Expiry: "2026-12-29", DTE: 7, TradingDTE: 4, LotSize: 65, StrikeStep: 50,
		Quotes: chain, Source: "live-dry", StepIndex: 1,
	}
	ceSym := feed.FormatZerodhaNFOSymbol("NIFTY", "2026-12-29", 25500, "CE")
	peSym := feed.FormatZerodhaNFOSymbol("NIFTY", "2026-12-29", 25500, "PE")
	entries := []models.OrderIntent{
		{Tag: "P2CE", Strategy: models.StrategyP2, GroupID: "GRP_PHX_A", CycleID: "CYC_A", PhoenixRound: 0, Underlying: "NIFTY", Exchange: "NFO", Tradingsymbol: ceSym, Strike: 25500, OptionType: "CE", Expiry: "2026-12-29", TransactionType: "BUY", OrderType: "LIMIT", Product: models.ProductNRML, Quantity: 65, Lots: 1, LimitPrice: 120},
		{Tag: "P2PE", Strategy: models.StrategyP2, GroupID: "GRP_PHX_A", CycleID: "CYC_A", PhoenixRound: 0, Underlying: "NIFTY", Exchange: "NFO", Tradingsymbol: peSym, Strike: 25500, OptionType: "PE", Expiry: "2026-12-29", TransactionType: "BUY", OrderType: "LIMIT", Product: models.ProductNRML, Quantity: 65, Lots: 1, LimitPrice: 120},
	}
	budgeted := eng.filterAndBudgetEntries(context.Background(), sess, snap, cfg, models.StrategyP2, entries, now, models.ModeLiveDry)
	if len(budgeted) != 2 {
		t.Fatalf("expected budgeted 2-leg P2 basket, got %d", len(budgeted))
	}
	// Before executeIntent runs, phoenix_cycles MUST still have ZERO rows!
	if dbCycles, _ := st.ListPhoenixCyclesByMode(models.ModeLiveDry); len(dbCycles) != 0 {
		t.Fatalf("expected ZERO persisted phoenix_cycles before fill confirmation, got %+v", dbCycles)
	}
	if ok := eng.executeBasketWithRollback(context.Background(), sess, snap, cfg, budgeted, models.ModeLiveDry); ok {
		t.Fatalf("expected rejected Round-0 basket to return false")
	}
	if dbCycles, _ := st.ListPhoenixCyclesByMode(models.ModeLiveDry); len(dbCycles) != 0 || len(sess.phoenixCycles) != 0 {
		t.Fatalf("expected ZERO orphan BASE_OPEN cycles after rejection, map=%+v db=%+v", sess.phoenixCycles, dbCycles)
	}

	// Part B: Partial multi-leg fill (Leg 1 CE fills, Leg 2 PE rejects) -> Leg 1 immediately squared off + CRITICAL event!
	fakePartial := filepath.Join(paths.DataDir, "fake_kite_partial.sh")
	script := `#!/bin/sh
cmd="$*"
case "$cmd" in
  *"orders place"*"PE"*)
    echo '{"error":"RMS: PE leg rejected"}' >&2
    exit 1
    ;;
  *"orders place"*)
    echo '{"order_id":"DRY_OK","status":"DRY_RUN"}'
    exit 0
    ;;
  *)
    exit 1
    ;;
esac
`
	if err := os.WriteFile(fakePartial, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	eng.kiteClient = kite.NewClient(fakePartial, paths.KiteConfig, false, func() bool { return false })
	entriesB := []models.OrderIntent{
		{Tag: "P2CEB", Strategy: models.StrategyP2, GroupID: "GRP_PHX_B", CycleID: "CYC_B", PhoenixRound: 0, Underlying: "NIFTY", Exchange: "NFO", Tradingsymbol: ceSym, Strike: 25500, OptionType: "CE", Expiry: "2026-12-29", TransactionType: "BUY", OrderType: "LIMIT", Product: models.ProductNRML, Quantity: 65, Lots: 1, LimitPrice: 120},
		{Tag: "P2PEB", Strategy: models.StrategyP2, GroupID: "GRP_PHX_B", CycleID: "CYC_B", PhoenixRound: 0, Underlying: "NIFTY", Exchange: "NFO", Tradingsymbol: peSym, Strike: 25500, OptionType: "PE", Expiry: "2026-12-29", TransactionType: "BUY", OrderType: "LIMIT", Product: models.ProductNRML, Quantity: 65, Lots: 1, LimitPrice: 120},
	}
	budgetedB := eng.filterAndBudgetEntries(context.Background(), sess, snap, cfg, models.StrategyP2, entriesB, now, models.ModeLiveDry)
	if ok := eng.executeBasketWithRollback(context.Background(), sess, snap, cfg, budgetedB, models.ModeLiveDry); ok {
		t.Fatalf("expected partial fill basket to return false after rollback")
	}
	if len(sess.openLegs) != 0 {
		for _, l := range sess.openLegs {
			if l.Status == "OPEN" {
				t.Fatalf("expected filled orphan Leg 1 squared off immediately, got open leg %+v", l)
			}
		}
	}
	if dbCycles, _ := st.ListPhoenixCyclesByMode(models.ModeLiveDry); len(dbCycles) != 0 {
		t.Fatalf("expected CYC_B deleted on partial fill rollback, got %+v", dbCycles)
	}
	evs, _, _ := st.QueryEventsByMode(string(models.ModeLiveDry), 50, 0, "ORDER", "CRITICAL", "Partial multi-leg fill")
	if len(evs) == 0 {
		t.Fatalf("expected CRITICAL event logged for partial multi-leg rollback")
	}
}

func TestV22_HolidayShiftedWeeklyRoll(t *testing.T) {
	// 2026-03-30 (Monday) is the holiday-shifted expiry for Shri Mahavir Jayanti (Tuesday 2026-03-31).
	// Rolling forward MUST land on Tuesday 2026-04-07 (NOT Monday 2026-04-06!).
	mon := time.Date(2026, 3, 30, 10, 0, 0, 0, clock.IST)
	expNext, _ := feed.NextExpiryForUnderlying(mon, "NIFTY", "next", models.ProductNRML, 1)
	expAuto, _ := feed.NextExpiryForUnderlying(mon, "NIFTY", "auto_roll", models.ProductNRML, 1)
	if expNext != "2026-04-07" || expAuto != "2026-04-07" {
		t.Fatalf("expected holiday-shifted roll 2026-03-30 -> 2026-04-07, got next=%s auto_roll=%s", expNext, expAuto)
	}

	// Normal Tuesday 2026-12-08 rolls cleanly to Tuesday 2026-12-15.
	tue := time.Date(2026, 12, 8, 10, 0, 0, 0, clock.IST)
	expNormal, _ := feed.NextExpiryForUnderlying(tue, "NIFTY", "next", models.ProductNRML, 1)
	if expNormal != "2026-12-15" {
		t.Fatalf("expected normal roll 2026-12-08 -> 2026-12-15, got %s", expNormal)
	}
}

func TestV22_UniverseReplayDeterminism(t *testing.T) {
	run := func() (float64, []string) {
		eng, _, st := setupTestEngine(t, false, false, 150000)
		cfg := eng.cfgMgr.Get()
		cfg.ScannerEnabled = true
		cfg.SelectionMode = models.SelectAutoAI
		cfg.MarginCapitalINR = 1500000
		cfg.PhoenixMaxCycleLossINR = 40000
		cfg.MinScannerScore = 60
		_, _ = eng.cfgMgr.Update(cfg)
		_ = eng.SetControl(models.SelectAutoAI, models.StrategyS0, models.ProductMIS)

		symbols := []string{"NIFTY", "RELIANCE", "INFY"}
		if err := eng.StartReplayWithScope(context.Background(), "2026-12-22", "2026-12-22", 0, models.AIModeMock, nil, true, "universe", symbols); err != nil {
			t.Fatalf("StartReplayWithScope failed: %v", err)
		}
		eng.StopLoop()
		if err := eng.RunToCompletion(context.Background()); err != nil {
			t.Fatalf("RunToCompletion failed: %v", err)
		}
		state := eng.State(context.Background(), false)
		trades, _ := st.ListClosedTradesByMode(models.ModeReplay, 100)
		sig := make([]string, 0, len(trades))
		for _, tr := range trades {
			sig = append(sig, string(tr.Strategy)+":"+tr.Symbol+":"+tr.ExitReason)
		}
		return state.MTM, sig
	}

	mtm1, sig1 := run()
	mtm2, sig2 := run()
	if mtm1 != mtm2 || strings.Join(sig1, "|") != strings.Join(sig2, "|") {
		t.Fatalf("Universe Replay not deterministic! run1 mtm=%.2f %v vs run2 mtm=%.2f %v", mtm1, sig1, mtm2, sig2)
	}
}

func TestReportFix_BasketCombinedPnLAndMFEMath(t *testing.T) {
	now := time.Date(2026, 12, 22, 11, 0, 0, 0, clock.IST)
	cfg := config.DefaultSettings()
	snap := &models.MarketSnapshot{Timestamp: now, Underlying: "HDFCBANK", Expiry: "2026-12-29", DTE: 7, TradingDTE: 4, IsStock: true, StepIndex: 10, Quotes: map[string]models.OptionQuote{}}

	// 1. P1 MUST NOT exit on COMBINED_PT_40 at a net loss after Leg 1 hit LEG_SL (-5500).
	// Net credit = 10000 -> 40% target = +4000. Surviving Leg 2 unrealized = +4800, BUT total = -5500 + 4800 = -700!
	p1 := strategy.NewP1Short7D()
	p1Out := p1.Evaluate(strategy.EvalContext{
		Now: now, Snapshot: snap, Settings: cfg, Product: models.ProductNRML,
		OpenLegs: []models.PositionLeg{{
			ID: "p1_leg2", GroupID: "P1G1", Strategy: models.StrategyP1, Product: models.ProductNRML,
			Underlying: "HDFCBANK", Tradingsymbol: "HDFCBANK26DEC1700PE", Side: "SELL", Quantity: 550,
			EntryPrice: 20, CurrentPrice: 11.27, UnrealizedPnL: 4800,
			GroupNetCredit: 10000, GroupRealizedPnL: -5500, Status: "OPEN", Expiry: "2026-12-29",
		}},
	})
	for _, in := range p1Out {
		if in.Reason == "COMBINED_PT_40" {
			t.Fatalf("P1 falsely exited on COMBINED_PT_40 at net loss (-700): %+v", p1Out)
		}
	}
	// Once surviving Leg 2 unrealized reaches +9600, total = -5500 + 9600 = +4100 >= 4000 -> exits cleanly!
	p1Win := p1.Evaluate(strategy.EvalContext{
		Now: now, Snapshot: snap, Settings: cfg, Product: models.ProductNRML,
		OpenLegs: []models.PositionLeg{{
			ID: "p1_leg2", GroupID: "P1G1", Strategy: models.StrategyP1, Product: models.ProductNRML,
			Underlying: "HDFCBANK", Tradingsymbol: "HDFCBANK26DEC1700PE", Side: "SELL", Quantity: 550,
			EntryPrice: 20, CurrentPrice: 2.55, UnrealizedPnL: 9600,
			GroupNetCredit: 10000, GroupRealizedPnL: -5500, Status: "OPEN", Expiry: "2026-12-29",
		}},
	})
	if len(p1Win) != 1 || p1Win[0].Reason != "COMBINED_PT_40" {
		t.Fatalf("expected P1 COMBINED_PT_40 when true net basket P&L >= 40%%, got %+v", p1Win)
	}

	// 2. P2 MFE_LOCK_FLOOR_2PCT MUST use ORIGINAL full entry debit and include Leg 1 realized loss.
	// Original debit = 10000 -> 45% trigger = +4500. Leg 1 lost -2600; surviving Leg 2 has +3200 unrealized -> total = +600 (NOT >= +4500!).
	p2 := strategy.NewP2LongPhoenix8()
	p2NoArm := p2.Evaluate(strategy.EvalContext{
		Now: now, Snapshot: snap, Settings: cfg, Product: models.ProductNRML,
		OpenLegs: []models.PositionLeg{{
			ID: "p2_leg2", GroupID: "P2G1", Strategy: models.StrategyP2, Product: models.ProductNRML,
			Underlying: "HDFCBANK", Tradingsymbol: "HDFCBANK26DEC1700PE", Side: "BUY", Quantity: 550,
			EntryPrice: 9.09, CurrentPrice: 14.91, UnrealizedPnL: 3200,
			GroupInitialDebit: 10000, GroupRealizedPnL: -2600, GroupPeakMTM: 600, MFEActivated: false,
			Status: "OPEN", Expiry: "2026-12-29",
		}},
	})
	for _, in := range p2NoArm {
		if in.Reason == "MFE_LOCK_FLOOR_2PCT" {
			t.Fatalf("P2 falsely triggered MFE_LOCK_FLOOR_2PCT using shrunk half-debit / ignoring Leg 1 loss: %+v", p2NoArm)
		}
	}
	// When MFE WAS genuinely armed (+4800 peak on full debit) and total pulls back to +150 <= +200 (2% of 10000) -> exits!
	p2Fire := p2.Evaluate(strategy.EvalContext{
		Now: now, Snapshot: snap, Settings: cfg, Product: models.ProductNRML,
		OpenLegs: []models.PositionLeg{{
			ID: "p2_leg2", GroupID: "P2G1", Strategy: models.StrategyP2, Product: models.ProductNRML,
			Underlying: "HDFCBANK", Tradingsymbol: "HDFCBANK26DEC1700PE", Side: "BUY", Quantity: 550,
			EntryPrice: 9.09, CurrentPrice: 14.0, UnrealizedPnL: 2750,
			GroupInitialDebit: 10000, GroupRealizedPnL: -2600, GroupPeakMTM: 4800, MFEActivated: true,
			Status: "OPEN", Expiry: "2026-12-29",
		}},
	})
	if len(p2Fire) != 1 || p2Fire[0].Reason != "MFE_LOCK_FLOOR_2PCT" {
		t.Fatalf("expected P2 MFE_LOCK_FLOOR_2PCT when armed and total (+150) <= 2%% of full debit (+200), got %+v", p2Fire)
	}
}

func TestReportFix_PhoenixConcurrencyCheapSpreadAndDedup(t *testing.T) {
	cfg := config.DefaultSettings()

	// 1. Tick-aware spread guard: cheap ₹2.00 option with ₹0.15 spread (7.23% > 2.5%) passes while
	//    strictly enforcing max_ltp_dev_pct (0.00% on SELL at 2.00); dead ₹0.50 option rejected.
	cheapOK := models.OptionQuote{
		Tradingsymbol: "HDFCBANK26OCT740CE", LTP: 2.00,
		BuyDepth:  []models.DepthLevel{{Price: 2.00, Quantity: 2000}},
		SellDepth: []models.DepthLevel{{Price: 2.15, Quantity: 2000}},
	}
	if res := risk.CheckEntryLiquidity(cheapOK, "SELL", 550, true, cfg); !res.Allowed {
		t.Fatalf("expected cheap option (LTP=2.00, spread=0.15 <= 0.25) to pass tick-aware spread guard, got %+v", res)
	}
	deadOpt := models.OptionQuote{
		Tradingsymbol: "HDFCBANK26OCT800CE", LTP: 0.50,
		BuyDepth:  []models.DepthLevel{{Price: 0.45, Quantity: 2000}},
		SellDepth: []models.DepthLevel{{Price: 0.55, Quantity: 2000}},
	}
	if res := risk.CheckEntryLiquidity(deadOpt, "SELL", 550, true, cfg); res.Allowed {
		t.Fatalf("expected dead ₹0.50 option below min_option_ltp ₹1.50 to be rejected, got %+v", res)
	}

	// 2. Phoenix recovery respects max_concurrent_baskets=1 AND deduplicates repeated block events (no per-minute spam!).
	eng, _, st := setupTestEngine(t, false, false, 50000)
	cfg = eng.cfgMgr.Get()
	cfg.MaxConcurrentBaskets = 1
	cfg.MarginCapitalINR = 1500000
	_, _ = eng.cfgMgr.Update(cfg)

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)
	eng.mode = models.ModeReplay
	eng.product = models.ProductNRML
	eng.activeClk = fixedClock{t: now, virtual: true}
	sess := eng.sessLocked()
	// Another basket is already open -> max_concurrent_baskets (1/1) reached!
	sess.openLegs = []models.PositionLeg{{
		ID: "other_open", GroupID: "ICICI_G1", CycleID: "OTHER_CYC", Underlying: "ICICIBANK",
		Tradingsymbol: "ICICIBANK26DEC1200CE", Side: "SELL", Quantity: 700, Status: "OPEN",
	}}
	sess.phoenixCycles["CYC_BLOCK"] = &models.PhoenixCycle{
		CycleID: "CYC_BLOCK", Mode: models.ModeReplay, Strategy: models.StrategyP2,
		Underlying: "LT", OptionType: "BOTH", Status: "WAITING_NEXT_DTE",
		RoundCurrent: 0, RoundMaxPlanned: 4, RoundMaxOriginal: 8, BaseLots: 1,
		LastExpiry: "2026-12-29", CumulativeLoss: 3000, BudgetedMaxLoss: 20000,
	}
	snap := &models.MarketSnapshot{Timestamp: now, Underlying: "NIFTY", Spot: 25500, VIX: 14, Expiry: "2026-12-29", DTE: 7, Quotes: map[string]models.OptionQuote{}}

	// Simulate 30 consecutive 1-minute ticks: recovery stays blocked and logs ONLY 1 deduplicated event!
	for m := 0; m < 30; m++ {
		eng.activeClk = fixedClock{t: now.Add(time.Duration(m) * time.Minute), virtual: true}
		eng.maybeTriggerPhoenixRecovery(context.Background(), snap, cfg)
	}
	if sess.phoenixCycles["CYC_BLOCK"].Status != "WAITING_NEXT_DTE" {
		t.Fatalf("expected Phoenix recovery deferred while max_concurrent_baskets=1 is full")
	}
	evs, _, _ := st.QueryEventsByMode(string(models.ModeReplay), 50, 0, "PHOENIX", "", "max_concurrent_baskets")
	if len(evs) != 1 {
		t.Fatalf("expected exactly 1 deduplicated Phoenix block event across 30 minutes, got %d (%+v)", len(evs), evs)
	}
}

func TestReportFix_NRMLOvernightProfitKillSwitch(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 5000)
	cfg := eng.cfgMgr.Get()
	cfg.MaxDailyLossINR = 5000
	cfg.NRMLMaxDailyLossINR = 15000
	cfg.ScannerEnabled = false
	_, _ = eng.cfgMgr.Update(cfg)

	eng.mode = models.ModeReplay
	eng.product = models.ProductNRML
	sess := eng.sessLocked()
	// Day 1 ended with realized=0, open overnight NRML profit=+60000.
	day1 := time.Date(2026, 12, 21, 15, 0, 0, 0, clock.IST)
	sess.lastEntryDay = "2026-12-21"
	sess.realizedPnL = 0
	sess.unrealizedPnL = 60000
	sess.openLegs = []models.PositionLeg{{
		ID: "nrml_win", GroupID: "NW1", Strategy: models.StrategyP2, Mode: models.ModeReplay,
		Product: models.ProductNRML, Underlying: "NIFTY", Exchange: "NFO",
		Tradingsymbol: "NIFTY26DEC25500CE", Strike: 25500, OptionType: "CE", Expiry: "2026-12-29",
		Side: "BUY", Quantity: 65, Lots: 1, EntryPrice: 100, CurrentPrice: 1023.07,
		UnrealizedPnL: 60000, Status: "OPEN", OpenedAt: day1,
	}}

	// Day 2 pulls back ₹6,000 from +₹60k -> +₹54k: MUST NOT trip the Kill Switch!
	day2 := time.Date(2026, 12, 22, 9, 25, 0, 0, clock.IST)
	eng.activeClk = fixedClock{t: day2, virtual: true}
	snap := &models.MarketSnapshot{
		Timestamp: day2, Underlying: "NIFTY", Spot: 26300, VIX: 14,
		Expiry: "2026-12-29", DTE: 7, TradingDTE: 4, LotSize: 65, StrikeStep: 50,
		Quotes: map[string]models.OptionQuote{
			"NIFTY26DEC25500CE": {
				Tradingsymbol: "NIFTY26DEC25500CE", LTP: 930.77, Bid: 930.77, Ask: 931.0,
				BuyDepth:  []models.DepthLevel{{Price: 930.77, Quantity: 500}},
				SellDepth: []models.DepthLevel{{Price: 931.0, Quantity: 500}},
			},
		},
		Source: "replay", StepIndex: 10,
	}
	eng.activeFeed = &singleSnapFeed{snap: snap}
	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sess.riskGuard.IsTripped() {
		t.Fatalf("expected profitable overnight NRML pullback (+60k -> +54k) NOT to trip Kill Switch!")
	}

	// Real crash below -₹15k from entry cost MUST still trip the NRML Kill Switch!
	snapCrash := *snap
	snapCrash.Timestamp = day2.Add(5 * time.Minute)
	snapCrash.Quotes = map[string]models.OptionQuote{
		"NIFTY26DEC25500CE": {
			Tradingsymbol: "NIFTY26DEC25500CE", LTP: 10.0, Bid: 10.0, Ask: 10.2,
			BuyDepth:  []models.DepthLevel{{Price: 10.0, Quantity: 500}},
			SellDepth: []models.DepthLevel{{Price: 10.2, Quantity: 500}},
		},
	}
	// With EntryPrice=100, Qty=300 -> loss = -27000 <= -15000!
	sess.openLegs[0].Quantity = 300
	eng.activeClk = fixedClock{t: snapCrash.Timestamp, virtual: true}
	eng.activeFeed = &singleSnapFeed{snap: &snapCrash}
	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !sess.riskGuard.IsTripped() {
		t.Fatalf("expected real NRML loss (-27000 <= -15000) to trip Kill Switch!")
	}
}

func TestReportFix_OpeningNoiseGuard0920IST(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 50000)
	cfg := eng.cfgMgr.Get()
	cfg.EntryStartHHMM = "09:20"
	cfg.ScannerEnabled = false
	cfg.MarginCapitalINR = 1500000
	_, _ = eng.cfgMgr.Update(cfg)

	eng.mode = models.ModeReplay
	eng.selectionMode = models.SelectManual
	eng.manualStrategy = models.StrategyP1
	eng.product = models.ProductNRML

	// 09:16 IST -> blocked (no entry, no Phoenix recovery).
	early := time.Date(2026, 12, 22, 9, 16, 0, 0, clock.IST)
	eng.activeClk = fixedClock{t: early, virtual: true}
	chainEarly := feed.BuildOptionChain(early, "NIFTY", 25500, 14, "2026-12-29", 7, 0.05)
	snapEarly := &models.MarketSnapshot{
		Timestamp: early, Underlying: "NIFTY", Spot: 25500, VIX: 14,
		Expiry: "2026-12-29", DTE: 7, TradingDTE: 4, LotSize: 65, StrikeStep: 50,
		Quotes: chainEarly, Source: "replay", StepIndex: 5,
	}
	eng.activeFeed = &singleSnapFeed{snap: snapEarly}
	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	sess := eng.sessLocked()
	if len(sess.openLegs) != 0 {
		t.Fatalf("expected zero entries before 09:20 IST, got %d open legs", len(sess.openLegs))
	}

	// 09:20 IST -> allowed!
	openTime := time.Date(2026, 12, 22, 9, 20, 0, 0, clock.IST)
	eng.activeClk = fixedClock{t: openTime, virtual: true}
	chainOpen := feed.BuildOptionChain(openTime, "NIFTY", 25500, 14, "2026-12-29", 7, 0.05)
	snapOpen := &models.MarketSnapshot{
		Timestamp: openTime, Underlying: "NIFTY", Spot: 25500, VIX: 14,
		Expiry: "2026-12-29", DTE: 7, TradingDTE: 4, LotSize: 65, StrikeStep: 50,
		Quotes: chainOpen, Source: "replay", StepIndex: 6,
	}
	eng.activeFeed = &singleSnapFeed{snap: snapOpen}
	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sess.openLegs) == 0 {
		t.Fatalf("expected entry allowed at 09:20 IST")
	}
}

func TestV23_PhoenixMinTriggerBreakevenAndCooldown(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 50000)
	cfg := eng.cfgMgr.Get()
	cfg.PhoenixMinTriggerLossINR = 500
	cfg.ReentryCooldownMin = 15
	cfg.MarginCapitalINR = 1500000
	_, _ = eng.cfgMgr.Update(cfg)

	now := time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)
	eng.mode = models.ModeReplay
	eng.product = models.ProductNRML
	eng.activeClk = fixedClock{t: now, virtual: true}

	sess := eng.sessLocked()
	// Near-breakeven Round-0 exit (-₹28.47 < ₹500) -> CLOSED_BREAKEVEN, NO R1 recovery!
	sess.phoenixCycles["CYC_BE"] = &models.PhoenixCycle{
		CycleID: "CYC_BE", Mode: models.ModeReplay, Strategy: models.StrategyP2,
		Underlying: "RELIANCE", OptionType: "BOTH", Status: "BASE_OPEN",
		RoundCurrent: 0, RoundMaxPlanned: 4, RoundMaxOriginal: 8, BaseLots: 1,
		LastExpiry: "2026-12-29", CumulativeLoss: 0, BudgetedMaxLoss: 20000,
	}
	sess.openLegs = []models.PositionLeg{{
		ID: "be_leg", GroupID: "BE_G1", CycleID: "CYC_BE", PhoenixRound: 0,
		Strategy: models.StrategyP2, Mode: models.ModeReplay, Product: models.ProductNRML,
		Underlying: "RELIANCE", Exchange: "NFO", Tradingsymbol: "RELIANCE26DEC1300CE",
		Strike: 1300, OptionType: "CE", Expiry: "2026-12-29", Side: "BUY",
		Quantity: 500, Lots: 1, EntryPrice: 10.0, CurrentPrice: 10.05, ChargesPaid: 25.0,
		Status: "OPEN", OpenedAt: now.Add(-time.Hour),
	}}
	// Exit at 10.05 -> gross = +25, total charges ~53.47 -> net ≈ -₹28.47 (< ₹500 trigger).
	eng.finalizeFilledOrder(context.Background(), now, models.ModeReplay, true, 1, cfg, models.OrderIntent{
		Tag: "XBE", Strategy: models.StrategyP2, GroupID: "BE_G1", CycleID: "CYC_BE", PhoenixRound: 0,
		Underlying: "RELIANCE", Exchange: "NFO", Tradingsymbol: "RELIANCE26DEC1300CE",
		Strike: 1300, OptionType: "CE", Expiry: "2026-12-29", TransactionType: "SELL",
		OrderType: "LIMIT", Product: models.ProductNRML, Quantity: 500, Lots: 1,
		LimitPrice: 10.05, IsExit: true, Reason: "MFE_LOCK_FLOOR_2PCT",
	}, 10.05, "", "", "", 0, true)

	if got := sess.phoenixCycles["CYC_BE"].Status; got != "CLOSED_BREAKEVEN" {
		t.Fatalf("expected near-breakeven Round-0 exit (< ₹500) to mark CLOSED_BREAKEVEN, got %s", got)
	}

	// Genuine loss >= ₹500 enters WAITING_NEXT_DTE, but respects reentry_cooldown_min (15m)!
	sess.phoenixCycles["CYC_LOSS"] = &models.PhoenixCycle{
		CycleID: "CYC_LOSS", Mode: models.ModeReplay, Strategy: models.StrategyP2,
		Underlying: "NIFTY", OptionType: "BOTH", Status: "WAITING_NEXT_DTE",
		RoundCurrent: 0, RoundMaxPlanned: 4, RoundMaxOriginal: 8, BaseLots: 1,
		LastExpiry: "2026-12-29", CumulativeLoss: 3000, BudgetedMaxLoss: 20000,
	}
	sess.lastExitTime = now
	snap := &models.MarketSnapshot{
		Timestamp: now.Add(5 * time.Minute), Underlying: "NIFTY", Spot: 25500, VIX: 14,
		Expiry: "2026-12-29", DTE: 7, TradingDTE: 4, LotSize: 65, StrikeStep: 50,
		Quotes: feed.BuildOptionChain(now.Add(5*time.Minute), "NIFTY", 25500, 14, "2026-12-29", 7, 0.05),
	}
	eng.activeClk = fixedClock{t: snap.Timestamp, virtual: true}
	eng.maybeTriggerPhoenixRecovery(context.Background(), snap, cfg)
	if len(sess.openLegs) != 0 {
		t.Fatalf("expected Phoenix R1 blocked during 15m reentry_cooldown_min, got %+v", sess.openLegs)
	}
	ords, _ := st.ListOrdersByMode(models.ModeReplay, 20)
	for _, o := range ords {
		if strings.Contains(o.Reason, "PHOENIX_R1") {
			t.Fatalf("unexpected Phoenix R1 order during cooldown: %+v", o)
		}
	}
}

func TestV23_UnifiedMarginScannerAndEngineMatch(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)
	cfg := config.DefaultSettings()
	cfg.MinScannerScore = 50
	cfg.EnabledStrategies = map[string]bool{"P1": true, "P2": false, "P3": false, "P4": false, "P5": false, "S0": true, "S1": false, "S2": false, "S3": false}

	// Compare Scanner RankStage2 RequiredMarginINR vs engine estimateRequiredMargin for BOTH NIFTY (index) & RELIANCE (stock).
	nChain := feed.BuildOptionChain(now, "NIFTY", 25500, 14, "2026-12-29", 7, 0.05)
	nCE := nChain[feed.FormatZerodhaNFOSymbol("NIFTY", "2026-12-29", 25500, "CE")]
	nPE := nChain[feed.FormatZerodhaNFOSymbol("NIFTY", "2026-12-29", 25500, "PE")]
	rChain := feed.BuildOptionChain(now, "RELIANCE", 1300, 14, "2026-12-29", 7, 0.05)
	rCE := rChain[feed.FormatZerodhaNFOSymbol("RELIANCE", "2026-12-29", 1300, "CE")]
	rPE := rChain[feed.FormatZerodhaNFOSymbol("RELIANCE", "2026-12-29", 1300, "PE")]

	cands := scanner.RankStage2(now, []scanner.Stage2Input{
		{Metrics: scanner.SpotMetrics{Info: models.InstrumentInfo{Symbol: "NIFTY", Category: "INDEX", DefaultLotSize: 65}, Spot: 25500, VIX: 14, Expiry: "2026-12-29", DTE: 7, TradingDTE: 4}, CE: &nCE, PE: &nPE},
		{Metrics: scanner.SpotMetrics{Info: models.InstrumentInfo{Symbol: "RELIANCE", Category: "STOCK", DefaultLotSize: 500}, Spot: 1300, VIX: 14, Expiry: "2026-12-29", DTE: 7, TradingDTE: 4}, CE: &rCE, PE: &rPE},
	}, cfg, models.RegimeRangeBound, 500000)

	for _, c := range cands {
		isStock := c.Category == "STOCK"
		lot := 65
		if isStock {
			lot = 500
		}
		engReq := estimateRequiredMargin(c.Strategy, []models.OrderIntent{{Quantity: lot * cfg.BaseLots, Lots: cfg.BaseLots}}, &models.MarketSnapshot{Spot: c.Spot, IsStock: isStock})
		if c.RequiredMarginINR != engReq {
			t.Fatalf("margin mismatch for %s %s: scanner=%.2f vs engine=%.2f", c.Underlying, c.Strategy, c.RequiredMarginINR, engReq)
		}
	}
}

func TestV23_P5DefaultSLAndMaxSingleDebitCap(t *testing.T) {
	cfg := config.DefaultSettings()
	if cfg.P5CombSLPct != 0.0 {
		t.Fatalf("expected default P5CombSLPct=0.0 (CFG_120251 parity), got %.1f", cfg.P5CombSLPct)
	}
	if cfg.MaxSingleDebitPct != 20.0 {
		t.Fatalf("expected default MaxSingleDebitPct=20.0, got %.1f", cfg.MaxSingleDebitPct)
	}

	// Verify configurable 35% catastrophe SL triggers cleanly on -36% loss.
	cfgSL := cfg
	cfgSL.P5CombSLPct = 35.0
	now := time.Date(2026, 12, 5, 11, 0, 0, 0, clock.IST)
	snap := &models.MarketSnapshot{Timestamp: now, Underlying: "BANKNIFTY", Expiry: "2026-12-29", DTE: 24, StepIndex: 10, Quotes: map[string]models.OptionQuote{}}
	ex := strategy.NewP5CFG120251().Evaluate(strategy.EvalContext{
		Now: now, Snapshot: snap, Settings: cfgSL, Product: models.ProductNRML,
		OpenLegs: []models.PositionLeg{
			{ID: "c", GroupID: "G", Strategy: models.StrategyP5, Side: "BUY", Quantity: 30, EntryPrice: 1000, CurrentPrice: 640, UnrealizedPnL: -10800, Status: "OPEN", Expiry: "2026-12-29"},
			{ID: "p", GroupID: "G", Strategy: models.StrategyP5, Side: "BUY", Quantity: 30, EntryPrice: 1000, CurrentPrice: 640, UnrealizedPnL: -10800, Status: "OPEN", Expiry: "2026-12-29"},
		},
	})
	if len(ex) != 2 || ex[0].Reason != "P5_COMB_SL_35" {
		t.Fatalf("expected P5 35%% SL -> P5_COMB_SL_35, got %+v", ex)
	}

	// Verify max_single_debit_pct (20% of ₹2,00,000 = ₹40,000) blocks ₹68,000 BANKNIFTY P5 basket.
	ok, reason := risk.CheckMaxSingleDebit(models.StrategyP5, 68000, 200000, cfg.MaxSingleDebitPct)
	if ok || !strings.Contains(reason, "68,000") || !strings.Contains(reason, "20%") || !strings.Contains(reason, "2,00,000") {
		t.Fatalf("expected exact debit cap rejection message, got ok=%v reason=%q", ok, reason)
	}
}

func TestV23_TightenedDTEWindowsBlockLateWeekStocks(t *testing.T) {
	cfg := config.DefaultSettings()
	// Wed 2026-12-23 -> Tue 2026-12-29 (excluding Christmas Dec 25) = E-3 trading days!
	e3 := time.Date(2026, 12, 23, 10, 0, 0, 0, clock.IST)
	stockChain := feed.BuildOptionChain(e3, "RELIANCE", 1300, 14, "2026-12-29", 6, 0.05)
	snapE3 := &models.MarketSnapshot{
		Timestamp: e3, Underlying: "RELIANCE", Spot: 1300, VIX: 14, Expiry: "2026-12-29",
		DTE: 6, TradingDTE: 3, LotSize: 500, StrikeStep: 20, IsStock: true, Quotes: stockChain, StepIndex: 5,
	}
	if got := strategy.NewP1Short7D().Evaluate(strategy.EvalContext{Now: e3, Snapshot: snapE3, Settings: cfg, Product: models.ProductNRML, AllowNewEntries: true, RiskMultiplier: 1.0}); len(got) != 0 {
		t.Fatalf("expected P1 to block late-week E-3 stock entry, got %+v", got)
	}
	if got := strategy.NewP4CEShort7DPhoenix4().Evaluate(strategy.EvalContext{Now: e3, Snapshot: snapE3, Settings: cfg, Product: models.ProductNRML, AllowNewEntries: true, RiskMultiplier: 1.0}); len(got) != 0 {
		t.Fatalf("expected P4 to block late-week E-3 stock entry, got %+v", got)
	}

	// P3 and P4 exact 7-DTE parity rule (all symbols).
	if risk.InEntryDTEWindow(models.StrategyP3, true, 5, "RELIANCE") || !risk.InEntryDTEWindow(models.StrategyP3, true, 7, "RELIANCE") {
		t.Fatalf("expected stock P3 window strictly == 7")
	}
	if risk.InEntryDTEWindow(models.StrategyP4, true, 5, "RELIANCE") || !risk.InEntryDTEWindow(models.StrategyP4, true, 7, "RELIANCE") {
		t.Fatalf("expected stock P4 window strictly == 7")
	}
	// P1 exact 7-DTE parity rule (all symbols).
	if !risk.InEntryDTEWindow(models.StrategyP1, false, 7, "NIFTY") || risk.InEntryDTEWindow(models.StrategyP1, false, 6, "NIFTY") {
		t.Fatalf("expected P1 exact 7-DTE window for NIFTY")
	}
	if !risk.InEntryDTEWindow(models.StrategyP1, false, 7, "BANKNIFTY") || risk.InEntryDTEWindow(models.StrategyP1, false, 5, "BANKNIFTY") {
		t.Fatalf("expected P1 exact 7-DTE window for BANKNIFTY")
	}
	if !risk.InEntryDTEWindow(models.StrategyP1, true, 7, "RELIANCE") || risk.InEntryDTEWindow(models.StrategyP1, true, 6, "RELIANCE") {
		t.Fatalf("expected P1 exact 7-DTE window for stocks")
	}
}

func TestV24_GTTReconciliationGapChaseAndCompleteSync(t *testing.T) {
	// Case 1: Gap-through unfilled OPEN exit order -> chases existing order_id via orders modify, ZERO PlaceOrder calls.
	eng, paths, st := setupTestEngine(t, true, true, 50000)
	logFile := filepath.Join(paths.DataDir, "kite_calls.log")
	fakeKite := filepath.Join(paths.DataDir, "fake_gtt_chase.sh")
	script := `#!/bin/sh
echo "$*" >> "` + logFile + `"
cmd="$*"
case "$cmd" in
  *"orders list"*)
    echo '[{"order_id":"ORDGAP1","tradingsymbol":"NIFTY26DEC25500CE","transaction_type":"BUY","status":"OPEN","filled_quantity":0,"pending_quantity":65,"average_price":0}]'
    exit 0
    ;;
  *"gtt list"*)
    echo '[{"id":"GTT101","status":"triggered","condition":{"tradingsymbol":"NIFTY26DEC25500CE"},"orders":[{"tradingsymbol":"NIFTY26DEC25500CE","result":{"order_result":{"order_id":"ORDGAP1"}}}]}]'
    exit 0
    ;;
  *"orders get"*"ORDGAP1"*)
    n=$(grep -c "orders modify" "` + logFile + `" 2>/dev/null || echo 0)
    if [ "$n" -ge 1 ]; then
      echo '{"order_id":"ORDGAP1","status":"COMPLETE","filled_quantity":65,"pending_quantity":0,"average_price":185.50}'
    else
      echo '{"order_id":"ORDGAP1","status":"OPEN","filled_quantity":0,"pending_quantity":65,"average_price":0}'
    fi
    exit 0
    ;;
  *"orders modify"*)
    echo '{"order_id":"ORDGAP1","status":"OK"}'
    exit 0
    ;;
  *"market quote"*)
    echo '{"NFO:NIFTY26DEC25500CE":{"last_price":184.0,"depth":{"buy":[{"price":183.5,"quantity":1000}],"sell":[{"price":184.5,"quantity":1000}]}}}'
    exit 0
    ;;
  *)
    echo '{}'
    exit 0
    ;;
esac
`
	if err := os.WriteFile(fakeKite, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	eng.kiteClient = kite.NewClient(fakeKite, paths.KiteConfig, true, func() bool { return true })
	eng.mode = models.ModeLiveDry
	now := time.Date(2026, 12, 18, 9, 25, 0, 0, clock.IST)
	eng.activeClk = fixedClock{t: now, virtual: true}

	leg1 := models.PositionLeg{
		ID: "leg-gap-1", GroupID: "GRP1", Strategy: models.StrategyP1, Mode: models.ModeLiveDry,
		Product: models.ProductNRML, Underlying: "NIFTY", Exchange: "NFO",
		Tradingsymbol: "NIFTY26DEC25500CE", Strike: 25500, OptionType: "CE", Expiry: "2026-12-29",
		Side: "SELL", Quantity: 65, Lots: 1, EntryPrice: 120, CurrentPrice: 184,
		StopLossPrice: 180, GTTTriggerPrice: 180, GTTTriggerID: "GTT101",
		OpenedAt: now.AddDate(0, 0, -1), Status: "OPEN",
	}
	sess := eng.sessLocked()
	sess.openLegs = []models.PositionLeg{leg1}
	_ = st.UpsertPosition(leg1)

	eng.reconcileBrokerGTTs(context.Background())

	rawCalls, _ := os.ReadFile(logFile)
	calls := string(rawCalls)
	if !strings.Contains(calls, "orders modify --order-id ORDGAP1") {
		t.Fatalf("expected ModifyOrder chase on existing ORDGAP1, got calls:\n%s", calls)
	}
	if strings.Contains(calls, "orders place") {
		t.Fatalf("MUST NOT issue duplicate orders place during gap chase, got calls:\n%s", calls)
	}
	if len(sess.openLegs) != 0 {
		t.Fatalf("expected leg closed after chase filled COMPLETE, got %+v", sess.openLegs)
	}

	// Case 2: Broker orders list already shows COMPLETE -> sync AveragePrice fill into SQLite as GTT_SL_FILLED + update Phoenix cycle.
	logFile2 := filepath.Join(paths.DataDir, "kite_calls2.log")
	fakeKite2 := filepath.Join(paths.DataDir, "fake_gtt_done.sh")
	script2 := `#!/bin/sh
echo "$*" >> "` + logFile2 + `"
case "$*" in
  *"orders list"*)
    echo '[{"order_id":"ORDDONE2","tradingsymbol":"NIFTY26DEC25500PE","transaction_type":"SELL","status":"COMPLETE","filled_quantity":65,"pending_quantity":0,"average_price":40.00}]'
    exit 0
    ;;
  *"gtt list"*)
    echo '[{"id":"GTT202","status":"triggered","condition":{"tradingsymbol":"NIFTY26DEC25500PE"},"orders":[{"tradingsymbol":"NIFTY26DEC25500PE","result":{"order_result":{"order_id":"ORDDONE2"}}}]}]'
    exit 0
    ;;
  *)
    echo '{}'
    exit 0
    ;;
esac
`
	if err := os.WriteFile(fakeKite2, []byte(script2), 0o755); err != nil {
		t.Fatal(err)
	}
	eng.kiteClient = kite.NewClient(fakeKite2, paths.KiteConfig, false, func() bool { return false })
	cyc := &models.PhoenixCycle{
		CycleID: "CYC-TEST-2", Strategy: models.StrategyP3, Underlying: "NIFTY",
		Status: "BASE_OPEN", RoundCurrent: 0, RoundMaxPlanned: 4, BaseLots: 1, LastExpiry: "2026-12-29",
	}
	sess.phoenixCycles[cyc.CycleID] = cyc
	_ = st.UpsertPhoenixCycle(*cyc)
	leg2 := models.PositionLeg{
		ID: "leg-done-2", GroupID: "GRP2", Strategy: models.StrategyP3, Mode: models.ModeLiveDry,
		Product: models.ProductNRML, Underlying: "NIFTY", Exchange: "NFO",
		Tradingsymbol: "NIFTY26DEC25500PE", Strike: 25500, OptionType: "PE", Expiry: "2026-12-29",
		Side: "BUY", Quantity: 65, Lots: 1, EntryPrice: 100, CurrentPrice: 42,
		StopLossPrice: 60, GTTTriggerPrice: 60, GTTTriggerID: "GTT202", CycleID: cyc.CycleID,
		OpenedAt: now.AddDate(0, 0, -1), Status: "OPEN",
	}
	sess.openLegs = []models.PositionLeg{leg2}
	_ = st.UpsertPosition(leg2)

	eng.reconcileBrokerGTTs(context.Background())

	if len(sess.openLegs) != 0 {
		t.Fatalf("expected leg2 closed via GTT COMPLETE sync, got %+v", sess.openLegs)
	}
	trades, _ := st.ListClosedTradesByMode(models.ModeLiveDry, 10)
	foundDone := false
	for _, tr := range trades {
		if tr.Symbol == "NIFTY26DEC25500PE" && tr.ExitReason == "GTT_SL_FILLED" && tr.ExitPrice == 40.00 {
			foundDone = true
		}
	}
	if !foundDone {
		t.Fatalf("expected closed trade GTT_SL_FILLED @ 40.00 in SQLite, got %+v", trades)
	}
	if sess.phoenixCycles[cyc.CycleID].Status != "WAITING_NEXT_DTE" || sess.phoenixCycles[cyc.CycleID].CumulativeLoss <= 0 {
		t.Fatalf("expected Phoenix cycle transitioned to WAITING_NEXT_DTE with loss, got %+v", sess.phoenixCycles[cyc.CycleID])
	}
}

func TestV24_NonCompoundedMarginCap(t *testing.T) {
	eng, _, _ := setupTestEngine(t, false, false, 45000)
	cfg := eng.cfgMgr.Get()
	cfg.MarginCapitalINR = 1250000
	cfg.CompoundProfitsForMargin = false
	sess := eng.sessLocked()
	sess.openLegs = nil
	sess.realizedPnL = 300000
	sess.unrealizedPnL = 0

	if avail := eng.availableFundsLocked(sess, cfg); avail != 1250000 {
		t.Fatalf("expected non-compounded available funds capped at ₹12,50,000 (+₹3L profit ignored), got %.2f", avail)
	}
	sess.realizedPnL = -50000
	if avail := eng.availableFundsLocked(sess, cfg); avail != 1200000 {
		t.Fatalf("expected drawdown to reduce non-compounded available funds to ₹12,00,000, got %.2f", avail)
	}
	cfg.CompoundProfitsForMargin = true
	sess.realizedPnL = 300000
	if avail := eng.availableFundsLocked(sess, cfg); avail != 1550000 {
		t.Fatalf("expected compounding mode to expose ₹15,50,000, got %.2f", avail)
	}
}

func TestPhase1_BhavcopyGTTSLPreservedAndZeroGhostScanner(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 100000)
	cfg := eng.cfgMgr.Get()
	cfg.SlippagePts = 0.50
	cfg.DefaultProduct = models.ProductNRML
	cfg.ScannerEnabled = true
	cfg.MarginCapitalINR = 1250000
	cfg.NRMLMaxDailyLossINR = 45000
	cfg.EnabledStrategies = map[string]bool{
		"P1": true, "P2": true, "P3": true, "P4": true, "P5": true,
		"S0": true, "S1": false, "S2": false, "S3": false,
	}
	_, _ = eng.cfgMgr.Update(cfg)

	now := time.Date(2026, 12, 18, 15, 5, 0, 0, clock.IST)
	eng.mode = models.ModeReplay
	eng.product = models.ProductNRML
	eng.activeClk = fixedClock{t: now, virtual: true}

	// 1. Standing GTT SL cap MUST be preserved (NOT overwritten by Close + ₹0.50)!
	// Short leg SL=32.25; intraday High=40, Close=35.20 -> GTT fill = 32.25 + 0.50 = 32.75 (NOT 35.70!).
	leg1 := models.PositionLeg{
		ID: "gtt_leg_1", GroupID: "GTTGRP1", Strategy: models.StrategyP1, Mode: models.ModeReplay,
		Product: models.ProductNRML, Underlying: "ICICIBANK", Exchange: "NFO",
		Tradingsymbol: "ICICIBANK26DEC1660PE", Strike: 1660, OptionType: "PE", Expiry: "2026-12-29",
		Side: "SELL", Quantity: 700, Lots: 1, EntryPrice: 18.95, CurrentPrice: 35.20,
		StopLossPrice: 32.25, OpenedAt: now.AddDate(0, 0, -1), Status: "OPEN",
	}
	sess := eng.sessLocked()
	sess.openLegs = []models.PositionLeg{leg1}
	_ = st.UpsertPosition(leg1)
	bhavSnap := &models.MarketSnapshot{
		Timestamp: now, Underlying: "ICICIBANK", Spot: 1660, VIX: 13.8, Expiry: "2026-12-29",
		DTE: 11, TradingDTE: 6, LotSize: 700, StrikeStep: 20, IsStock: true, Source: "bhavcopy",
		DataQuality: "NSE_BHAVCOPY_EOD",
		Quotes: map[string]models.OptionQuote{
			"ICICIBANK26DEC1660PE": {
				Tradingsymbol: "ICICIBANK26DEC1660PE", LTP: 35.20, Open: 20.0, High: 40.0, Low: 19.0,
				Bid: 35.20, Ask: 35.20, BuyDepth: []models.DepthLevel{{Price: 35.20, Quantity: 2000}},
				SellDepth: []models.DepthLevel{{Price: 35.20, Quantity: 2000}},
			},
		},
	}
	ok := eng.executeSmartExit(context.Background(), bhavSnap, cfg, models.OrderIntent{
		Tag: "XGTT1", Strategy: models.StrategyP1, GroupID: "GTTGRP1", Underlying: "ICICIBANK",
		Exchange: "NFO", Tradingsymbol: "ICICIBANK26DEC1660PE", Strike: 1660, OptionType: "PE",
		Expiry: "2026-12-29", TransactionType: "BUY", OrderType: "LIMIT", Product: models.ProductNRML,
		Quantity: 700, Lots: 1, LimitPrice: 32.25, Reason: "LEG_SL", IsExit: true,
	})
	if !ok {
		t.Fatalf("expected Bhavcopy LEG_SL exit succeeded")
	}
	trades, _ := st.ListClosedTradesByMode(models.ModeReplay, 10)
	if len(trades) != 1 || trades[0].ExitPrice != 32.75 {
		t.Fatalf("expected standing GTT fill 32.75 (SL 32.25 + slip 0.50), got %+v", trades)
	}

	// Open-gap case: Open=38.0 >= SL 32.25 -> EvalStandingGTTStopLoss returns 38.0 -> fill = 38.50!
	leg2 := leg1
	leg2.ID = "gtt_leg_2"
	leg2.GroupID = "GTTGRP2"
	sess.openLegs = []models.PositionLeg{leg2}
	_ = st.UpsertPosition(leg2)
	eng.executeSmartExit(context.Background(), bhavSnap, cfg, models.OrderIntent{
		Tag: "XGTT2", Strategy: models.StrategyP1, GroupID: "GTTGRP2", Underlying: "ICICIBANK",
		Exchange: "NFO", Tradingsymbol: "ICICIBANK26DEC1660PE", Strike: 1660, OptionType: "PE",
		Expiry: "2026-12-29", TransactionType: "BUY", OrderType: "LIMIT", Product: models.ProductNRML,
		Quantity: 700, Lots: 1, LimitPrice: 38.00, Reason: "LEG_SL", IsExit: true,
	})
	trades, _ = st.ListClosedTradesByMode(models.ModeReplay, 10)
	foundGap := false
	for _, tr := range trades {
		if tr.GroupID == "GTTGRP2" && tr.ExitPrice == 38.50 {
			foundGap = true
		}
	}
	if !foundGap {
		t.Fatalf("expected Open-gap GTT fill 38.50 (Open 38.00 + slip 0.50), got %+v", trades)
	}

	// 2. RunScanner on UniverseBhavcopyReplayFeed MUST produce ZERO ghost ADANIENT/ADANIPORTS candidates!
	ds := &feed.BhavcopyDataset{
		Dates: []string{"2026-12-17"},
		ByDaySym: map[string]map[string]*feed.BhavcopySymbolDay{
			"2026-12-17": {
				"NIFTY": {
					Date: "2026-12-17", Symbol: "NIFTY", Underlying: 25500, LotSize: 65, Expiries: []string{"2026-12-29"},
					ByExpiry: map[string][]feed.BhavcopyOptionBar{
						"2026-12-29": {
							{Date: "2026-12-17", Symbol: "NIFTY", Expiry: "2026-12-29", Strike: 25500, OptionType: "CE", Tradingsym: "NIFTY26DEC25500CE", Open: 150, High: 160, Low: 140, Close: 155, Underlying: 25500, LotSize: 65, Volume: 1000},
							{Date: "2026-12-17", Symbol: "NIFTY", Expiry: "2026-12-29", Strike: 25500, OptionType: "PE", Tradingsym: "NIFTY26DEC25500PE", Open: 145, High: 155, Low: 135, Close: 150, Underlying: 25500, LotSize: 65, Volume: 1000},
						},
					},
				},
			},
		},
	}
	uf := feed.NewUniverseBhavcopyReplayFeed(clock.NewVirtualClock(now), ds, "NIFTY", []string{"NIFTY"})
	s0, _, _ := uf.Next(context.Background())
	eng.mu.Lock()
	eng.activeFeed = uf
	sess.lastSnapshot = s0
	eng.activeClk = fixedClock{t: s0.Timestamp, virtual: true}
	eng.mu.Unlock()

	cands := eng.RunScanner(context.Background())
	if len(cands) == 0 {
		t.Fatalf("expected NIFTY scanner candidates from loaded Bhavcopy feed")
	}
	for _, c := range cands {
		if c.Underlying != "NIFTY" {
			t.Fatalf("expected ZERO ghost candidates outside loaded symbol set [NIFTY], found %s %s", c.Underlying, c.Strategy)
		}
	}
}
