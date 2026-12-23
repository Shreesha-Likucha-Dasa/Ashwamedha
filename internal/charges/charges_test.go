package charges

import (
	"math"
	"testing"
)

func TestEstimateOptionChargesPostApril2026(t *testing.T) {
	// Turnover = 200.0 * 500 = ₹1,00,000.
	// SELL:
	//   Brokerage = ₹20.00
	//   STT = round(100000 * 0.0015) = ₹150.00
	//   Exch = 100000 * 0.0003553 = ₹35.53
	//   SEBI = 100000 * 0.000001 = ₹0.10
	//   GST = (20 + 35.53 + 0.10) * 0.18 = ₹10.0134 -> ₹10.01
	//   Total = 20 + 150 + 35.53 + 0.10 + 10.0134 = ₹215.64
	sell := EstimateOptionCharges("SELL", 200.0, 500)
	if sell.STT != 150.0 {
		t.Fatalf("expected post-April-2026 sell STT ₹150.00 (0.15%% rounded), got %.2f", sell.STT)
	}
	if sell.ExchangeTxn != 35.53 {
		t.Fatalf("expected NSE options exchange txn ₹35.53 (0.03553%%), got %.2f", sell.ExchangeTxn)
	}
	if math.Abs(sell.Total-215.64) > 0.01 {
		t.Fatalf("expected sell total ₹215.64, got %.2f (%+v)", sell.Total, sell)
	}

	// Verify STT rounds to nearest rupee (e.g. turnover ₹1,000 -> 1.50 -> ₹2.00; turnover ₹333 -> 0.4995 -> ₹0.00).
	smallSell := EstimateOptionCharges("SELL", 10.0, 100)
	if smallSell.STT != 2.0 {
		t.Fatalf("expected STT rounded to nearest rupee (₹1.50 -> ₹2.00), got %.2f", smallSell.STT)
	}

	// BUY: zero STT, 0.003% stamp duty = ₹3.00 on ₹1,00,000.
	buy := EstimateOptionCharges("BUY", 200.0, 500)
	if buy.STT != 0 || buy.StampDuty != 3.0 || buy.ExchangeTxn != 35.53 {
		t.Fatalf("unexpected buy charges breakdown: %+v", buy)
	}
}
