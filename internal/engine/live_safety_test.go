package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
	"kite-edge/internal/strategy"
)

var kiteTagRe = regexp.MustCompile(`^[A-Z0-9]{1,20}$`)

func TestOrderTagsAreScopedAndRetrySafe(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 500000)
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, clock.IST)
	intent := func(und, group string) models.OrderIntent {
		return models.OrderIntent{Strategy: models.StrategyP1, GroupID: group, Underlying: und,
			Tradingsymbol: und + "26DEC1660PE", OptionType: "PE", TransactionType: "SELL", Exchange: "NFO", Quantity: 75, Lots: 1}
	}
	a := intent("HDFCBANK", "g1")
	b := intent("BANKNIFTY", "g2")
	exitA := a
	exitA.IsExit, exitA.TransactionType = true, "BUY"

	tags := []string{eng.orderTag(a, now), eng.orderTag(b, now), eng.orderTag(exitA, now)}
	seen := map[string]bool{}
	for _, tag := range tags {
		if !kiteTagRe.MatchString(tag) || kite.SanitizeTag(tag) != tag || seen[tag] {
			t.Fatalf("bad or colliding tag %q in %v", tag, tags)
		}
		seen[tag] = true
	}

	// Real clock, so the guard also checks SQLite as it does in live trading.
	guard := risk.NewGuard(clock.NewRealClock(), st, filepath.Join(t.TempDir(), "kill.lock"), 500000)
	a.Tag = tags[0]
	eng.recordRejectedOrder(now, models.ModeLiveDry, false, 0, a, "rejected", "", true)
	if err := guard.ValidateIntent(a, eng.cfgMgr.Get(), nil); err == nil {
		t.Fatal("expected the rejected tag itself to stay blocked")
	}
	a.Tag = eng.orderTag(a, now)
	if a.Tag == tags[0] {
		t.Fatalf("retry reused rejected tag %q", a.Tag)
	}
	if err := guard.ValidateIntent(a, eng.cfgMgr.Get(), nil); err != nil {
		t.Fatalf("retry blocked: %v", err)
	}
}

func TestSameDayExitsOnTwoSymbolsDoNotCollide(t *testing.T) {
	eng, _, st := setupTestEngine(t, false, false, 500000)
	eng.prepareVirtualSession(models.ModeReplay, models.AIModeMock, "", 1, true)
	for _, und := range []string{"HDFCBANK", "ICICIBANK"} {
		leg := *bhavTestLeg(und, und+"26DEC1660PE", "2026-12-29")
		leg.ID, leg.GroupID = "leg-"+und, "grp-"+und
		eng.sessLocked().openLegs = append(eng.sessLocked().openLegs, leg)
		if err := st.UpsertPosition(leg); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	legs := append([]models.PositionLeg(nil), eng.sessLocked().openLegs...)
	eng.squareOffLegs(context.Background(), nil, legs, "TEST")
	if n := len(eng.sessLocked().openLegs); n != 0 {
		t.Fatalf("%d leg(s) still open after square-off", n)
	}
}

func TestEntryGroupAndCycleIDsIncludeUnderlying(t *testing.T) {
	intents := []models.OrderIntent{}
	for _, und := range []string{"HDFCBANK", "ICICIBANK"} {
		cyc := models.PhoenixCycle{CycleID: "CYC-P4-2026-11-02-0", Underlying: und, Strategy: models.StrategyP4,
			CumulativeLoss: 5000, RoundMaxPlanned: 4, BaseLots: 1, LastExpiry: "2026-11-24"}
		eng := bhavTestEngine(t, 0.5, bhavTestDataset("2026-12-18", 20, 21), []string{"ICICIBANK"}, nil)
		snap, _, err := eng.activeFeed.Next(context.Background())
		if err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		snap.Underlying = und
		intents = append(intents, strategy.BuildPhoenixRecoveryIntents(cyc, snap, eng.cfgMgr.Get(), models.ProductNRML, 700)...)
	}
	if len(intents) != 2 || intents[0].GroupID == intents[1].GroupID || !strings.Contains(intents[0].GroupID, "HDFCBANK") {
		t.Fatalf("group IDs not symbol scoped: %+v", intents)
	}
	// Rows written before this change keep their old cycle ID and stay linked to their recovery.
	if intents[0].CycleID != "CYC-P4-2026-11-02-0" {
		t.Fatalf("existing cycle ID rewritten to %q", intents[0].CycleID)
	}
}

func TestExitsDoNotConsumeDailyOrderCap(t *testing.T) {
	_, _, st := setupTestEngine(t, false, false, 500000)
	guard := risk.NewGuard(clock.NewRealClock(), st, filepath.Join(t.TempDir(), "kill.lock"), 500000)
	guard.RecordAcceptedOrder("E1", false)
	guard.RecordAcceptedOrder("X1", true)
	guard.RecordAcceptedOrder("X2", true)
	if got := guard.DailyOrderCount(); got != 1 {
		t.Fatalf("daily order count = %d, want 1", got)
	}
}

func recoveryCycle(id string, strat models.StrategyID, loss float64, baseLots, day int) *models.PhoenixCycle {
	return &models.PhoenixCycle{
		CycleID: id, Underlying: "ICICIBANK", Strategy: strat, Status: "WAITING_NEXT_DTE",
		RoundCurrent: 1, RoundMaxPlanned: 4, CumulativeLoss: loss, BaseLots: baseLots,
		LastExpiry: "2026-11-24", CreatedAt: time.Date(2026, 11, day, 15, 5, 0, 0, clock.IST),
	}
}

func triggerRecovery(t *testing.T, eng *Engine, cycles ...*models.PhoenixCycle) *models.MarketSnapshot {
	t.Helper()
	sess := eng.sessLocked()
	sess.phoenixCycles = map[string]*models.PhoenixCycle{}
	for _, c := range cycles {
		c.Mode = eng.mode
		sess.phoenixCycles[c.CycleID] = c
	}
	snap, _, err := eng.activeFeed.Next(context.Background())
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	eng.maybeTriggerPhoenixRecovery(context.Background(), snap, eng.cfgMgr.Get())
	return snap
}

func TestRecoveryShortsReserveShortMargin(t *testing.T) {
	eng := bhavTestEngine(t, 0.5, bhavTestDataset("2026-12-18", 20, 21), []string{"ICICIBANK"}, nil)
	triggerRecovery(t, eng, recoveryCycle("c1", models.StrategyP2, 5000, 1, 1))
	sess := eng.sessLocked()
	if len(sess.openLegs) != 2 {
		t.Fatalf("expected a strangle, got %+v", sess.openLegs)
	}
	want := risk.EstimateRecoveryShortMargin(true, 1660, 700, 1, 2)
	if got := eng.marginUsedLocked(sess); want <= 100000 || got != want {
		t.Fatalf("margin used = %.0f, want %.0f", got, want)
	}
	// Without the stored pre-trade figure (after a restart) it must still not fall to zero.
	sess.groupMargins = map[string]float64{}
	if got := eng.marginUsedLocked(sess); got <= 100000 {
		t.Fatalf("margin used after restart = %.0f", got)
	}
}

func TestUnaffordableRecoveryIsDeferred(t *testing.T) {
	eng := bhavTestEngine(t, 0.5, bhavTestDataset("2026-12-18", 20, 21), []string{"ICICIBANK"}, nil)
	cfg := eng.cfgMgr.Get()
	cfg.MarginCapitalINR = 100000
	if _, err := eng.cfgMgr.Update(cfg); err != nil {
		t.Fatalf("update config: %v", err)
	}
	triggerRecovery(t, eng, recoveryCycle("c1", models.StrategyP2, 5000, 1, 1))
	if legs := eng.sessLocked().openLegs; len(legs) != 0 {
		t.Fatalf("recovery opened beyond capital: %+v", legs)
	}
}

func TestRefusedOldestCycleDoesNotBlockNewerOne(t *testing.T) {
	eng := bhavTestEngine(t, 0.5, bhavTestDataset("2026-12-18", 20, 21), []string{"ICICIBANK"}, nil)
	// The oldest cycle needs more lots than max_lots allows.
	triggerRecovery(t, eng, recoveryCycle("too-big", models.StrategyP2, 5000, 40, 1),
		recoveryCycle("fits", models.StrategyP2, 5000, 1, 2))
	legs := eng.sessLocked().openLegs
	if len(legs) != 2 || legs[0].CycleID != "fits" || legs[1].CycleID != "fits" {
		t.Fatalf("want the newer cycle's strangle, got %+v", legs)
	}
}

// fakeKite stands in for the broker CLI and rejects any invocation matching one of the reject patterns.
func fakeKite(t *testing.T, eng *Engine, path string, reject ...string) {
	t.Helper()
	script := "#!/bin/sh\ncase \"$*\" in\n"
	for _, r := range reject {
		script += fmt.Sprintf("*'orders place'*%s) echo rejected >&2; exit 1 ;;\n", r)
	}
	script += "*'orders place'*) echo '{\"order_id\":\"1\"}' ;;\n*) exit 1 ;;\nesac\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake kite: %v", err)
	}
	eng.kiteClient = kite.NewClient(path, filepath.Join(filepath.Dir(path), "kite.json"), false, func() bool { return false })
}

func liveDryRecoveryEngine(t *testing.T) *Engine {
	t.Helper()
	eng := bhavTestEngine(t, 0.5, bhavTestDataset("2026-12-18", 20, 21), []string{"ICICIBANK"}, nil)
	feed, vclk := eng.activeFeed, eng.activeClk
	eng.mode = models.ModeLiveDry
	eng.activeFeed, eng.activeClk, eng.product = feed, vclk, models.ProductNRML
	eng.sessLocked().riskGuard = risk.NewGuard(vclk, eng.store, filepath.Join(t.TempDir(), "kill.lock"), 500000)
	return eng
}

func TestHalfFilledRecoveryIsUnwoundAndRetryable(t *testing.T) {
	eng := liveDryRecoveryEngine(t)
	bin := filepath.Join(t.TempDir(), "kite")
	fakeKite(t, eng, bin, bhavTestSym+"*")
	snap := triggerRecovery(t, eng, recoveryCycle("c1", models.StrategyP2, 5000, 1, 1))

	sess := eng.sessLocked()
	if len(sess.openLegs) != 0 {
		t.Fatalf("half recovery left open: %+v", sess.openLegs)
	}
	cyc := sess.phoenixCycles["c1"]
	if cyc.RoundCurrent != 1 || cyc.LastExpiry != "2026-11-24" || cyc.Status != "WAITING_NEXT_DTE" {
		t.Fatalf("round consumed by a failed attempt: %+v", cyc)
	}
	trades, err := eng.store.ListClosedTradesByMode(models.ModeLiveDry, 10)
	if err != nil || len(trades) != 1 || trades[0].ExitReason != "PARTIAL_RECOVERY_ROLLBACK" || trades[0].NetPnL >= 0 {
		t.Fatalf("want one losing rollback trade, got %+v (err=%v)", trades, err)
	}
	if want := round2(5000 - trades[0].NetPnL); cyc.CumulativeLoss != want {
		t.Fatalf("cumulative loss = %.2f, want %.2f", cyc.CumulativeLoss, want)
	}
	if sess.riskGuard.IsTripped() {
		t.Fatal("a clean unwind must not halt trading")
	}

	// Same snapshot, same IDs: the earlier attempt's tags must not block the retry.
	fakeKite(t, eng, bin)
	sess.phoenixRetryAfter, sess.lastExitTime = nil, time.Time{}
	eng.maybeTriggerPhoenixRecovery(context.Background(), snap, eng.cfgMgr.Get())
	if len(sess.openLegs) != 2 {
		events, _ := eng.store.ListEvents(20)
		t.Fatalf("retry blocked: %+v", events)
	}
}

func TestFailedRecoveryUnwindHaltsTrading(t *testing.T) {
	eng := liveDryRecoveryEngine(t)
	// Leg 2 (PE) is rejected, and so is the buy-back of leg 1.
	fakeKite(t, eng, filepath.Join(t.TempDir(), "kite"), bhavTestSym+"*", "'transaction-type BUY'*")
	triggerRecovery(t, eng, recoveryCycle("c1", models.StrategyP2, 5000, 1, 1))

	sess := eng.sessLocked()
	if len(sess.openLegs) != 1 || sess.openLegs[0].Status != "EXIT_PENDING_MANUAL" || !sess.riskGuard.IsTripped() {
		t.Fatalf("want a halted engine with the leg flagged, got legs=%+v tripped=%v", sess.openLegs, sess.riskGuard.IsTripped())
	}
}

// The scanner re-reads open legs after exits, so only the cooldown keeps it from re-entering in the same step.
func TestSameStepExitStartsEntryCooldown(t *testing.T) {
	for _, tc := range []struct {
		cooldown, wantLegs int
	}{{0, 2}, {15, 0}} {
		leg := bhavTestLeg("ICICIBANK", bhavTestSym, "2026-12-29")
		leg.OpenedAt = time.Date(2026, 11, 30, 15, 5, 0, 0, clock.IST)
		eng := bhavTestEngine(t, 0.5, bhavTestDataset("2026-12-01", 20, 40), nil, leg)
		cfg := eng.cfgMgr.Get()
		cfg.SelectionMode = models.SelectAutoAI
		cfg.ScannerEnabled = true
		cfg.MaxConcurrentBaskets = 2
		cfg.ReentryCooldownMin = tc.cooldown
		cfg.PhoenixMaxCycleLossINR = 500000
		if _, err := eng.cfgMgr.Update(cfg); err != nil {
			t.Fatalf("update config: %v", err)
		}
		eng.selectionMode = models.SelectAutoAI
		now := time.Date(2026, 12, 1, 15, 5, 0, 0, clock.IST)
		sess := eng.sessLocked()
		sess.lastRegime = &models.RegimeDecision{Timestamp: now, Strategy: models.StrategyP2, AllowNewEntries: true, RiskMultiplier: 1}
		sess.lastScanAt = now
		sess.scannerCandidates = []models.ScannerCandidate{{Underlying: "ICICIBANK", Strategy: models.StrategyP2, Eligible: true, Rank: 1}}
		if _, err := eng.Step(context.Background()); err != nil {
			t.Fatalf("step: %v", err)
		}
		if got := len(sess.openLegs); got != tc.wantLegs {
			events, _ := eng.store.ListEvents(20)
			t.Fatalf("cooldown %d: open legs = %d, want %d; events: %+v", tc.cooldown, got, tc.wantLegs, events)
		}
	}
}
