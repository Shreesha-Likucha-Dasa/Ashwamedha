package charges

import (
	"math"

	"kite-edge/internal/models"
)

// EstimateOptionCharges calculates realistic Zerodha NFO options charges locally
// (used in Replay/Stress modes and as fallback when offline).
//
// Schedule (NFO Options, Zerodha post-April 1, 2026 NSE rates):
// - Brokerage: ₹20 flat per executed order
// - STT: 0.15% on sell-side premium turnover (rounded to nearest rupee)
// - Exchange txn (NSE options): 0.03553% on premium turnover
// - SEBI turnover fee: ₹10 per crore (0.0001%)
// - Stamp duty: 0.003% on buy-side turnover
// - GST: 18% on (brokerage + exchange txn + SEBI)
func EstimateOptionCharges(transactionType string, price float64, quantity int) models.ChargesBreakdown {
	turnover := math.Max(0, price) * float64(max(0, quantity))
	brokerage := 20.0
	stt := 0.0
	stamp := 0.0
	if transactionType == "SELL" {
		stt = math.Round(turnover * 0.0015)
	} else {
		stamp = turnover * 0.00003
	}
	exch := turnover * 0.0003553
	sebi := turnover * 0.000001
	gst := (brokerage + exch + sebi) * 0.18
	total := brokerage + stt + exch + sebi + stamp + gst
	return models.ChargesBreakdown{
		Brokerage:   round2(brokerage),
		STT:         round2(stt),
		ExchangeTxn: round2(exch),
		SEBI:        round2(sebi),
		StampDuty:   round2(stamp),
		GST:         round2(gst),
		Total:       round2(total),
		Source:      "local-formula",
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
