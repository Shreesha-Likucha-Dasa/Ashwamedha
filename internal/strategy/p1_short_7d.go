package strategy

import (
	"fmt"
	"math"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// P1Short7D implements exact preset `dte7_atm_pt40` from Shreesha-Likucha-Dasa/trading-strategies
// (backtester_v2.py / backtester_v3.py):
//   - Strategy: Short ATM Straddle (SELL ATM CE + SELL ATM PE)
//   - Entry Timing: 7-DTE window (tradingDTE <= 7; weekly NIFTY every week, monthly stocks/BANKNIFTY near expiry)
//   - Stop Loss: per_leg, sl_mult = 0.75 * Y where Y = min(CE_entry, PE_entry)
//     (CE_sl = CE_entry + 0.75*Y, PE_sl = PE_entry + 0.75*Y; move_to_cost = false)
//   - Profit Target: 40.0% of entry_base = CE_entry + PE_entry (persisted GroupNetCredit)
//   - Delivery Rule: Stock short exempt from E-4..E-2 ramp; entry blocked after E-2 14:30 IST, force exit E-1 15:15 IST.
type P1Short7D struct{}

func NewP1Short7D() *P1Short7D { return &P1Short7D{} }

func (s *P1Short7D) ID() models.StrategyID { return models.StrategyP1 }
func (s *P1Short7D) Name() string          { return "Short: 7-DTE ATM + 40% Profit Target" }

func (s *P1Short7D) Evaluate(ctx EvalContext) []models.OrderIntent {
	myLegs := filterLegs(ctx.OpenLegs, models.StrategyP1)
	if len(myLegs) > 0 {
		// Exact Python order of operations: standing GTT SL check BEFORE EOD Close PT / expiry.
		if slExits := checkCommonExits(ctx, myLegs); len(slExits) > 0 {
			return slExits
		}
		netCredit, _, _, totalPnL, _, _ := groupTotals(myLegs)
		if netCredit > 0 && totalPnL >= netCredit*0.40 {
			return exitAll(myLegs, ctx.Snapshot, "COMBINED_PT_40")
		}
		return nil
	}

	if !canEnterCommon(ctx, 20) {
		return nil
	}
	// Exact 7-DTE parity rule (matches Straddle Lab backtester_v3.py `all_dates[end_i - 8]`).
	td := tradingDTEOf(ctx.Now, ctx.Snapshot)
	if !ctx.ForceManual && td != 7 {
		return nil
	}
	dv := risk.CheckDelivery(ctx.Now, ctx.Snapshot.IsStock, "SELL", ctx.Snapshot.Expiry, ctx.Settings)
	if !dv.AllowEntry {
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
	if !ok1 || !ok2 || ce.Bid <= 0.5 || pe.Bid <= 0.5 {
		return nil
	}

	// Exact Y * 0.75 per-leg SL offset from backtester_v2.py `_compute_sl_setup`.
	y := math.Min(ce.Bid, pe.Bid)
	slOff := y * 0.75
	ceSL := risk.SnapTick05(ce.Bid + slOff)
	peSL := risk.SnapTick05(pe.Bid + slOff)
	groupCredit := round2((ce.Bid + pe.Bid) * float64(qty))
	groupID := fmt.Sprintf("P1-%s-%s-%d", ctx.Snapshot.Underlying, clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)

	return []models.OrderIntent{
		{
			Tag: makeTag("P1S", ctx.Snapshot.StepIndex, ce.Strike, "CE"),
			Strategy: models.StrategyP1, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: ce.Tradingsymbol, Strike: ce.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(ce.Bid), Reason: "P1_7DTE_SHORT_CE",
			StopLossPrice: ceSL, GroupNetCredit: groupCredit, GTTTriggerPrice: ceSL,
		},
		{
			Tag: makeTag("P1S", ctx.Snapshot.StepIndex, pe.Strike, "PE"),
			Strategy: models.StrategyP1, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: pe.Tradingsymbol, Strike: pe.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(pe.Bid), Reason: "P1_7DTE_SHORT_PE",
			StopLossPrice: peSL, GroupNetCredit: groupCredit, GTTTriggerPrice: peSL,
		},
	}
}
