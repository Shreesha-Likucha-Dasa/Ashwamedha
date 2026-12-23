package ai

import (
	"fmt"
	"math"
	"time"

	"kite-edge/internal/models"
)

// EvaluateMock produces deterministic, zero-cost RegimeDecision classifications
// for Historical Replay (--ai mock) and Synthetic Stress tests.
func EvaluateMock(snap *models.MarketSnapshot, now time.Time) models.RegimeDecision {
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

	// Hazard check: sudden VIX surge or extreme intraday crash.
	if vixRatio >= 1.28 || absMove >= 1.8 {
		return models.RegimeDecision{
			ID:              id,
			Timestamp:       now,
			Provider:        "mock",
			Model:           "deterministic-v1",
			Regime:          models.RegimeNoTradeHazard,
			Strategy:        models.StrategyS0,
			Direction:       "NEUTRAL",
			Conviction:      92,
			RiskMultiplier:  0.0,
			AllowNewEntries: false,
			Reasoning:       fmt.Sprintf("Volatility/drawdown hazard detected (VIX %.1f, %.1f%% vs open; spot %.2f%% vs open). Standing aside in S0 Cash and blocking new short-gamma entries.", snap.VIX, (vixRatio-1)*100, dayMovePct),
			KeyRisks:        []string{"Elevated gap/slippage risk", "Short option gamma spike", "Wider bid-ask spreads"},
			Fallback:        false,
			LatencyMs:       2,
		}
	}

	// Volatility expansion regime -> S2 Long Straddle.
	if vixRatio >= 1.08 && (aboveORB || belowORB) {
		dir := "BULLISH"
		if belowORB {
			dir = "BEARISH"
		}
		return models.RegimeDecision{
			ID:              id,
			Timestamp:       now,
			Provider:        "mock",
			Model:           "deterministic-v1",
			Regime:          models.RegimeVolExpansion,
			Strategy:        models.StrategyS2,
			Direction:       dir,
			Conviction:      76,
			RiskMultiplier:  0.5,
			AllowNewEntries: true,
			Reasoning:       fmt.Sprintf("VIX expanding (%.1f vs %.1f open) alongside ORB breakout at %.0f. Arming S2 Long Straddle at half size (0.5x) with strict time-stop.", snap.VIX, snap.VIXOpen, snap.Spot),
			KeyRisks:        []string{"Theta bleed if move stalls", "Post-spike IV crush"},
			Fallback:        false,
			LatencyMs:       3,
		}
	}

	// Clear directional breakout aligned with VWAP -> S3 Directional Spread.
	if aboveORB && snap.Spot > snap.VWAP+orbWidth*0.25 {
		return models.RegimeDecision{
			ID:              id,
			Timestamp:       now,
			Provider:        "mock",
			Model:           "deterministic-v1",
			Regime:          models.RegimeTrending,
			Strategy:        models.StrategyS3,
			Direction:       "BULLISH",
			Conviction:      74,
			RiskMultiplier:  1.0,
			AllowNewEntries: true,
			Reasoning:       fmt.Sprintf("Spot (%.1f) holding above ORB high (%.1f) and VWAP (%.1f). Arming S3 Bull Put Credit Spread.", snap.Spot, snap.ORBHigh, snap.VWAP),
			KeyRisks:        []string{"Mean-reversion pullback to VWAP", "Sudden intraday reversal"},
			Fallback:        false,
			LatencyMs:       2,
		}
	}
	if belowORB && snap.Spot < snap.VWAP-orbWidth*0.25 {
		return models.RegimeDecision{
			ID:              id,
			Timestamp:       now,
			Provider:        "mock",
			Model:           "deterministic-v1",
			Regime:          models.RegimeTrending,
			Strategy:        models.StrategyS3,
			Direction:       "BEARISH",
			Conviction:      74,
			RiskMultiplier:  1.0,
			AllowNewEntries: true,
			Reasoning:       fmt.Sprintf("Spot (%.1f) trading below ORB low (%.1f) and VWAP (%.1f). Arming S3 Bear Call Credit Spread.", snap.Spot, snap.ORBLow, snap.VWAP),
			KeyRisks:        []string{"Short-covering bounce", "Support near prior day close"},
			Fallback:        false,
			LatencyMs:       2,
		}
	}

	// Low/moderate volatility choppy range -> S1 Hedged Iron Fly.
	riskMult := 1.0
	if snap.VIX >= 16.5 {
		riskMult = 0.5
	}
	return models.RegimeDecision{
		ID:              id,
		Timestamp:       now,
		Provider:        "mock",
		Model:           "deterministic-v1",
		Regime:          models.RegimeRangeBound,
		Strategy:        models.StrategyS1,
		Direction:       "NEUTRAL",
		Conviction:      78,
		RiskMultiplier:  riskMult,
		AllowNewEntries: true,
		Reasoning:       fmt.Sprintf("Calm range-bound conditions (spot %.1f inside ORB %.1f–%.1f, VIX %.1f). Favoring S1 Hedged Iron Fly to collect theta with protective wings.", snap.Spot, snap.ORBLow, snap.ORBHigh, snap.VIX),
		KeyRisks:        []string{"Late-day breakout beyond wings", "Unexpected macro headline"},
		Fallback:        false,
		LatencyMs:       2,
	}
}

// SafeFallback returns fail-closed S0 Cash decision whenever an LLM call times out, returns 503, or outputs invalid JSON.
func SafeFallback(now time.Time, provider, model, errMsg string) models.RegimeDecision {
	return models.RegimeDecision{
		ID:              fmt.Sprintf("reg-fb-%d", now.UnixNano()),
		Timestamp:       now,
		Provider:        provider,
		Model:           model,
		Regime:          models.RegimeNoTradeHazard,
		Strategy:        models.StrategyS0,
		Direction:       "NEUTRAL",
		Conviction:      0,
		RiskMultiplier:  0.0,
		AllowNewEntries: false,
		Reasoning:       "AI supervisor unavailable or returned invalid JSON. Failing closed to S0 Cash (no new entries). Existing stop-losses and the Kill Switch remain active.",
		KeyRisks:        []string{"AI supervisor degraded", "Check API key, quota, or network"},
		Fallback:        true,
		RawError:        errMsg,
		LatencyMs:       0,
	}
}
