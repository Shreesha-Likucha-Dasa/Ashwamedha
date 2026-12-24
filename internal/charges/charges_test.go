package charges

import (
	"math"
	"testing"
)

func TestEstimateOptionChargesPostApril2026(t *testing.T) {
	// Turnover = 200.0 * 500 = ₹1,00,000 (aligned verbatim with zerodha_charges.py).
	// SELL:
	//   Brokerage = ₹20.00
	//   STT = 100000 * 0.0015 = ₹150.00 (unrounded)
	//   Exch = 100000 * 0.0003503 = ₹35.03
	//   IPFT = 100000 * 0.000005 = ₹0.50
	//   SEBI = 100000 * 0.000001 = ₹0.10
	//   GST = (20 + 35.03 + 0.50 + 0.10) * 0.18 = ₹10.0134 -> ₹10.01
	//   Total = 20 + 150 + 35.03 + 0.50 + 0.10 + 10.0134 = ₹215.64
	sell := EstimateOptionCharges("SELL", 200.0, 500)
	if sell.STT != 150.0 {
		t.Fatalf("expected post-April-2026 sell STT ₹150.00, got %.2f", sell.STT)
	}
	if sell.ExchangeTxn != 35.03 || sell.IPFT != 0.50 {
		t.Fatalf("expected NSE txn ₹35.03 + IPFT ₹0.50 (total 0.03553%%), got txn=%.2f ipft=%.2f", sell.ExchangeTxn, sell.IPFT)
	}
	if math.Abs(sell.Total-215.64) > 0.01 {
		t.Fatalf("expected sell total ₹215.64, got %.2f (%+v)", sell.Total, sell)
	}

	// Verify STT stays unrounded matching zerodha_charges.py (turnover ₹1,000 -> ₹1.50, not ₹2.00).
	smallSell := EstimateOptionCharges("SELL", 10.0, 100)
	if smallSell.STT != 1.50 {
		t.Fatalf("expected unrounded STT ₹1.50 matching zerodha_charges.py, got %.2f", smallSell.STT)
	}

	// Verify expired-worthless exit waives ₹20 brokerage order fee.
	expZero := EstimateOptionLegCharges("BUY", 0.05, 500, true)
	if expZero.Brokerage != 0.0 {
		t.Fatalf("expected ₹0 exit brokerage on worthless expiry, got %.2f", expZero.Brokerage)
	}

	// BUY: zero STT, 0.003% stamp duty = ₹3.00 on ₹1,00,000, exch ₹35.03 + IPFT ₹0.50.
	buy := EstimateOptionCharges("BUY", 200.0, 500)
	if buy.STT != 0 || buy.StampDuty != 3.0 || buy.ExchangeTxn != 35.03 || buy.IPFT != 0.50 {
		t.Fatalf("unexpected buy charges breakdown: %+v", buy)
	}
}
