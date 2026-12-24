package risk

import (
	"fmt"
	"math"
	"strings"

	"kite-edge/internal/models"
)

// EstimateStrategyMargin is the single shared margin formula used by BOTH scanner.RankStage2
// and engine.estimateRequiredMargin / marginUsedLocked (eliminating scanner-vs-engine mismatch).
// In live-dry mode, callers still prefer Zerodha's real `kite --json margins basket` total.
func EstimateStrategyMargin(strat models.StrategyID, isStock bool, spot float64, qty, lots int, debitPremium float64) float64 {
	if lots <= 0 {
		lots = 1
	}
	if qty <= 0 {
		qty = lots * 65
	}
	notional := math.Max(0, spot) * float64(qty)

	switch strat {
	case models.StrategyP1:
		pct := 0.14
		if isStock {
			pct = 0.18
		}
		return round2(math.Max(float64(lots)*45000, notional*pct))
	case models.StrategyP4:
		pct := 0.11
		if isStock {
			pct = 0.14
		}
		return round2(math.Max(float64(lots)*30000, notional*pct))
	case models.StrategyS1:
		pct := 0.04
		if isStock {
			pct = 0.06
		}
		return round2(math.Max(float64(lots)*25000, notional*pct))
	case models.StrategyS3:
		pct := 0.025
		if isStock {
			pct = 0.04
		}
		return round2(math.Max(float64(lots)*20000, notional*pct))
	case models.StrategyP2, models.StrategyP3, models.StrategyP5, models.StrategyS2:
		return round2(math.Max(0, debitPremium))
	default:
		return 0
	}
}

// EstimateRecoveryShortMargin reserves margin for a P2/P3 recovery, whose legs are naked shorts rather
// than a paid debit. A strangle uses the two-leg short estimate, a single leg the one-leg estimate.
func EstimateRecoveryShortMargin(isStock bool, spot float64, qty, lots, shortLegs int) float64 {
	strat := models.StrategyP4
	if shortLegs >= 2 {
		strat = models.StrategyP1
	}
	return EstimateStrategyMargin(strat, isStock, spot, qty, lots, 0)
}

// IsLongDebitStrategy returns true for strategies whose capital risk is defined by net option debit paid.
func IsLongDebitStrategy(strat models.StrategyID) bool {
	return strat == models.StrategyP2 || strat == models.StrategyP3 || strat == models.StrategyP5 || strat == models.StrategyS2
}

// CheckMaxSingleDebit enforces max_single_debit_pct on long debit baskets (P2, P3, P5, S2).
func CheckMaxSingleDebit(strat models.StrategyID, debit, equityINR, maxPct float64) (allowed bool, reason string) {
	if !IsLongDebitStrategy(strat) || maxPct <= 0 || equityINR <= 0 {
		return true, ""
	}
	capAmt := equityINR * (maxPct / 100.0)
	if debit > capAmt+0.01 {
		return false, fmt.Sprintf("Debit ₹%s exceeds max_single_debit_pct %.0f%% of ₹%s", formatIndianInt(debit), maxPct, formatIndianInt(equityINR))
	}
	return true, ""
}

// formatIndianInt formats rounded rupee amounts with Indian digit grouping (e.g. 200000 -> "2,00,000").
func formatIndianInt(v float64) string {
	n := int64(math.Round(math.Abs(v)))
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	last3 := s[len(s)-3:]
	rest := s[:len(s)-3]
	var parts []string
	for len(rest) > 2 {
		parts = append([]string{rest[len(rest)-2:]}, parts...)
		rest = rest[:len(rest)-2]
	}
	if rest != "" {
		parts = append([]string{rest}, parts...)
	}
	return strings.Join(parts, ",") + "," + last3
}
