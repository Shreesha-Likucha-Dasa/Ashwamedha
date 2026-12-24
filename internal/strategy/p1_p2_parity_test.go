package strategy

import (
	"strings"
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/config"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

func TestP1P2StandingGTTOHLCRules(t *testing.T) {
	// Short leg: Open >= SL -> gap-through fill at Open; else High >= SL -> capped fill at SL.
	hit, px := EvalStandingGTTStopLoss("SELL", 1273.21, models.OptionQuote{Open: 1400, High: 2251.9, Low: 1392.85, LTP: 2022.9}, 2022.9)
	if !hit || px != 1400 {
		t.Fatalf("expected short gap-open fill 1400, got hit=%v px=%.2f", hit, px)
	}
	hit, px = EvalStandingGTTStopLoss("SELL", 1273.21, models.OptionQuote{Open: 1100, High: 1350, Low: 1050, LTP: 1200}, 1200)
	if !hit || px != 1273.21 {
		t.Fatalf("expected short capped intraday fill 1273.21, got hit=%v px=%.2f", hit, px)
	}
	hit, _ = EvalStandingGTTStopLoss("SELL", 1273.21, models.OptionQuote{Open: 1100, High: 1270, Low: 1050, LTP: 1200}, 1200)
	if hit {
		t.Fatalf("expected short non-hit when High < SL")
	}

	// Long leg: Open <= SL -> gap-through fill at Open; else Low <= SL -> capped fill at SL.
	hit, px = EvalStandingGTTStopLoss("BUY", 80, models.OptionQuote{Open: 72, High: 95, Low: 65, LTP: 90}, 90)
	if !hit || px != 72 {
		t.Fatalf("expected long gap-open fill 72, got hit=%v px=%.2f", hit, px)
	}
	hit, px = EvalStandingGTTStopLoss("BUY", 80, models.OptionQuote{Open: 95, High: 100, Low: 75, LTP: 90}, 90)
	if !hit || px != 80 {
		t.Fatalf("expected long capped intraday fill 80, got hit=%v px=%.2f", hit, px)
	}
}

func TestP1P2CalendarMFEAndDeliveryParity(t *testing.T) {
	// 2026-01-15 civic election holiday makes 2026-01-14 exact 7 TD before 2026-01-27.
	jan14 := time.Date(2026, 1, 14, 15, 5, 0, 0, clock.IST)
	if td := risk.TradingDaysToExpiry(jan14, "2026-01-27"); td != 7 {
		t.Fatalf("expected BANKNIFTY 2026-01-27 TD from 2026-01-14 == 7, got %d", td)
	}

	// First trading day of month (2026-02-01 is Sunday -> 2026-02-02 Monday).
	if risk.IsFirstTradingDayOfMonth(time.Date(2026, 2, 1, 10, 0, 0, 0, clock.IST)) {
		t.Fatalf("expected Sunday 2026-02-01 NOT first trading day")
	}
	if !risk.IsFirstTradingDayOfMonth(time.Date(2026, 2, 2, 10, 0, 0, 0, clock.IST)) {
		t.Fatalf("expected Monday 2026-02-02 to be first trading day of Feb 2026")
	}
	if risk.IsFirstTradingDayOfMonth(time.Date(2026, 1, 28, 10, 0, 0, 0, clock.IST)) {
		t.Fatalf("expected 2026-01-28 NOT first trading day (blocks P2 post-expiry re-entry)")
	}

	// ComputeP2MFELockPrice: entryBase=200 (120 CE + 80 PE), PE exited at 40 -> target_comb=204 -> lock_ce=164.
	if lock := ComputeP2MFELockPrice(200, 40); lock != 164 {
		t.Fatalf("expected P2 MFE lock 164.00, got %.2f", lock)
	}

	// ApplyRecoveryMoveToCost lowers surviving SELL recovery leg SL to breakeven entry price.
	surv := &models.PositionLeg{Status: "OPEN", PhoenixRound: 1, Side: "SELL", EntryPrice: 120, StopLossPrice: 195}
	if !ApplyRecoveryMoveToCost(surv) || surv.StopLossPrice != 120 || surv.GTTTriggerPrice != 120 {
		t.Fatalf("expected rec_mtc to move SL to 120, got %+v", surv)
	}

	// DeliveryCutoffsEnabled=false skips E-4 cutoff honestly; StockLongExitEDay=0 is NOT overwritten to 4.
	cfg := config.DefaultSettings()
	cfg.DeliveryCutoffsEnabled = false
	cfg.StockLongExitEDay = 0
	dv := risk.CheckDelivery(time.Date(2026, 12, 24, 15, 20, 0, 0, clock.IST), true, "BUY", "2026-12-29", cfg)
	if !dv.AllowEntry || dv.ForceExit {
		t.Fatalf("expected DeliveryCutoffsEnabled=false to skip E-4 force exit, got %+v", dv)
	}
	cfg.DeliveryCutoffsEnabled = true
	dvZero := risk.CheckDelivery(time.Date(2026, 12, 24, 15, 20, 0, 0, clock.IST), true, "BUY", "2026-12-29", cfg)
	if dvZero.ForceExit {
		t.Fatalf("expected StockLongExitEDay=0 not silently overridden to 4, got %+v", dvZero)
	}

	// GTT place/modify args include marketable buffer and never append --confirm in dry-run.
	kc := kite.NewClient("", "/tmp/no_such_kite_config.json", false, func() bool { return false })
	placeArgs := strings.Join(kc.BuildGTTPlaceArgs(models.OrderIntent{
		Exchange: "NFO", Tradingsymbol: "NIFTY26DEC25500CE", TransactionType: "SELL", Quantity: 65, Product: models.ProductNRML,
	}, 180, 120), " ")
	if !strings.Contains(placeArgs, "--dry-run") || strings.Contains(placeArgs, "--confirm") || !strings.Contains(placeArgs, "182.7") {
		t.Fatalf("expected dry-run buffered GTT place (180*1.015=182.70), got %s", placeArgs)
	}
	modArgs := strings.Join(kc.BuildGTTModifyArgs("12345", "NFO", "NIFTY26DEC25500CE", "SELL", "NRML", 65, 164, 180), " ")
	if !strings.Contains(modArgs, "--dry-run") || strings.Contains(modArgs, "--confirm") || !strings.Contains(modArgs, "--trigger-id 12345") || !strings.Contains(modArgs, "161.55") {
		t.Fatalf("expected dry-run buffered GTT modify (164*0.985=161.55), got %s", modArgs)
	}
}
