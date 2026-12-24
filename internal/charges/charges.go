package charges

import (
	"math"

	"kite-edge/internal/models"
)

// EstimateOptionCharges calculates realistic Zerodha NFO options charges locally,
// matching zerodha_charges.py from Shreesha-Likucha-Dasa/trading-strategies exactly:
// - Brokerage: ₹20 flat per executed order (₹0 exit brokerage when expired worthless <= 0.05)
// - STT: 0.15% on sell-side premium turnover (unrounded to match zerodha_charges.py)
// - Exchange txn (NSE options): 0.03503% on premium turnover
// - IPFT (NSE Investor Protection Fund): 0.0005% (₹50 per crore) on premium turnover
// - SEBI turnover fee: ₹10 per crore (0.0001%)
// - Stamp duty: 0.003% on buy-side turnover
// - GST: 18% on (brokerage + exchange txn + IPFT + SEBI)
func EstimateOptionCharges(transactionType string, price float64, quantity int) models.ChargesBreakdown {
	return EstimateOptionLegCharges(transactionType, price, quantity, false)
}

// EstimateOptionLegCharges matches zerodha_charges.py for one option order, waiving the ₹20
// brokerage order fee when expiredWorthless is true (option settled at <= ₹0.05 on expiry day).
func EstimateOptionLegCharges(transactionType string, price float64, quantity int, expiredWorthless bool) models.ChargesBreakdown {
	turnover := math.Max(0, price) * float64(max(0, quantity))
	brokerage := 20.0
	if expiredWorthless {
		brokerage = 0.0
	}
	stt := 0.0
	stamp := 0.0
	if transactionType == "SELL" {
		stt = turnover * 0.0015
	} else {
		stamp = turnover * 0.00003
	}
	exch := turnover * 0.0003503
	ipft := turnover * 0.000005
	sebi := turnover * 0.000001
	gst := (brokerage + exch + ipft + sebi) * 0.18
	total := brokerage + stt + exch + ipft + sebi + stamp + gst
	return models.ChargesBreakdown{
		Brokerage:   round2(brokerage),
		STT:         round2(stt),
		ExchangeTxn: round2(exch),
		IPFT:        round2(ipft),
		SEBI:        round2(sebi),
		StampDuty:   round2(stamp),
		GST:         round2(gst),
		Total:       round2(total),
		Source:      "local-formula",
	}
}

// EstimateOptionLegChargesExact returns unrounded floating-point total matching zerodha_charges.py
// multi-leg summation (used in parity audits where summing unrounded components avoids ₹0.01 drift).
func EstimateOptionLegChargesExact(transactionType string, price float64, quantity int, expiredWorthless bool) float64 {
	turnover := math.Max(0, price) * float64(max(0, quantity))
	brokerage := 20.0
	if expiredWorthless {
		brokerage = 0.0
	}
	stt := 0.0
	stamp := 0.0
	if transactionType == "SELL" {
		stt = turnover * 0.0015
	} else {
		stamp = turnover * 0.00003
	}
	exch := turnover * 0.0003503
	ipft := turnover * 0.000005
	sebi := turnover * 0.000001
	gst := (brokerage + exch + ipft + sebi) * 0.18
	return brokerage + stt + exch + ipft + sebi + stamp + gst
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
