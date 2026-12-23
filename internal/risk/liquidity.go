package risk

import (
	"fmt"
	"math"

	"kite-edge/internal/models"
)

// LiquidityResult reports 5-level order-book spread, sweep depth, LTP deviation, and capped limit price.
type LiquidityResult struct {
	Allowed      bool
	SpreadPct    float64
	SweepPrice   float64
	LTPDevPct    float64
	CappedLimit  float64
	DepthQtyL1L3 int
	Reason       string
}

// SnapTick05 snaps any NSE option price to the official ₹0.05 tick size, floored at ₹0.05.
func SnapTick05(price float64) float64 {
	if price <= 0.05 {
		return 0.05
	}
	return math.Round(math.Round(price/0.05)*0.05*100) / 100
}

// CheckEntryLiquidity enforces the 5-level depth and LTP deviation guard before EVERY new entry order.
// Rules:
//  1. Top-of-book depth must exist and Bid-Ask spread % <= max_spread_pct (1.5% index, 2.5% stock).
//  2. Cumulative quantity across levels 1-3 must cover the full order quantity.
//  3. Sweep price deviation vs LTP must be <= max_ltp_dev_pct (default 2.0%).
//  4. Returns capped LIMIT price snapped to 0.05 tick.
func CheckEntryLiquidity(q models.OptionQuote, side string, qty int, isStock bool, cfg models.Settings) LiquidityResult {
	if qty <= 0 {
		return LiquidityResult{Allowed: false, Reason: "Invalid order quantity"}
	}
	maxSpread := cfg.MaxSpreadPctIndex
	if maxSpread <= 0 {
		maxSpread = 1.5
	}
	if isStock {
		maxSpread = cfg.MaxSpreadPctStock
		if maxSpread <= 0 {
			maxSpread = 2.5
		}
	}
	maxDev := cfg.MaxLTPDevPct
	if maxDev <= 0 {
		maxDev = 2.0
	}
	minLTP := cfg.MinOptionLTP
	if minLTP <= 0 {
		minLTP = 1.50
	}
	maxCheapSpread := cfg.MaxCheapSpreadPts
	if maxCheapSpread <= 0 {
		maxCheapSpread = 0.25
	}

	buyLevels := q.BuyDepth
	sellLevels := q.SellDepth
	// Fallback only if top Bid/Ask populated without explicit depth slice (e.g. minimal unit test quotes).
	if len(buyLevels) == 0 && len(sellLevels) == 0 {
		return LiquidityResult{Allowed: false, Reason: fmt.Sprintf("Empty order-book depth for %s", q.Tradingsymbol)}
	}
	if len(buyLevels) == 0 || len(sellLevels) == 0 || buyLevels[0].Price <= 0 || sellLevels[0].Price <= 0 {
		return LiquidityResult{Allowed: false, Reason: fmt.Sprintf("Empty top-of-book bid/ask depth for %s", q.Tradingsymbol)}
	}
	bestBid := buyLevels[0].Price
	bestAsk := sellLevels[0].Price
	if bestAsk < bestBid {
		return LiquidityResult{Allowed: false, Reason: fmt.Sprintf("Crossed/invalid book for %s (bid %.2f > ask %.2f)", q.Tradingsymbol, bestBid, bestAsk)}
	}
	mid := (bestBid + bestAsk) / 2.0
	if mid <= 0 {
		return LiquidityResult{Allowed: false, Reason: "Invalid mid price"}
	}
	refLTP := q.LTP
	if refLTP <= 0 {
		refLTP = mid
	}
	if refLTP < minLTP {
		return LiquidityResult{
			Allowed: false,
			Reason:  fmt.Sprintf("Option LTP ₹%.2f below min_option_ltp ₹%.2f (%s)", refLTP, minLTP, q.Tradingsymbol),
		}
	}
	spreadPts := bestAsk - bestBid
	spreadPct := spreadPts / mid * 100.0
	// Tick-aware low-premium exception: on cheap options (LTP < ₹15), a 2-tick NSE spread (₹0.10–₹0.25)
	// is mathematically 5–10%, so allow it when absolute spread <= max_cheap_spread_pts.
	cheapOK := refLTP < 15.0 && spreadPts <= maxCheapSpread+1e-9
	if spreadPct > maxSpread && !cheapOK {
		return LiquidityResult{
			Allowed:   false,
			SpreadPct: round2(spreadPct),
			Reason:    fmt.Sprintf("Spread %.2f%% exceeds limit %.2f%% (%s)", spreadPct, maxSpread, q.Tradingsymbol),
		}
	}

	levels := sellLevels
	if side == "SELL" {
		levels = buyLevels
	}
	maxL := min(3, len(levels))
	cumQty := 0
	sweepPrice := 0.0
	for i := 0; i < maxL; i++ {
		if levels[i].Price <= 0 || levels[i].Quantity <= 0 {
			continue
		}
		cumQty += levels[i].Quantity
		sweepPrice = levels[i].Price
		if cumQty >= qty {
			break
		}
	}
	if cumQty < qty {
		return LiquidityResult{
			Allowed:      false,
			SpreadPct:    round2(spreadPct),
			DepthQtyL1L3: cumQty,
			Reason:       fmt.Sprintf("Shallow L1-L3 book (%d < %d qty) for %s", cumQty, qty, q.Tradingsymbol),
		}
	}

	ltp := q.LTP
	if ltp <= 0 {
		ltp = mid
	}
	var devPct float64
	var capped float64
	if side == "BUY" {
		devPct = (sweepPrice - ltp) / ltp * 100.0
		capped = math.Min(sweepPrice, ltp*(1.0+maxDev/100.0))
	} else {
		devPct = (ltp - sweepPrice) / ltp * 100.0
		capped = math.Max(sweepPrice, ltp*(1.0-maxDev/100.0))
	}
	if devPct > maxDev {
		return LiquidityResult{
			Allowed:      false,
			SpreadPct:    round2(spreadPct),
			SweepPrice:   round2(sweepPrice),
			LTPDevPct:    round2(devPct),
			DepthQtyL1L3: cumQty,
			Reason:       fmt.Sprintf("LTP deviation %.2f%% exceeds %.2f%% (sweep %.2f vs LTP %.2f)", devPct, maxDev, sweepPrice, ltp),
		}
	}

	return LiquidityResult{
		Allowed:      true,
		SpreadPct:    round2(spreadPct),
		SweepPrice:   round2(sweepPrice),
		LTPDevPct:    round2(math.Max(0, devPct)),
		CappedLimit:  SnapTick05(capped),
		DepthQtyL1L3: cumQty,
		Reason:       "Depth & LTP deviation OK",
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
