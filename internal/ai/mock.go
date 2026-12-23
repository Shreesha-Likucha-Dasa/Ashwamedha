package ai

import (
	"fmt"
	"math"
	"time"

	"kite-edge/internal/models"
)

func isEnabledStrat(enabled map[string]bool, id models.StrategyID) bool {
	if enabled == nil {
		return true
	}
	v, ok := enabled[string(id)]
	if !ok {
		return true
	}
	return v
}

func pickFirstEnabled(enabled map[string]bool, order ...models.StrategyID) models.StrategyID {
	for _, id := range order {
		if isEnabledStrat(enabled, id) {
			return id
		}
	}
	return models.StrategyS0
}

// EvaluateMock produces deterministic, zero-cost RegimeDecision classifications.
func EvaluateMock(snap *models.MarketSnapshot, now time.Time) models.RegimeDecision {
	return EvaluateMockWithEnabled(snap, nil, now)
}

// EvaluateMockWithEnabled maps macro regimes across enabled primary playbook strategies (P1-P5) first,
// falling back to enabled legacy S1-S3 only if no primary candidate is enabled, and S0 on hazard.
func EvaluateMockWithEnabled(snap *models.MarketSnapshot, enabled map[string]bool, now time.Time) models.RegimeDecision {
	id := fmt.Sprintf("reg-%d", now.UnixNano())
	if snap == nil {
		return SafeFallback(now, "mock", "deterministic-v1", "No market snapshot available")
	}

	vixRatio := 1.0
	if snap.VIXOpen > 0 {
		vixRatio = snap.VIX / snap.VIXOpen
	}
	dayMovePct := 0.0
	if snap.SpotOpen > 0 {
		dayMovePct = (snap.Spot - snap.SpotOpen) / snap.SpotOpen * 100.0
	}
	absMove := math.Abs(dayMovePct)
	orbWidth := math.Max(15, snap.ORBHigh-snap.ORBLow)
	aboveORB := snap.Spot > snap.ORBHigh
	belowORB := snap.Spot < snap.ORBLow
	td := snap.TradingDTE
	if td <= 0 {
		td = snap.DTE
	}

	// Hazard check: sudden VIX surge or extreme intraday crash.
	if vixRatio >= 1.28 || absMove >= 1.8 {
		return models.RegimeDecision{
			ID: id, Timestamp: now, Provider: "mock", Model: "deterministic-v1",
			Regime: models.RegimeNoTradeHazard, Strategy: models.StrategyS0, Direction: "NEUTRAL",
			Conviction: 92, RiskMultiplier: 0.0, AllowNewEntries: false,
			Reasoning: fmt.Sprintf("Volatility/drawdown hazard detected (VIX %.1f, %.1f%% vs open; spot %.2f%% vs open). Standing aside in S0 Cash and blocking new entries.", snap.VIX, (vixRatio-1)*100, dayMovePct),
			KeyRisks:  []string{"Elevated gap/slippage risk", "Short option gamma spike", "Wider bid-ask spreads"},
			LatencyMs: 2,
		}
	}

	// Volatility expansion -> primary P2/P5/P3 -> fallback S2 -> S0.
	if vixRatio >= 1.08 && (aboveORB || belowORB) {
		dir := "BULLISH"
		if belowORB {
			dir = "BEARISH"
		}
		strat := pickFirstEnabled(enabled, models.StrategyP2, models.StrategyP5, models.StrategyP3, models.StrategyS2)
		if td <= 7 && isEnabledStrat(enabled, models.StrategyP3) && dir == "BULLISH" {
			strat = models.StrategyP3
		}
		return models.RegimeDecision{
			ID: id, Timestamp: now, Provider: "mock", Model: "deterministic-v1",
			Regime: models.RegimeVolExpansion, Strategy: strat, Direction: dir,
			Conviction: 76, RiskMultiplier: 0.5, AllowNewEntries: strat != models.StrategyS0,
			Reasoning: fmt.Sprintf("VIX expanding (%.1f vs %.1f open) alongside ORB breakout at %.0f. Macro regime favors %s at 0.5x risk scale.", snap.VIX, snap.VIXOpen, snap.Spot, strat),
			KeyRisks:  []string{"Theta bleed if move stalls", "Post-spike IV crush"},
			LatencyMs: 3,
		}
	}

	// Clear directional breakout aligned with VWAP -> primary P3/P4/P2 -> fallback S3 -> S0.
	if aboveORB && snap.Spot > snap.VWAP+orbWidth*0.25 {
		strat := pickFirstEnabled(enabled, models.StrategyP3, models.StrategyP2, models.StrategyS3)
		if td > 7 && isEnabledStrat(enabled, models.StrategyP2) {
			strat = models.StrategyP2
		}
		return models.RegimeDecision{
			ID: id, Timestamp: now, Provider: "mock", Model: "deterministic-v1",
			Regime: models.RegimeTrending, Strategy: strat, Direction: "BULLISH",
			Conviction: 74, RiskMultiplier: 1.0, AllowNewEntries: strat != models.StrategyS0,
			Reasoning: fmt.Sprintf("Spot (%.1f) holding above ORB high (%.1f) and VWAP (%.1f). Bullish trending regime favors %s.", snap.Spot, snap.ORBHigh, snap.VWAP, strat),
			KeyRisks:  []string{"Mean-reversion pullback to VWAP", "Sudden intraday reversal"},
			LatencyMs: 2,
		}
	}
	if belowORB && snap.Spot < snap.VWAP-orbWidth*0.25 {
		strat := pickFirstEnabled(enabled, models.StrategyP4, models.StrategyP2, models.StrategyS3)
		if td > 7 && isEnabledStrat(enabled, models.StrategyP2) {
			strat = models.StrategyP2
		}
		return models.RegimeDecision{
			ID: id, Timestamp: now, Provider: "mock", Model: "deterministic-v1",
			Regime: models.RegimeTrending, Strategy: strat, Direction: "BEARISH",
			Conviction: 74, RiskMultiplier: 1.0, AllowNewEntries: strat != models.StrategyS0,
			Reasoning: fmt.Sprintf("Spot (%.1f) trading below ORB low (%.1f) and VWAP (%.1f). Bearish trending regime favors %s.", snap.Spot, snap.ORBLow, snap.VWAP, strat),
			KeyRisks:  []string{"Short-covering bounce", "Support near prior day close"},
			LatencyMs: 2,
		}
	}

	// Calm / range-bound -> primary P1 (7-DTE) / P5 (DTE-20) / P4 -> fallback S1 -> S0.
	riskMult := 1.0
	if snap.VIX >= 16.5 {
		riskMult = 0.5
	}
	var strat models.StrategyID
	if td <= 7 {
		strat = pickFirstEnabled(enabled, models.StrategyP1, models.StrategyP4, models.StrategyS1)
	} else if td >= 16 && td <= 24 {
		strat = pickFirstEnabled(enabled, models.StrategyP5, models.StrategyP2, models.StrategyS1)
	} else {
		strat = pickFirstEnabled(enabled, models.StrategyP2, models.StrategyP1, models.StrategyS1)
	}
	return models.RegimeDecision{
		ID: id, Timestamp: now, Provider: "mock", Model: "deterministic-v1",
		Regime: models.RegimeRangeBound, Strategy: strat, Direction: "NEUTRAL",
		Conviction: 78, RiskMultiplier: riskMult, AllowNewEntries: strat != models.StrategyS0,
		Reasoning: fmt.Sprintf("Calm range-bound conditions (spot %.1f inside ORB %.1f–%.1f, VIX %.1f, E-%d). Macro regime favors %s.", snap.Spot, snap.ORBLow, snap.ORBHigh, snap.VIX, td, strat),
		KeyRisks:  []string{"Late-day breakout beyond range", "Unexpected macro headline"},
		LatencyMs: 2,
	}
}

// SafeFallback returns fail-closed S0 Cash decision whenever an LLM call times out, returns 503, or outputs invalid JSON.
func SafeFallback(now time.Time, provider, model, errMsg string) models.RegimeDecision {
	return models.RegimeDecision{
		ID: fmt.Sprintf("reg-fb-%d", now.UnixNano()), Timestamp: now, Provider: provider, Model: model,
		Regime: models.RegimeNoTradeHazard, Strategy: models.StrategyS0, Direction: "NEUTRAL",
		Conviction: 0, RiskMultiplier: 0.0, AllowNewEntries: false,
		Reasoning: "AI supervisor unavailable or returned invalid JSON. Failing closed to S0 Cash (no new entries). Existing stop-losses and the Kill Switch remain active.",
		KeyRisks:  []string{"AI supervisor degraded", "Check API key, quota, or network"},
		Fallback:  true, RawError: errMsg, LatencyMs: 0,
	}
}
