package strategy

import (
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/config"
	"kite-edge/internal/models"
)

func TestP1ToP5ExactRules(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, clock.IST)
	cfg := config.DefaultSettings()

	// P1: Short 7-DTE ATM -> exact 7 trading days before 2026-12-29 (Dec 25 holiday) = 2026-12-17.
	// SL = entry + 0.75 * Y (Y = min(CE, PE) = 80 -> offset = 60).
	p1Now := time.Date(2026, 12, 17, 10, 0, 0, 0, clock.IST)
	snap7 := &models.MarketSnapshot{
		Timestamp: p1Now, Underlying: "NIFTY", Spot: 25500, StrikeStep: 50, LotSize: 65,
		Expiry: "2026-12-29", DTE: 12, TradingDTE: 7, StepIndex: 5,
		Quotes: map[string]models.OptionQuote{
			"NIFTY29DEC2625500CE": {Tradingsymbol: "NIFTY29DEC2625500CE", Strike: 25500, OptionType: "CE", Expiry: "2026-12-29", LTP: 120, Bid: 120, Ask: 120.5},
			"NIFTY29DEC2625500PE": {Tradingsymbol: "NIFTY29DEC2625500PE", Strike: 25500, OptionType: "PE", Expiry: "2026-12-29", LTP: 80, Bid: 80, Ask: 80.5},
		},
	}
	p1Intents := NewP1Short7D().Evaluate(EvalContext{Now: p1Now, Snapshot: snap7, Settings: cfg, Product: models.ProductNRML, AllowNewEntries: true, RiskMultiplier: 1.0})
	if len(p1Intents) != 2 || p1Intents[0].StopLossPrice != 180.0 || p1Intents[1].StopLossPrice != 140.0 {
		t.Fatalf("expected P1 exact Y*0.75 SL (180 & 140), got %+v", p1Intents)
	}

	// P2: Long Phoenix-8 -> strict entry_day = 1 (2026-12-01, first NSE trading day of Dec 2026).
	// SL = entry - 0.50 * Y (Y = 80 -> offset = 40).
	p2Now := time.Date(2026, 12, 1, 10, 0, 0, 0, clock.IST)
	snap15 := *snap7
	snap15.Timestamp = p2Now
	snap15.Expiry = "2026-12-29"
	snap15.DTE = 28
	snap15.Quotes = map[string]models.OptionQuote{
		"NIFTY29DEC2625500CE": {Tradingsymbol: "NIFTY29DEC2625500CE", Strike: 25500, OptionType: "CE", Expiry: "2026-12-29", LTP: 120, Bid: 119.5, Ask: 120},
		"NIFTY29DEC2625500PE": {Tradingsymbol: "NIFTY29DEC2625500PE", Strike: 25500, OptionType: "PE", Expiry: "2026-12-29", LTP: 80, Bid: 79.5, Ask: 80},
	}
	p2Intents := NewP2LongPhoenix8().Evaluate(EvalContext{Now: p2Now, Snapshot: &snap15, Settings: cfg, Product: models.ProductNRML, AllowNewEntries: true, RiskMultiplier: 1.0})
	if len(p2Intents) != 2 || p2Intents[0].StopLossPrice != 80.0 || p2Intents[1].StopLossPrice != 40.0 {
		t.Fatalf("expected P2 exact Y*0.50 SL (80 & 40), got %+v", p2Intents)
	}
	// Restore Dec 22 snapshot for P3/P4 tests (4 TD left -> inside unchanged P3/P4 windows).
	snap7.Timestamp = now
	snap7.DTE = 7
	snap7.TradingDTE = 4

	// P3: CE Long 7-DTE ATM -> 40% SL (120.5 * 0.60 = 72.30) at exact 7-DTE (p1Now = 2026-12-17).
	snap7.Timestamp = p1Now
	snap7.DTE = 12
	snap7.TradingDTE = 7
	p3Intents := NewP3CELong7DPhoenix4().Evaluate(EvalContext{Now: p1Now, Snapshot: snap7, Settings: cfg, Product: models.ProductNRML, AllowNewEntries: true, RiskMultiplier: 1.0})
	if len(p3Intents) != 1 || p3Intents[0].TransactionType != "BUY" || p3Intents[0].StopLossPrice != 72.3 {
		t.Fatalf("expected P3 BUY CE SL 72.30, got %+v", p3Intents)
	}

	// P4: CE Short 7-DTE ATM -> 40% SL (120 * 1.40 = 168.00) at exact 7-DTE (p1Now = 2026-12-17).
	p4Intents := NewP4CEShort7DPhoenix4().Evaluate(EvalContext{Now: p1Now, Snapshot: snap7, Settings: cfg, Product: models.ProductNRML, AllowNewEntries: true, RiskMultiplier: 1.0})
	if len(p4Intents) != 1 || p4Intents[0].TransactionType != "SELL" || p4Intents[0].StopLossPrice != 168.0 {
		t.Fatalf("expected P4 SELL CE SL 168.00, got %+v", p4Intents)
	}

	// P5: CFG_120251 cost band gate [2.0%, 4.0%] blocks 1.0% straddle and accepts 3.0% straddle at exact DTE-20.
	// Monday 2026-11-30 is exact 20 NSE trading days before 2026-12-29 (excluding Dec 25 Christmas).
	p5Now := time.Date(2026, 11, 30, 10, 0, 0, 0, clock.IST)
	snapP5Cheap := &models.MarketSnapshot{
		Timestamp: p5Now, Underlying: "RELIANCE", Spot: 1300, StrikeStep: 20, LotSize: 500, IsStock: true,
		Expiry: "2026-12-29", DTE: 28, StepIndex: 5,
		Quotes: map[string]models.OptionQuote{
			"RELIANCE29DEC261300CE": {Tradingsymbol: "RELIANCE29DEC261300CE", Strike: 1300, OptionType: "CE", Expiry: "2026-12-29", Ask: 5, Volume: 100},
			"RELIANCE29DEC261300PE": {Tradingsymbol: "RELIANCE29DEC261300PE", Strike: 1300, OptionType: "PE", Expiry: "2026-12-29", Ask: 5, Volume: 100},
		},
	}
	if got := NewP5CFG120251().Evaluate(EvalContext{Now: p5Now, Snapshot: snapP5Cheap, Settings: cfg, Product: models.ProductNRML, AllowNewEntries: true, RiskMultiplier: 1.0}); len(got) != 0 {
		t.Fatalf("expected P5 to reject 0.77%% straddle (< 2.0%% gate), got %+v", got)
	}
	snapP5Cheap.Quotes["RELIANCE29DEC261300CE"] = models.OptionQuote{Tradingsymbol: "RELIANCE29DEC261300CE", Strike: 1300, OptionType: "CE", Expiry: "2026-12-29", Ask: 20, Volume: 100}
	snapP5Cheap.Quotes["RELIANCE29DEC261300PE"] = models.OptionQuote{Tradingsymbol: "RELIANCE29DEC261300PE", Strike: 1300, OptionType: "PE", Expiry: "2026-12-29", Ask: 19, Volume: 100}
	if got := NewP5CFG120251().Evaluate(EvalContext{Now: p5Now, Snapshot: snapP5Cheap, Settings: cfg, Product: models.ProductNRML, AllowNewEntries: true, RiskMultiplier: 1.0}); len(got) != 2 {
		t.Fatalf("expected P5 to accept 3.00%% straddle inside [2.0,4.0], got %+v", got)
	}

	// P5 SL-before-PT ordering: if catastrophe SL=40% triggers alongside exit check, exit reason is P5_COMB_SL_40.
	cfgSL := cfg
	cfgSL.P5CombSLPct = 40.0
	p5Exit := NewP5CFG120251().Evaluate(EvalContext{
		Now: p5Now, Snapshot: snapP5Cheap, Settings: cfgSL, Product: models.ProductNRML,
		OpenLegs: []models.PositionLeg{
			{ID: "c", GroupID: "G", Strategy: models.StrategyP5, Side: "BUY", Quantity: 500, EntryPrice: 20, CurrentPrice: 10, UnrealizedPnL: -5000, Status: "OPEN", Expiry: "2026-12-29"},
			{ID: "p", GroupID: "G", Strategy: models.StrategyP5, Side: "BUY", Quantity: 500, EntryPrice: 19, CurrentPrice: 11, UnrealizedPnL: -4000, Status: "OPEN", Expiry: "2026-12-29"},
		},
	})
	if len(p5Exit) != 2 || p5Exit[0].Reason != "P5_COMB_SL_40" {
		t.Fatalf("expected P5 catastrophe SL checked first -> P5_COMB_SL_40, got %+v", p5Exit)
	}
}
