package charges

import (
	"math"

	"kite-edge/internal/models"
)

// EstimateOptionCharges calculates realistic Zerodha NFO options charges locally
// (used in Replay/Stress modes and as fallback when offline).
//
// Schedule (NFO Options, Zerodha standard rates):
// - Brokerage: ₹20 flat per executed order
// - STT: 0.1% on sell-side premium turnover
// - Exchange txn (NSE options): 0.03503% on turnover
// - SEBI turnover fee: ₹10 per crore (0.0001%)
// - Stamp duty: 0.003% on buy-side turnover
// - GST: 18% on (brokerage + exchange txn + SEBI)
func EstimateOptionCharges(transactionType string, price float64, quantity int) models.ChargesBreakdown {
	turnover := math.Max(0, price) * float64(max(0, quantity))
	brokerage := 20.0
	stt := 0.0
	stamp := 0.0
	if transactionType == "SELL" {
		stt = turnover * 0.001
	} else {
		stamp = turnover * 0.00003
	}
	exch := turnover * 0.0003503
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
