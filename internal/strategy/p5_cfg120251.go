package strategy

import (
	"fmt"
	"math"
	"strings"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// P5CFG120251 implements exact preset `cfg_120251_dte20_cheap_pt15_d10` from
// Shreesha-Likucha-Dasa/trading-strategies (backtester_v3_2.py / paper_scanner_v3_2.py):
//   - Strategy: Long ATM Straddle (BUY ATM CE + BUY ATM PE)
//   - Entry Timing: DTE-20 window (no min(20) clamp, no month-boundary fallback; live scanner checks 16..24 TD around 20-DTE)
//   - Cost Band Gate: (CE + PE) / Spot * 100 must lie in [2.0%, 4.0%] (configurable via P5CostPctMin/Max)
//   - Min Leg Volume Gate: min(CE.Volume, PE.Volume) >= 20 (configurable via P5MinLegVolume)
//   - Prior-day F&O Ban Exclusion: checked via Settings.FnOBanList
//   - Stop Loss: OFF by default (optional catastrophe stop `P5CombSLPct`, e.g. 40%, checked strictly BEFORE PT!)
//   - Profit Target: +15.0% combined debit
//   - Exit Before DTE: 10-DTE trading days (safely before E-4 stock long physical delivery ramp!)
type P5CFG120251 struct{}

func NewP5CFG120251() *P5CFG120251 { return &P5CFG120251{} }

func (s *P5CFG120251) ID() models.StrategyID { return models.StrategyP5 }
func (s *P5CFG120251) Name() string          { return "CFG_120251: Long DTE-20 Cheap [2–4%] PT +15% · Exit 10-DTE" }

func (s *P5CFG120251) Evaluate(ctx EvalContext) []models.OrderIntent {
	myLegs := filterLegs(ctx.OpenLegs, models.StrategyP5)
	if len(myLegs) > 0 {
		entryDebit := 0.0
		combinedMTM := 0.0
		for _, l := range myLegs {
			entryDebit += l.EntryPrice * float64(l.Quantity)
			combinedMTM += l.UnrealizedPnL
		}
		// Conservative ordering per backtester_v3_2.py: Combined SL checked strictly BEFORE Profit Target!
		if ctx.Settings.P5CombSLPct > 0 && entryDebit > 0 {
			if combinedMTM <= -entryDebit*(ctx.Settings.P5CombSLPct/100.0) {
				return exitAll(myLegs, ctx.Snapshot, fmt.Sprintf("P5_COMB_SL_%d", int(ctx.Settings.P5CombSLPct)))
			}
		}
		if entryDebit > 0 && combinedMTM >= entryDebit*0.15 {
			return exitAll(myLegs, ctx.Snapshot, "P5_PROFIT_TARGET_15")
		}
		// Mandatory 10-DTE trading-day exit (safely ahead of E-4 physical settlement ramp).
		td := risk.TradingDaysToExpiry(ctx.Now, myLegs[0].Expiry)
		if td <= 10 {
			return exitAll(myLegs, ctx.Snapshot, "P5_EXIT_10DTE")
		}
		return checkCommonExits(ctx, myLegs)
	}

	if !canEnterCommon(ctx, 20) {
		return nil
	}
	// Prior-day F&O ban exclusion.
	u := strings.ToUpper(ctx.Snapshot.Underlying)
	for _, b := range ctx.Settings.FnOBanList {
		if strings.TrimSpace(strings.ToUpper(b)) == u {
			return nil
		}
	}
	td := tradingDTEOf(ctx.Now, ctx.Snapshot)
	if td <= 10 {
		return nil
	}
	// Exact 20-DTE parity rule (matches backtester_v3_2.py resolve_entry_dates_v3_2: no min(20) clamp).
	if !ctx.ForceManual && td != 20 {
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
	if !ok1 || !ok2 || ce.Ask <= 0.5 || pe.Ask <= 0.5 || ctx.Snapshot.Spot <= 0 {
		return nil
	}

	// Exact CFG_120251 cost band gate: [2.0%, 4.0%].
	costMin := ctx.Settings.P5CostPctMin
	costMax := ctx.Settings.P5CostPctMax
	if costMax <= costMin {
		costMin, costMax = 2.0, 4.0
	}
	costPct := (ce.Ask + pe.Ask) / ctx.Snapshot.Spot * 100.0
	if !ctx.ForceManual && (costPct < costMin || costPct > costMax) {
		return nil
	}
	// Minimum leg volume gate (default 20) when volume data is available.
	if ctx.Settings.P5MinLegVolume > 0 && (ce.Volume > 0 || pe.Volume > 0) {
		if ce.Volume < int64(ctx.Settings.P5MinLegVolume) || pe.Volume < int64(ctx.Settings.P5MinLegVolume) {
			return nil
		}
	}

	groupID := fmt.Sprintf("P5-%s-%s-%d", ctx.Snapshot.Underlying, clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)
	// When P5CombSLPct > 0 in live mode, attach a broker-side GTT catastrophe trigger preview
	// WITHOUT setting StopLossPrice (so P5's combined EOD Close SL stays pure and isn't pre-empted per-leg).
	ceGTT, peGTT := 0.0, 0.0
	if ctx.Settings.P5CombSLPct > 0 {
		mult := math.Max(0.05, 1.0-(ctx.Settings.P5CombSLPct/100.0))
		ceGTT = risk.SnapTick05(math.Max(0.05, ce.Ask*mult))
		peGTT = risk.SnapTick05(math.Max(0.05, pe.Ask*mult))
	}
	return []models.OrderIntent{
		{
			Tag: makeTag("P5B", ctx.Snapshot.StepIndex, ce.Strike, "CE"),
			Strategy: models.StrategyP5, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: ce.Tradingsymbol, Strike: ce.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(ce.Ask), Reason: fmt.Sprintf("P5_CFG120251_CE_%.2fPCT", costPct),
			GTTTriggerPrice: ceGTT,
		},
		{
			Tag: makeTag("P5B", ctx.Snapshot.StepIndex, pe.Strike, "PE"),
			Strategy: models.StrategyP5, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: pe.Tradingsymbol, Strike: pe.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(pe.Ask), Reason: fmt.Sprintf("P5_CFG120251_PE_%.2fPCT", costPct),
			GTTTriggerPrice: peGTT,
		},
	}
}
