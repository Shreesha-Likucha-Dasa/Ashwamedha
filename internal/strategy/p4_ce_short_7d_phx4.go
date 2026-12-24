package strategy

import (
	"fmt"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// P4CEShort7DPhoenix4 implements exact preset `ce_short_7d_sl40_phx4` from
// Shreesha-Likucha-Dasa/trading-strategies (single_leg_v3_1.py):
//   - Base Entry: Single-leg SELL ATM CE at 7-DTE window (tradingDTE <= 7).
//   - Stop Loss: 40.0% of entry premium (sl = entry * 1.40).
//   - Profit Target: 0% (hold to expiry / delivery cutoff).
//   - Single-Leg Phoenix-4R (sl_recovery_rounds = 4, OTM+1 Short CE):
//     * R1 (same expiry >= 3 TD): 35% PT, 75% SL, cap 3x.
//     * R2..4 (7-DTE next monthly expiry): 40% PT, 75% SL, cap 3x.
//   - Delivery Rule: Stock Short exempt from E-4..E-2 ramp; entry blocked after E-2 14:30 IST, force exit E-1 15:15 IST.
type P4CEShort7DPhoenix4 struct{}

func NewP4CEShort7DPhoenix4() *P4CEShort7DPhoenix4 { return &P4CEShort7DPhoenix4{} }

func (s *P4CEShort7DPhoenix4) ID() models.StrategyID { return models.StrategyP4 }
func (s *P4CEShort7DPhoenix4) Name() string          { return "CE Short: 7-DTE ATM (SL 40% + Phoenix-4R)" }

func (s *P4CEShort7DPhoenix4) Evaluate(ctx EvalContext) []models.OrderIntent {
	myLegs := filterLegs(ctx.OpenLegs, models.StrategyP4)
	if len(myLegs) > 0 {
		// Exact single_leg_v3_1.py order: standing GTT OHLC SL check strictly BEFORE PT / expiry.
		if slExits := checkCommonExits(ctx, myLegs); len(slExits) > 0 {
			return slExits
		}
		if myLegs[0].PhoenixRound > 0 {
			netCredit := myLegs[0].GroupNetCredit
			if netCredit <= 0 {
				netCredit = myLegs[0].EntryPrice * float64(myLegs[0].Quantity)
			}
			pt := 0.35
			if myLegs[0].PhoenixRound >= 2 {
				pt = 0.40
			}
			if netCredit > 0 && myLegs[0].UnrealizedPnL >= netCredit*pt {
				return exitAll(myLegs, ctx.Snapshot, fmt.Sprintf("PHOENIX_R%d_PT_%d", myLegs[0].PhoenixRound, int(pt*100)))
			}
		}
		return nil
	}

	if !canEnterCommon(ctx, 20) {
		return nil
	}
	// Exact 7-DTE parity rule (matches Straddle Lab single_leg_v3_1.py `all_dates[end_i - 8]`).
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
	ce, ok := findOption(ctx.Snapshot, atm, "CE")
	if !ok || ce.Bid <= 0.5 {
		return nil
	}

	slPrice := risk.SnapTick05(ce.Bid * 1.40) // exact 40% SL
	groupID := fmt.Sprintf("P4-%s-%s-%d", ctx.Snapshot.Underlying, clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)
	cycleID := fmt.Sprintf("CYC-P4-%s-%s-%d", ctx.Snapshot.Underlying, clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)

	return []models.OrderIntent{{
		Tag: makeTag("P4S", ctx.Snapshot.StepIndex, ce.Strike, "CE"),
		Strategy: models.StrategyP4, GroupID: groupID, Underlying: ctx.Snapshot.Underlying,
		CycleID: cycleID, PhoenixRound: 0, Exchange: "NFO",
		Tradingsymbol: ce.Tradingsymbol, Strike: ce.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
		TransactionType: "SELL", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
		LimitPrice: risk.SnapTick05(ce.Bid), Reason: "P4_7DTE_SHORT_CE_PHX4",
		StopLossPct: 0.40, StopLossPrice: slPrice, GTTTriggerPrice: slPrice,
	}}
}
