package strategy

import (
	"fmt"
	"math"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// S1IronFly sells ATM CE+PE and buys OTM protective wings (defined risk Iron Fly).
// v2 fix: reads persisted GroupNetCredit from open legs so COMBINED_TARGET and COMBINED_SL
// remain accurate even after one short leg hits its individual stop-loss!
type S1IronFly struct{}

func NewS1IronFly() *S1IronFly { return &S1IronFly{} }

func (s *S1IronFly) ID() models.StrategyID { return models.StrategyS1 }
func (s *S1IronFly) Name() string          { return "Hedged Iron Fly" }

func (s *S1IronFly) Evaluate(ctx EvalContext) []models.OrderIntent {
	myLegs := filterLegs(ctx.OpenLegs, models.StrategyS1)
	if len(myLegs) > 0 {
		netCredit, _, _, totalPnL, _, _ := groupTotals(myLegs)
		// Backward-compatibility fallback for pre-v2 open positions without GroupNetCredit.
		if netCredit <= 0 {
			for _, leg := range myLegs {
				if leg.Side == "SELL" {
					netCredit += leg.EntryPrice * float64(leg.Quantity)
				} else {
					netCredit -= leg.EntryPrice * float64(leg.Quantity)
				}
			}
		}
		if netCredit > 0 {
			if totalPnL >= netCredit*ctx.Settings.CombinedTargetPct {
				return exitAll(myLegs, ctx.Snapshot, "COMBINED_TARGET")
			}
			if totalPnL <= -netCredit*ctx.Settings.CombinedStopPct {
				return exitAll(myLegs, ctx.Snapshot, "COMBINED_SL")
			}
		}
		return checkCommonExits(ctx, myLegs)
	}

	if !canEnterCommon(ctx, 20) {
		return nil
	}
	if ctx.Snapshot.VIXOpen > 0 && ctx.Snapshot.VIX >= ctx.Snapshot.VIXOpen*1.35 {
		return nil
	}
	mins := clock.MinutesOfDayIST(ctx.Now)
	if ctx.Snapshot.Source == "live-dry" && (mins < 9*60+20 || mins >= 14*60+45) {
		return nil
	}
	if ctx.Snapshot.TotalSteps > 0 && ctx.Snapshot.StepIndex < 3 {
		return nil
	}

	lots := scaledLots(ctx)
	if lots <= 0 {
		return nil
	}
	qty := lots * ctx.Snapshot.LotSize
	step := snapStep(ctx.Snapshot)
	atm := snapATM(ctx.Snapshot)
	wingSteps := ctx.Settings.S1WingSteps
	if wingSteps <= 0 {
		wingSteps = 4
	}
	wingDist := wingSteps * step

	shortCE, ok1 := findOption(ctx.Snapshot, atm, "CE")
	shortPE, ok2 := findOption(ctx.Snapshot, atm, "PE")
	longCE, ok3 := findOption(ctx.Snapshot, atm+wingDist, "CE")
	longPE, ok4 := findOption(ctx.Snapshot, atm-wingDist, "PE")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return nil
	}

	groupID := fmt.Sprintf("S1-%s-%s-%d", ctx.Snapshot.Underlying, clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)
	slPct := ctx.Settings.LegStopLossPct
	if slPct < 0.20 {
		slPct = 0.28
	}
	netCredit := round2(((shortCE.Bid + shortPE.Bid) - (longCE.Ask + longPE.Ask)) * float64(qty))
	if netCredit < 0 {
		netCredit = 0
	}

	return []models.OrderIntent{
		{
			Tag: makeTag("S1B", ctx.Snapshot.StepIndex, longCE.Strike, "CE"),
			Strategy: models.StrategyS1, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: longCE.Tradingsymbol, Strike: longCE.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(longCE.Ask), Reason: "IRON_FLY_WING_CE",
			StopLossPct: 0.90, GroupNetCredit: netCredit, GTTTriggerPrice: risk.SnapTick05(math.Max(1.0, longCE.Ask*0.15)),
		},
		{
			Tag: makeTag("S1B", ctx.Snapshot.StepIndex, longPE.Strike, "PE"),
			Strategy: models.StrategyS1, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: longPE.Tradingsymbol, Strike: longPE.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(longPE.Ask), Reason: "IRON_FLY_WING_PE",
			StopLossPct: 0.90, GroupNetCredit: netCredit, GTTTriggerPrice: risk.SnapTick05(math.Max(1.0, longPE.Ask*0.15)),
		},
		{
			Tag: makeTag("S1S", ctx.Snapshot.StepIndex, shortCE.Strike, "CE"),
			Strategy: models.StrategyS1, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: shortCE.Tradingsymbol, Strike: shortCE.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(shortCE.Bid), Reason: "IRON_FLY_SHORT_CE",
			StopLossPct: slPct, GroupNetCredit: netCredit, GTTTriggerPrice: risk.SnapTick05(shortCE.Bid * (1 + slPct)),
		},
		{
			Tag: makeTag("S1S", ctx.Snapshot.StepIndex, shortPE.Strike, "PE"),
			Strategy: models.StrategyS1, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: shortPE.Tradingsymbol, Strike: shortPE.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(shortPE.Bid), Reason: "IRON_FLY_SHORT_PE",
			StopLossPct: slPct, GroupNetCredit: netCredit, GTTTriggerPrice: risk.SnapTick05(shortPE.Bid * (1 + slPct)),
		},
	}
}
