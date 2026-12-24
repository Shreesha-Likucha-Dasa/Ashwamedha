package scanner

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"kite-edge/internal/feed"
	"kite-edge/internal/instruments"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// SpotMetrics holds local quant indicators derived from a Stage-1 batched spot quote sweep.
type SpotMetrics struct {
	Info             models.InstrumentInfo
	Spot             float64
	Open             float64
	High             float64
	Low              float64
	Close            float64
	VWAP             float64
	ORBHigh          float64
	ORBLow           float64
	Trend7DPct       float64
	VIX              float64
	TrendAlignPct    float64
	CompressionRatio float64
	Expiry           string
	DTE              int
	TradingDTE       int
}

// Stage2Input carries the Stage-2 option quotes + 5-level depth for one Top-K candidate.
type Stage2Input struct {
	Metrics SpotMetrics
	CE      *models.OptionQuote
	PE      *models.OptionQuote
}

// Stage1Sweep scores the entire NIFTY 50 + Index universe locally from ONE batched spot+VIX map.
// Zero time.Now() calls; strictly deterministic.
func Stage1Sweep(
	now time.Time,
	spotQuotes map[string]models.Quote,
	cfg models.Settings,
	product models.ProductType,
	regimeHint models.RegimeLabel,
	topK int,
) []SpotMetrics {
	if topK <= 0 {
		topK = 5
	}
	vix := 14.0
	if vq, ok := spotQuotes["NSE:INDIA VIX"]; ok && vq.LTP > 0 {
		vix = vq.LTP
	}
	banSet := make(map[string]bool, len(cfg.FnOBanList))
	for _, b := range cfg.FnOBanList {
		if norm := strings.ToUpper(strings.TrimSpace(b)); norm != "" {
			banSet[norm] = true
		}
	}

	cands := make([]SpotMetrics, 0, len(instruments.All))
	for _, info := range instruments.All {
		if banSet[info.Symbol] {
			continue
		}
		q, ok := spotQuotes[info.SpotInstrument]
		if !ok || q.LTP <= 0 {
			continue
		}
		open := q.Open
		if open <= 0 {
			open = q.LTP
		}
		hi := math.Max(q.High, q.LTP)
		lo := q.Low
		if lo <= 0 {
			lo = q.LTP
		}
		prev := q.Close
		if prev <= 0 {
			prev = open
		}
		trendPct := (q.LTP - prev) / prev * 100.0
		rangePct := (hi - lo) / q.LTP * 100.0
		// Compression ratio: tighter intraday range -> higher compression score for breakout strategies.
		compression := math.Max(0, math.Min(1.0, 1.0-(rangePct/3.5)))
		exp, dte := feed.NextExpiryForStrategy(now, info.Symbol, cfg.ExpiryMode, product, cfg.NRMLMinDTEExit, cfg.UseMonthlyExpiryForP1P4)
		td := risk.TradingDaysToExpiry(now, exp)

		cands = append(cands, SpotMetrics{
			Info:             info,
			Spot:             q.LTP,
			Open:             open,
			High:             hi,
			Low:              lo,
			Close:            prev,
			VIX:              vix,
			TrendAlignPct:    round2(trendPct),
			CompressionRatio: round2(compression),
			Expiry:           exp,
			DTE:              dte,
			TradingDTE:       td,
		})
	}

	sort.Slice(cands, func(i, j int) bool {
		si := stage1QuickScore(cands[i], regimeHint)
		sj := stage1QuickScore(cands[j], regimeHint)
		if si != sj {
			return si > sj
		}
		return cands[i].Info.Symbol < cands[j].Info.Symbol
	})

	if len(cands) > topK {
		cands = cands[:topK]
	}
	return cands
}

func stage1QuickScore(m SpotMetrics, regime models.RegimeLabel) float64 {
	score := 50.0
	if m.Info.Symbol == "NIFTY" {
		score += 18.0 // Weekly liquidity bonus
	} else if m.Info.Category == "INDEX" {
		score += 12.0
	}
	if m.TradingDTE >= 2 && m.TradingDTE <= 7 {
		score += 14.0 // 7-DTE sweet spot
	} else if m.TradingDTE >= 16 && m.TradingDTE <= 24 {
		score += 12.0 // CFG_120251 DTE-20 sweet spot
	} else if m.TradingDTE >= 8 {
		score += 8.0 // Non-7-DTE P2/S3 eligible window
	}
	switch regime {
	case models.RegimeTrending:
		score += math.Min(15.0, math.Abs(m.TrendAlignPct)*6.0)
	case models.RegimeVolExpansion:
		score += m.CompressionRatio * 14.0
	default:
		score += m.CompressionRatio * 10.0
	}
	return score
}

// RankStage2 evaluates every eligible (Underlying, Strategy) pair across Stage-2 option depth quotes,
// applying side-aware Physical Delivery cutoffs, the 5-level Depth & LTP Deviation Guard,
// Phoenix Pre-Flight Margin Budgeting, and the minimum conviction score threshold.
func RankStage2(
	now time.Time,
	inputs []Stage2Input,
	cfg models.Settings,
	regime models.RegimeLabel,
	availableFundsINR float64,
) []models.ScannerCandidate {
	results := make([]models.ScannerCandidate, 0, len(inputs)*5)
	minScore := cfg.MinScannerScore
	if minScore <= 0 {
		minScore = 68
	}

	isEnabled := func(id models.StrategyID) bool {
		if cfg.EnabledStrategies == nil {
			return true
		}
		v, ok := cfg.EnabledStrategies[string(id)]
		if !ok {
			return id != models.StrategyS0
		}
		return v
	}

	evalOrder := []models.StrategyID{
		models.StrategyP1, models.StrategyP2, models.StrategyP3, models.StrategyP4, models.StrategyP5,
		models.StrategyS1, models.StrategyS2, models.StrategyS3,
	}

	for _, inp := range inputs {
		m := inp.Metrics
		isStock := m.Info.Category == "STOCK"
		lot := m.Info.DefaultLotSize
		if lot <= 0 {
			lot = 65
		}
		qty := max(1, cfg.BaseLots) * lot

		for _, sid := range evalOrder {
			if !isEnabled(sid) {
				continue
			}
			cand := evaluatePair(now, m, inp.CE, inp.PE, sid, isStock, qty, cfg, regime, availableFundsINR, minScore)
			if cand != nil {
				results = append(results, *cand)
			}
		}
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].Eligible != results[j].Eligible {
			return results[i].Eligible
		}
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if results[i].Underlying != results[j].Underlying {
			return results[i].Underlying < results[j].Underlying
		}
		return results[i].Strategy < results[j].Strategy
	})

	for i := range results {
		results[i].Rank = i + 1
	}
	return results
}

func evaluatePair(
	now time.Time,
	m SpotMetrics,
	ce, pe *models.OptionQuote,
	sid models.StrategyID,
	isStock bool,
	qty int,
	cfg models.Settings,
	regime models.RegimeLabel,
	availableFundsINR float64,
	minScore int,
) *models.ScannerCandidate {
	sideForDelivery := "BUY"
	needsCE, needsPE := true, true
	baseScore := 55

	switch sid {
	case models.StrategyP1:
		sideForDelivery = "SELL"
		if !risk.InEntryDTEWindow(models.StrategyP1, isStock, m.TradingDTE, m.Info.Symbol) {
			return nil
		}
		baseScore = 70
		if m.Info.Symbol == "NIFTY" {
			baseScore += 8
		}
		if m.VIX >= 12.5 && m.VIX <= 18.5 {
			baseScore += 6
		}
		if regime == models.RegimeRangeBound {
			baseScore += 8
		} else if regime == models.RegimeNoTradeHazard {
			baseScore -= 25
		}

	case models.StrategyP2:
		sideForDelivery = "BUY"
		if isStock && m.TradingDTE <= 7 {
			return nil // Non-7-DTE primary role for monthly stocks
		}
		baseScore = 66
		baseScore += int(m.CompressionRatio * 14)
		if m.VIX <= 16.0 {
			baseScore += 6
		}
		if regime == models.RegimeVolExpansion {
			baseScore += 12
		} else if regime == models.RegimeNoTradeHazard {
			baseScore -= 20
		}

	case models.StrategyP3:
		sideForDelivery = "BUY"
		needsPE = false
		if !risk.InEntryDTEWindow(models.StrategyP3, isStock, m.TradingDTE, m.Info.Symbol) {
			return nil
		}
		baseScore = 76
		if m.TrendAlignPct > 0.2 {
			baseScore += 12
		}
		if regime == models.RegimeTrending {
			baseScore += 8
		}

	case models.StrategyP4:
		sideForDelivery = "SELL"
		needsPE = false
		if !risk.InEntryDTEWindow(models.StrategyP4, isStock, m.TradingDTE, m.Info.Symbol) {
			return nil
		}
		baseScore = 82
		if m.TrendAlignPct < -0.1 {
			baseScore += 12
		}
		if regime == models.RegimeTrending || regime == models.RegimeRangeBound {
			baseScore += 7
		}

	case models.StrategyP5:
		sideForDelivery = "BUY"
		if m.TradingDTE < 16 || m.TradingDTE > 24 {
			return nil
		}
		baseScore = 72
		if regime == models.RegimeVolExpansion || regime == models.RegimeRangeBound {
			baseScore += 8
		}

	case models.StrategyS1:
		sideForDelivery = "SELL"
		baseScore = 60
		if regime == models.RegimeRangeBound {
			baseScore += 10
		}

	case models.StrategyS2:
		sideForDelivery = "BUY"
		baseScore = 58
		if regime == models.RegimeVolExpansion {
			baseScore += 12
		}

	case models.StrategyS3:
		sideForDelivery = "SELL"
		needsPE = m.TrendAlignPct >= 0
		needsCE = m.TrendAlignPct < 0
		baseScore = 60
		if math.Abs(m.TrendAlignPct) > 0.35 {
			baseScore += 10
		}
		if regime == models.RegimeTrending {
			baseScore += 10
		}
	default:
		return nil
	}

	cand := &models.ScannerCandidate{
		Underlying:       m.Info.Symbol,
		Category:         m.Info.Category,
		Strategy:         sid,
		Score:            max(0, min(100, baseScore)),
		Spot:             round2(m.Spot),
		Expiry:           m.Expiry,
		DTE:              m.DTE,
		TradingDTE:       m.TradingDTE,
		EDayLabel:        fmt.Sprintf("E-%d", max(0, m.TradingDTE)),
		TrendAlignPct:    m.TrendAlignPct,
		CompressionRatio: m.CompressionRatio,
	}

	// 1. Side-aware Physical Delivery Cutoff guard.
	dv := risk.CheckDelivery(now, isStock, sideForDelivery, m.Expiry, cfg)
	cand.DeliveryStatus = dv.Reason
	if !dv.AllowEntry {
		cand.Eligible = false
		cand.Reason = dv.Reason
		return cand
	}

	// 2. Stage-2 Option quote & 5-level Depth / LTP Deviation guard.
	maxSpread := 0.0
	maxDev := 0.0
	checkLeg := func(q *models.OptionQuote, legSide string) (bool, string) {
		if q == nil {
			return false, "Missing Stage-2 option quote"
		}
		lr := risk.CheckEntryLiquidity(*q, legSide, qty, isStock, cfg)
		if lr.SpreadPct > maxSpread {
			maxSpread = lr.SpreadPct
		}
		if lr.LTPDevPct > maxDev {
			maxDev = lr.LTPDevPct
		}
		if !lr.Allowed {
			return false, lr.Reason
		}
		return true, ""
	}
	orderSide := sideForDelivery
	if needsCE {
		if ok, reason := checkLeg(ce, orderSide); !ok {
			cand.SpreadPct = maxSpread
			cand.LTPDevPct = maxDev
			cand.Eligible = false
			cand.Reason = reason
			return cand
		}
	}
	if needsPE {
		if ok, reason := checkLeg(pe, orderSide); !ok {
			cand.SpreadPct = maxSpread
			cand.LTPDevPct = maxDev
			cand.Eligible = false
			cand.Reason = reason
			return cand
		}
	}
	cand.SpreadPct = round2(maxSpread)
	cand.LTPDevPct = round2(maxDev)

	// 3. P5 CFG_120251 cost band [2.0%, 4.0%] + min leg volume gate.
	if sid == models.StrategyP5 && ce != nil && pe != nil && m.Spot > 0 {
		costPct := (ce.Ask + pe.Ask) / m.Spot * 100.0
		cand.CostPct = round2(costPct)
		if costPct < cfg.P5CostPctMin || costPct > cfg.P5CostPctMax {
			cand.Eligible = false
			cand.Reason = fmt.Sprintf("Cost %.2f%% outside [%.1f–%.1f%%] gate", costPct, cfg.P5CostPctMin, cfg.P5CostPctMax)
			return cand
		}
		if cfg.P5MinLegVolume > 0 && (ce.Volume > 0 || pe.Volume > 0) &&
			(ce.Volume < int64(cfg.P5MinLegVolume) || pe.Volume < int64(cfg.P5MinLegVolume)) {
			cand.Eligible = false
			cand.Reason = fmt.Sprintf("Leg volume below %d (CE=%d PE=%d)", cfg.P5MinLegVolume, ce.Volume, pe.Volume)
			return cand
		}
		// Prefer cheaper vol inside [2.0%, 4.0%].
		if costPct <= 3.0 {
			cand.Score = min(100, cand.Score+8)
		}
	}

	// 4. Phoenix Pre-Flight Margin & Round Budgeter.
	basePrem := 0.0
	if ce != nil {
		if orderSide == "BUY" {
			basePrem += ce.Ask
		} else {
			basePrem += ce.Bid
		}
	}
	if needsPE && pe != nil {
		if orderSide == "BUY" {
			basePrem += pe.Ask
		} else {
			basePrem += pe.Bid
		}
	}
	if risk.IsLongDebitStrategy(sid) {
		debit := round2(basePrem * float64(qty))
		if ok, reason := risk.CheckMaxSingleDebit(sid, debit, cfg.MarginCapitalINR, cfg.MaxSingleDebitPct); !ok {
			cand.RequiredMarginINR = debit
			cand.Eligible = false
			cand.Reason = reason
			return cand
		}
	}
	if models.IsPhoenixStrategy(sid) {
		slPct := 0.40
		if sid == models.StrategyP2 {
			slPct = 0.50
		}
		plan := risk.PlanPhoenixBudget(sid, m.Info.Symbol, m.Spot, m.Info.DefaultLotSize, cfg.BaseLots, basePrem, slPct, 0, availableFundsINR, cfg)
		cand.RequiredMarginINR = plan.RequiredReserveINR
		cand.PhoenixRoundsPlanned = plan.RoundsPlanned
		if !plan.Allowed {
			cand.Eligible = false
			cand.Reason = plan.Reason
			return cand
		}
		cand.Reason = plan.Reason
	} else {
		req := risk.EstimateStrategyMargin(sid, isStock, m.Spot, qty, cfg.BaseLots, basePrem*float64(qty))
		cand.RequiredMarginINR = req
		if req > availableFundsINR {
			cand.Eligible = false
			cand.Reason = fmt.Sprintf("Margin ₹%.0f exceeds available ₹%.0f", req, availableFundsINR)
			return cand
		}
		cand.Reason = fmt.Sprintf("Score %d • %s • spread %.2f%%", cand.Score, cand.EDayLabel, cand.SpreadPct)
	}

	if cand.Score < minScore {
		cand.Eligible = false
		cand.Reason = fmt.Sprintf("Score %d < min_scanner_score (%d) — standing aside", cand.Score, minScore)
		return cand
	}

	cand.Eligible = true
	return cand
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
