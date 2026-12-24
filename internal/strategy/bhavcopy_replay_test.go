package strategy

import (
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/config"
	"kite-edge/internal/models"
)

func TestStandingGTTPrecedesCutoffsInBhavcopyReplayOnly(t *testing.T) {
	cfg := config.DefaultSettings()
	cfg.DeliveryCutoffsEnabled = true
	now := time.Date(2026, 12, 29, 15, 5, 0, 0, clock.IST)

	for name, leg := range map[string]models.PositionLeg{
		"stock delivery cutoff": {Underlying: "ICICIBANK", Tradingsymbol: "X"},
		"index DTE exit":        {Underlying: "NIFTY", Tradingsymbol: "X"},
	} {
		leg.Side, leg.Status, leg.Product = "SELL", "OPEN", models.ProductNRML
		leg.Expiry, leg.StopLossPrice = "2026-12-29", 32.25
		for source, wantSL := range map[string]bool{"bhavcopy": true, "live-dry": false} {
			snap := &models.MarketSnapshot{
				Underlying: leg.Underlying, Source: source, IsStock: leg.Underlying != "NIFTY",
				Quotes: map[string]models.OptionQuote{"X": {Open: 20, High: 40, Low: 19, LTP: 35, Bid: 35, Ask: 35}},
			}
			exits := checkCommonExits(EvalContext{Now: now, Snapshot: snap, Settings: cfg}, []models.PositionLeg{leg})
			if len(exits) != 1 || (exits[0].Reason == "LEG_SL") != wantSL {
				t.Fatalf("%s (%s): unexpected exits %+v", name, source, exits)
			}
		}
	}
}

func TestStrikeSelectionIgnoresOtherExpiries(t *testing.T) {
	quote := func(tsym, expiry, optType string, strike int, price float64) models.OptionQuote {
		return models.OptionQuote{Tradingsymbol: tsym, Expiry: expiry, OptionType: optType, Strike: strike, LTP: price, Bid: price, Ask: price}
	}
	// The far month lists strikes (1000, 1005) the near month lacks, closer to spot.
	snap := &models.MarketSnapshot{
		Timestamp:  time.Date(2026, 12, 18, 15, 5, 0, 0, clock.IST),
		Underlying: "ICICIBANK", Spot: 999, Expiry: "2026-12-29", StrikeStep: 20, LotSize: 700,
		Quotes: map[string]models.OptionQuote{
			"a": quote("a", "2026-12-29", "CE", 980, 40), "b": quote("b", "2026-12-29", "PE", 980, 20),
			"c": quote("c", "2026-12-29", "CE", 1020, 18), "d": quote("d", "2026-12-29", "PE", 1020, 38),
			"e": quote("e", "2027-01-26", "CE", 1000, 55), "f": quote("f", "2027-01-26", "PE", 1000, 50),
			"g": quote("g", "2027-01-26", "CE", 1005, 52),
		},
	}
	if atm := snapATM(snap); atm != 980 {
		t.Fatalf("snapATM = %d, want near-month 980", atm)
	}
	if q, ok := findOption(snap, 1000, "CE"); !ok || q.Expiry != snap.Expiry {
		t.Fatalf("findOption returned %+v", q)
	}
	for _, strat := range []models.StrategyID{models.StrategyP2, models.StrategyP4} {
		cycle := models.PhoenixCycle{Strategy: strat, CumulativeLoss: 5000, RoundMaxPlanned: 4, BaseLots: 1, CycleID: "c1"}
		intents := BuildPhoenixRecoveryIntents(cycle, snap, config.DefaultSettings(), models.ProductNRML, 700)
		if len(intents) == 0 {
			t.Fatalf("%s: expected recovery intents", strat)
		}
		for _, in := range intents {
			if in.Strike != 980 && in.Strike != 1020 {
				t.Fatalf("%s picked far-month strike %d", strat, in.Strike)
			}
		}
	}
}

func TestFindOptionTiePicksLowerStrike(t *testing.T) {
	snap := &models.MarketSnapshot{Underlying: "BHARTIARTL", Expiry: "2021-10-28", Quotes: map[string]models.OptionQuote{
		"a": {Expiry: "2021-10-28", OptionType: "PE", Strike: 692, LTP: 10},
		"b": {Expiry: "2021-10-28", OptionType: "PE", Strike: 690, LTP: 9},
	}}
	for range 50 {
		if q, ok := findOption(snap, 691, "PE"); !ok || q.Strike != 690 {
			t.Fatalf("findOption = %+v, want strike 690", q)
		}
	}
}

func TestBhavcopyBarsExitOnTheCutoffSession(t *testing.T) {
	cfg := config.DefaultSettings()
	cfg.DeliveryCutoffsEnabled = true
	now := time.Date(2026, 12, 22, 15, 5, 0, 0, clock.IST) // E-4 for the 29 Dec expiry
	leg := models.PositionLeg{
		Underlying: "ICICIBANK", Tradingsymbol: "X", Side: "BUY", Status: "OPEN",
		Product: models.ProductNRML, Expiry: "2026-12-29",
	}
	for source, wantExits := range map[string]int{"bhavcopy": 1, "live-dry": 0} {
		snap := &models.MarketSnapshot{
			Underlying: "ICICIBANK", Source: source, IsStock: true,
			Quotes: map[string]models.OptionQuote{"X": {LTP: 35, Bid: 35, Ask: 35}},
		}
		exits := checkCommonExits(EvalContext{Now: now, Snapshot: snap, Settings: cfg}, []models.PositionLeg{leg})
		if len(exits) != wantExits || (wantExits == 1 && exits[0].Reason != "DELIVERY_CUTOFF") {
			t.Fatalf("%s: unexpected exits %+v", source, exits)
		}
	}
}
