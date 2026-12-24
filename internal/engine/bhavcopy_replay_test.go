package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/feed"
	"kite-edge/internal/models"
)

const bhavTestSym = "ICICIBANK26DEC1660PE"

func bhavTestDataset(dt string, open, high float64) *feed.BhavcopyDataset {
	bar := func(optType, tsym string, o, h, l, c float64) feed.BhavcopyOptionBar {
		return feed.BhavcopyOptionBar{
			Date: dt, Symbol: "ICICIBANK", Expiry: "2026-12-29", Strike: 1660, OptionType: optType,
			Tradingsym: tsym, Open: o, High: h, Low: l, Close: c, Underlying: 1660,
			OI: 100000, Volume: 100000, LotSize: 700,
		}
	}
	return &feed.BhavcopyDataset{
		Dates: []string{dt},
		ByDaySym: map[string]map[string]*feed.BhavcopySymbolDay{dt: {"ICICIBANK": {
			Date: dt, Symbol: "ICICIBANK", Underlying: 1660, LotSize: 700, Expiries: []string{"2026-12-29"},
			ByExpiry: map[string][]feed.BhavcopyOptionBar{"2026-12-29": {
				bar("PE", bhavTestSym, open, high, 19, 35.20),
				bar("CE", "ICICIBANK26DEC1660CE", 30, 31, 20, 25),
			}},
		}}},
	}
}

func bhavTestEngine(t *testing.T, slippage float64, ds *feed.BhavcopyDataset, universe []string, leg *models.PositionLeg) *Engine {
	t.Helper()
	eng, _, st := setupTestEngine(t, false, false, 500000)
	cfg := eng.cfgMgr.Get()
	cfg.SlippagePts = slippage
	cfg.DefaultProduct = models.ProductNRML
	cfg.ManualStrategy = models.StrategyP1
	cfg.MarginCapitalINR = 1250000
	cfg.NRMLMaxDailyLossINR = 500000
	cfg.DeliveryCutoffsEnabled = true
	if _, err := eng.cfgMgr.Update(cfg); err != nil {
		t.Fatalf("update config: %v", err)
	}
	eng.prepareVirtualSession(models.ModeReplay, models.AIModeMock, "", 1, true)
	if universe == nil {
		f := feed.NewBhavcopyReplayFeed(eng.virtualClk, ds, "ICICIBANK")
		f.Reset()
		eng.activeFeed = f
	} else {
		f := feed.NewUniverseBhavcopyReplayFeed(eng.virtualClk, ds, "ICICIBANK", universe)
		f.Reset()
		eng.activeFeed = f
	}
	eng.product = models.ProductNRML
	if leg != nil {
		eng.sessLocked().openLegs = []models.PositionLeg{*leg}
		if err := st.UpsertPosition(*leg); err != nil {
			t.Fatalf("seed leg: %v", err)
		}
	}
	return eng
}

func bhavTestLeg(underlying, tsym, expiry string) *models.PositionLeg {
	return &models.PositionLeg{
		ID: "leg1", GroupID: "GRP1", Strategy: models.StrategyP1, Mode: models.ModeReplay,
		Product: models.ProductNRML, Underlying: underlying, Exchange: "NFO", Tradingsymbol: tsym,
		Strike: 1660, OptionType: "PE", Expiry: expiry, Side: "SELL", Quantity: 700, Lots: 1,
		EntryPrice: 18.95, CurrentPrice: 20, StopLossPrice: 32.25, Status: "OPEN",
		OpenedAt: time.Date(2026, 12, 10, 15, 5, 0, 0, clock.IST),
	}
}

func TestBhavcopyReplayStepFillsStandingGTT(t *testing.T) {
	cases := []struct {
		name            string
		date            string
		open, high      float64
		slippage, price float64
	}{
		{"intraday breach fills at exact stop", "2026-12-18", 20, 40, 0, 32.25},
		{"open gap fills at open", "2026-12-18", 38, 40, 0, 38},
		{"intraday breach with adverse slippage", "2026-12-18", 20, 40, 0.5, 32.75},
		{"open gap with adverse slippage", "2026-12-18", 38, 40, 0.5, 38.5},
		{"stop wins over cutoff on expiry day", "2026-12-29", 20, 40, 0, 32.25},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := bhavTestEngine(t, tc.slippage, bhavTestDataset(tc.date, tc.open, tc.high), nil,
				bhavTestLeg("ICICIBANK", bhavTestSym, "2026-12-29"))
			if _, err := eng.Step(context.Background()); err != nil {
				t.Fatalf("step: %v", err)
			}
			trades, err := eng.store.ListClosedTradesByMode(models.ModeReplay, 10)
			if err != nil || len(trades) != 1 {
				t.Fatalf("expected one closed trade, got %+v (err=%v)", trades, err)
			}
			if trades[0].ExitPrice != tc.price {
				t.Fatalf("exit price = %.2f, want %.2f", trades[0].ExitPrice, tc.price)
			}
		})
	}
}

func TestBhavcopyReplayNeverPricesUnloadedSymbols(t *testing.T) {
	for name, universe := range map[string][]string{"single": nil, "universe": {"ICICIBANK", "ADANIENT"}} {
		t.Run(name, func(t *testing.T) {
			eng := bhavTestEngine(t, 0.5, bhavTestDataset("2026-12-18", 20, 25), universe,
				bhavTestLeg("ADANIENT", "ADANIENT26DEC1660PE", "2026-12-29"))
			cfg := eng.cfgMgr.Get()
			cfg.ScannerEnabled = true
			if _, err := eng.cfgMgr.Update(cfg); err != nil {
				t.Fatalf("update config: %v", err)
			}
			if _, err := eng.Step(context.Background()); err != nil {
				t.Fatalf("step: %v", err)
			}

			cands := eng.RunScanner(context.Background())
			if len(cands) == 0 {
				t.Fatal("expected candidates for the loaded symbol")
			}
			for _, c := range cands {
				if c.Underlying != "ICICIBANK" {
					t.Fatalf("unloaded symbol selected: %s", c.Underlying)
				}
			}

			us := eng.snapshotForSymbol(context.Background(), "ADANIENT", eng.sessLocked().lastSnapshot,
				eng.activeClk.Now(), models.ProductNRML, cfg, models.ModeReplay)
			if len(us.Quotes) != 0 || us.Source != "bhavcopy" {
				t.Fatalf("expected empty bhavcopy snapshot, got source=%q quotes=%d", us.Source, len(us.Quotes))
			}
			leg := eng.sessLocked().openLegs[0]
			if leg.CurrentPrice != 20 {
				t.Fatalf("leg with no bar was repriced to %.2f", leg.CurrentPrice)
			}
			events, err := eng.store.ListEvents(100)
			if err != nil {
				t.Fatalf("list events: %v", err)
			}
			for _, ev := range events {
				if strings.Contains(ev.Message, "Black-Scholes") {
					t.Fatalf("synthetic pricing used: %s", ev.Message)
				}
			}
		})
	}
}

func TestBhavcopyReplayCutoffWithoutBarUsesLastMark(t *testing.T) {
	eng := bhavTestEngine(t, 0.5, bhavTestDataset("2026-12-18", 20, 25), []string{"ICICIBANK"},
		bhavTestLeg("ADANIENT", "ADANIENT26DEC1660PE", "2026-12-18"))
	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatalf("step: %v", err)
	}
	trades, err := eng.store.ListClosedTradesByMode(models.ModeReplay, 10)
	if err != nil || len(trades) != 1 || trades[0].ExitPrice != 20.5 {
		t.Fatalf("expected cutoff exit at last mark 20.00 + 0.50, got %+v (err=%v)", trades, err)
	}
}

func TestSortedPhoenixCycleIDs(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2026, 12, day, 15, 5, 0, 0, clock.IST) }
	cycles := map[string]*models.PhoenixCycle{
		"z": {Underlying: "SBIN", Strategy: models.StrategyP2, CreatedAt: at(1)},
		"c": {Underlying: "TCS", Strategy: models.StrategyP2, CreatedAt: at(2)},
		"b": {Underlying: "INFY", Strategy: models.StrategyP4, CreatedAt: at(2)},
		"a": {Underlying: "INFY", Strategy: models.StrategyP4, CreatedAt: at(2)},
	}
	for range 50 {
		if got := strings.Join(sortedPhoenixCycleIDs(cycles), ""); got != "zabc" {
			t.Fatalf("order = %q, want zabc", got)
		}
	}
}

func TestBhavcopyReplayLongLegGTTSlippage(t *testing.T) {
	for _, tc := range []struct{ open, slippage, price float64 }{
		{20, 0, 19.5},     // intraday breach at the trigger
		{20, 0.5, 19},     // trigger less adverse slippage
		{19.2, 0, 19.2},   // gap through at Open
		{19.2, 0.5, 18.7}, // Open less adverse slippage
	} {
		leg := bhavTestLeg("ICICIBANK", bhavTestSym, "2026-12-29")
		leg.Side, leg.EntryPrice, leg.StopLossPrice = "BUY", 30, 19.5
		eng := bhavTestEngine(t, tc.slippage, bhavTestDataset("2026-12-18", tc.open, 40), nil, leg)
		if _, err := eng.Step(context.Background()); err != nil {
			t.Fatalf("step: %v", err)
		}
		trades, err := eng.store.ListClosedTradesByMode(models.ModeReplay, 10)
		if err != nil || len(trades) != 1 || trades[0].ExitPrice != tc.price {
			t.Fatalf("open=%.2f slippage=%.2f: want exit %.2f, got %+v (err=%v)", tc.open, tc.slippage, tc.price, trades, err)
		}
	}
}

func TestPhoenixUnreadyCycleDoesNotBlockNewerReadyCycle(t *testing.T) {
	ds := bhavTestDataset("2026-12-18", 20, 21)
	eng := bhavTestEngine(t, 0.5, ds, []string{"ICICIBANK"}, nil)
	cycle := func(id, lastExpiry string, day int) *models.PhoenixCycle {
		return &models.PhoenixCycle{
			CycleID: id, Underlying: "ICICIBANK", Strategy: models.StrategyP2, Status: "WAITING_NEXT_DTE",
			RoundCurrent: 1, RoundMaxPlanned: 4, CumulativeLoss: 5000, BaseLots: 1,
			LastExpiry: lastExpiry, CreatedAt: time.Date(2026, 11, day, 15, 5, 0, 0, clock.IST),
		}
	}
	eng.sessLocked().phoenixCycles = map[string]*models.PhoenixCycle{
		"old-unready": cycle("old-unready", "2026-12-29", 1),
		"new-ready":   cycle("new-ready", "2026-11-24", 2),
	}
	snap, _, err := eng.activeFeed.Next(context.Background())
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	eng.maybeTriggerPhoenixRecovery(context.Background(), snap, eng.cfgMgr.Get())

	legs := eng.sessLocked().openLegs
	if len(legs) == 0 {
		events, _ := eng.store.ListEvents(20)
		t.Fatalf("ready cycle was blocked; events: %+v", events)
	}
	for _, leg := range legs {
		if leg.CycleID != "new-ready" {
			t.Fatalf("recovery leg belongs to %q, want new-ready", leg.CycleID)
		}
	}
}
