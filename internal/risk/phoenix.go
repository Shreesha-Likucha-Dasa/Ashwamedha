package risk

import (
	"fmt"
	"math"

	"kite-edge/internal/models"
)

// PhoenixBudgetPlan describes the pre-flight capital-safe sizing for a Phoenix recovery cycle.
// Stop-loss percentages are NEVER widened or distorted; only rounds and/or lots downscale.
type PhoenixBudgetPlan struct {
	Allowed             bool    `json:"allowed"`
	RoundsOriginal      int     `json:"rounds_original"`
	RoundsPlanned       int     `json:"rounds_planned"`
	LotsPlanned         int     `json:"lots_planned"`
	PeakMarginINR       float64 `json:"peak_margin_inr"`
	PlannedCumSLLossINR float64 `json:"planned_cum_sl_loss_inr"`
	RequiredReserveINR  float64 `json:"required_reserve_inr"`
	MaxAllowedLossINR   float64 `json:"max_allowed_loss_inr"`
	Reason              string  `json:"reason"`
}

// PlanPhoenixBudget verifies worst-case full-cycle capital before Round 1 (and subsequent rounds).
// Formula:
//
//	RequiredReserve = PeakMargin(R rounds) + Sum(PlannedSL_Loss for rounds 1..R-1) + 15% safety buffer
//
// Also enforces dedicated Phoenix cycle risk cap (`phoenix_max_cycle_loss_inr`, default ₹30,000)
// separately from single-day intraday Kill Switch (`max_daily_loss_inr`).
func PlanPhoenixBudget(
	strat models.StrategyID,
	underlying string,
	spot float64,
	lotSize int,
	baseLots int,
	baseLegPremium float64, // Entry premium per unit for base trade (CE+PE for P2, single CE for P3/P4)
	baseSLPct float64,      // e.g. 0.50 for P2, 0.40 for P3/P4
	baseMarginOneLot float64,
	availableFundsINR float64,
	cfg models.Settings,
) PhoenixBudgetPlan {
	roundsOrig := 4
	candidates := []int{4, 3, 2}
	recMarginMult := 0.14 // single-leg short SPAN+Exposure approx % of notional
	recCap := 3
	if strat == models.StrategyP2 {
		roundsOrig = 8
		candidates = []int{8, 6, 5, 4, 3, 2}
		recMarginMult = 0.18 // short strangle approx % of notional
		recCap = 5
	}
	minRounds := cfg.PhoenixMinRounds
	if minRounds < 1 {
		minRounds = 2
	}
	filtered := make([]int, 0, len(candidates))
	for _, r := range candidates {
		if r >= minRounds {
			filtered = append(filtered, r)
		}
	}
	if len(filtered) == 0 {
		filtered = []int{minRounds}
	}

	if baseLots <= 0 {
		baseLots = 1
	}
	if lotSize <= 0 {
		lotSize = 65
	}
	if baseLegPremium <= 0 {
		baseLegPremium = math.Max(10, spot*0.015)
	}
	if baseMarginOneLot <= 0 {
		if strat == models.StrategyP2 {
			baseMarginOneLot = baseLegPremium * float64(lotSize)
		} else if strat == models.StrategyP3 {
			baseMarginOneLot = baseLegPremium * float64(lotSize)
		} else {
			baseMarginOneLot = spot * float64(lotSize) * 0.14
		}
	}
	maxCycleLoss := cfg.PhoenixMaxCycleLossINR
	if maxCycleLoss <= 0 {
		maxCycleLoss = 30000
	}

	var lastReserve float64
	var lastLoss float64

	// Step lots down to 1 only after trying all allowed round counts at the current lot size.
	for lots := baseLots; lots >= 1; lots-- {
		qty := float64(lots * lotSize)
		baseSLLoss := baseLegPremium * baseSLPct * qty
		for _, r := range filtered {
			// Peak margin reflects recovery short rounds capped prudently for available capital.
			scaleCap := math.Min(float64(recCap), math.Max(1.0, float64(r)*0.65))
			recPeak := spot * qty * recMarginMult * scaleCap
			// Short-strangle recovery round risk (each failed round uses rec_sl_mult=0.75 of ~0.55% premium).
			roundUnitSL := baseLegPremium * 0.35 * 0.75 * qty
			cumSLLoss := baseSLLoss
			if r > 1 {
				cumSLLoss += float64(r-1) * roundUnitSL
			}
			peakMargin := math.Max(baseMarginOneLot*float64(lots), recPeak*0.55)
			reserve := round2((peakMargin + cumSLLoss) * 1.15)
			lastReserve = reserve
			lastLoss = round2(cumSLLoss)

			if reserve <= availableFundsINR && cumSLLoss <= maxCycleLoss {
				note := fmt.Sprintf("%s %s budgeted %dR (%d lot) • reserve ₹%.0f • maxLoss ₹%.0f (<= cycle cap ₹%.0f)",
					underlying, strat, r, lots, reserve, cumSLLoss, maxCycleLoss)
				if r < roundsOrig || lots < baseLots {
					note += fmt.Sprintf(" [auto-scaled from %dR/%d lot]", roundsOrig, baseLots)
				}
				return PhoenixBudgetPlan{
					Allowed:             true,
					RoundsOriginal:      roundsOrig,
					RoundsPlanned:       r,
					LotsPlanned:         lots,
					PeakMarginINR:       round2(peakMargin),
					PlannedCumSLLossINR: lastLoss,
					RequiredReserveINR:  reserve,
					MaxAllowedLossINR:   round2(maxCycleLoss),
					Reason:              note,
				}
			}
		}
	}

	return PhoenixBudgetPlan{
		Allowed:             false,
		RoundsOriginal:      roundsOrig,
		RoundsPlanned:       filtered[len(filtered)-1],
		LotsPlanned:         1,
		PlannedCumSLLossINR: lastLoss,
		RequiredReserveINR:  lastReserve,
		MaxAllowedLossINR:   round2(maxCycleLoss),
		Reason: fmt.Sprintf("Skipped %s %s: %dR needs ₹%.0f (max loss ₹%.0f), available ₹%.0f / cycle cap ₹%.0f",
			underlying, strat, filtered[len(filtered)-1], lastReserve, lastLoss, availableFundsINR, maxCycleLoss),
	}
}
