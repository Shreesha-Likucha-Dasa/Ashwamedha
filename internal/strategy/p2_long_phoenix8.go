package strategy

import (
	"fmt"
	"math"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// P2LongPhoenix8 implements exact preset `long_phoenix_8` from Shreesha-Likucha-Dasa/trading-strategies
// (backtester_v3.py):
//   - Base Entry: Long ATM Straddle (BUY ATM CE + BUY ATM PE), Day-1 / non-7-DTE (> 7 TD to expiry).
//   - Per-Leg SL: sl_mult = 0.50 * Y where Y = min(CE_entry, PE_entry)
//     (CE_sl = max(0.05, CE_entry - 0.50*Y), PE_sl = max(0.05, PE_entry - 0.50*Y)).
//   - MFE Profit-Floor Lock: mfe_lock_trig = 45.0% of entry debit; once peak combined MTM >= +45%,
//     sets surviving leg floor so combined trade locks at least +2.0% net (mfe_lock_floor = 2.0%).
//   - Profit Target: 0% (let runners run).
//   - Phoenix-8 Recovery (sl_recovery_rounds = 8, auto-downscaled by risk.PlanPhoenixBudget):
//     * Round 1 (same expiry >= 3 TD): OTM+1 short strangle (or 7D trend > ±3.0% single leg),
//       rec_sl_mult = 0.75, PT = 35%, MTC = true, cap = 3x, eff = 0.28.
//     * Rounds 2..8 (7-DTE next monthly expiry): OTM+1 short strangle (or 7D trend > ±3.0%),
//       rec_sl_mult = 0.75, PT = 40%, MTC = true, cap = 5x, eff = 0.28.
//   - Delivery Rule: Stock Long blocked <= E-4 and force-exited at E-4 15:15 IST.
type P2LongPhoenix8 struct{}

func NewP2LongPhoenix8() *P2LongPhoenix8 { return &P2LongPhoenix8{} }

func (s *P2LongPhoenix8) ID() models.StrategyID { return models.StrategyP2 }
func (s *P2LongPhoenix8) Name() string          { return "Long v3: Phoenix-8 Stock/Index" }

// ComputeP2MFELockPrice replicates backtester_v3.py lines 1023-1033:
// target_comb = entry_base * 1.02; lock_price = round(max(0.05, target_comb - other_leg_exit), 2).
// Both entryBase and otherLegExit are per-unit option prices (points, not rupees).
func ComputeP2MFELockPrice(entryBase, otherLegExit float64) float64 {
	targetComb := entryBase * 1.02
	return round2(math.Max(0.05, targetComb-otherLegExit))
}

func (s *P2LongPhoenix8) Evaluate(ctx EvalContext) []models.OrderIntent {
	myLegs := filterLegs(ctx.OpenLegs, models.StrategyP2)
	if len(myLegs) > 0 {
		// Detect whether open legs belong to a SHORT Phoenix recovery round or BASE Long straddle.
		isRecovery := myLegs[0].PhoenixRound > 0
		if isRecovery {
			netCredit, _, _, totalPnL, _, _ := groupTotals(myLegs)
			pt := 0.35
			if myLegs[0].PhoenixRound >= 2 {
				pt = 0.40
			}
			// Standing GTT SL check first (matches Python order of operations).
			slExits := checkCommonExits(ctx, myLegs)
			if len(slExits) > 0 {
				return slExits
			}
			if netCredit > 0 && totalPnL >= netCredit*pt {
				return exitAll(myLegs, ctx.Snapshot, fmt.Sprintf("PHOENIX_R%d_PT_%d", myLegs[0].PhoenixRound, int(pt*100)))
			}
			return nil
		}

		// Base Long Straddle: check standing GTT SL FIRST (exact Python order of operations).
		slExits := checkCommonExits(ctx, myLegs)
		if len(slExits) > 0 {
			return slExits
		}

		// Close-level MFE Profit-Floor Lock fallback (for non-OHLC tick/unit tests where dynamic
		// next-bar OHLC StopLossPrice updates are not stepped separately).
		_, entryDebit, _, totalPnL, peakMTM, mfeActive := groupTotals(myLegs)
		if entryDebit > 0 && (mfeActive || peakMTM >= entryDebit*0.45) {
			floorMTM := entryDebit * 0.02
			if len(myLegs) == 1 && totalPnL <= floorMTM {
				q := ctx.Snapshot.Quotes[myLegs[0].Tradingsymbol]
				if q.Open == 0 && q.High == 0 && q.Low == 0 {
					return exitAll(myLegs, ctx.Snapshot, "MFE_LOCK_FLOOR_2PCT")
				}
			}
		}
		return nil
	}

	if !canEnterCommon(ctx, 25) {
		return nil
	}
	dv := risk.CheckDelivery(ctx.Now, ctx.Snapshot.IsStock, "BUY", ctx.Snapshot.Expiry, ctx.Settings)
	if !dv.AllowEntry {
		return nil
	}
	// Exact entry_day = 1 parity rule: Base Round 0 enters ONLY on the first NSE trading day of the month.
	if !ctx.ForceManual && !risk.IsFirstTradingDayOfMonth(ctx.Now) {
		return nil
	}

	lots := scaledLots(ctx)
	if lots <= 0 {
		return nil
	}
	qty := lots * ctx.Snapshot.LotSize
	atm := snapATM(ctx.Snapshot)
	ce, ok1 := findOption(ctx.Snapshot, atm, "CE")
	pe, ok2 := findOption(ctx.Snapshot, atm, "PE")
	if !ok1 || !ok2 || ce.Ask <= 0.5 || pe.Ask <= 0.5 {
		return nil
	}

	// Exact Y * 0.50 per-leg SL offset from backtester_v3.py long_phoenix_8.
	y := math.Min(ce.Ask, pe.Ask)
	slOff := y * 0.50
	ceSL := risk.SnapTick05(math.Max(0.05, ce.Ask-slOff))
	peSL := risk.SnapTick05(math.Max(0.05, pe.Ask-slOff))
	groupID := fmt.Sprintf("P2-%s-%s-%d", ctx.Snapshot.Underlying, clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)
	cycleID := fmt.Sprintf("CYC-P2-%s-%s-%d", ctx.Snapshot.Underlying, clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)
	groupDebit := round2((ce.Ask + pe.Ask) * float64(qty))

	return []models.OrderIntent{
		{
			Tag: makeTag("P2B", ctx.Snapshot.StepIndex, ce.Strike, "CE"),
			Strategy: models.StrategyP2, GroupID: groupID, Underlying: ctx.Snapshot.Underlying,
			CycleID: cycleID, PhoenixRound: 0, Exchange: "NFO",
			Tradingsymbol: ce.Tradingsymbol, Strike: ce.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(ce.Ask), Reason: "P2_LONG_PHX8_CE",
			StopLossPrice: ceSL, GroupInitialDebit: groupDebit, GTTTriggerPrice: ceSL,
		},
		{
			Tag: makeTag("P2B", ctx.Snapshot.StepIndex, pe.Strike, "PE"),
			Strategy: models.StrategyP2, GroupID: groupID, Underlying: ctx.Snapshot.Underlying,
			CycleID: cycleID, PhoenixRound: 0, Exchange: "NFO",
			Tradingsymbol: pe.Tradingsymbol, Strike: pe.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(pe.Ask), Reason: "P2_LONG_PHX8_PE",
			StopLossPrice: peSL, GroupInitialDebit: groupDebit, GTTTriggerPrice: peSL,
		},
	}
}
