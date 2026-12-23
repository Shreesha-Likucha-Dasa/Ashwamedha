package strategy

import (
	"fmt"
	"math"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
)

// S1IronFly sells ATM CE+PE and buys OTM protective wings (defined risk Iron Fly).
// Default leg-wise SL: 25-30% (configurable), combined MTM target/SL, MIS/NRML rules.
type S1IronFly struct{}

func NewS1IronFly() *S1IronFly { return &S1IronFly{} }

func (s *S1IronFly) ID() models.StrategyID { return models.StrategyS1 }
func (s *S1IronFly) Name() string          { return "Hedged Iron Fly" }

func (s *S1IronFly) Evaluate(ctx EvalContext) []models.OrderIntent {
	// Manage existing S1 legs first.
	myLegs := filterLegs(ctx.OpenLegs, models.StrategyS1)
	if len(myLegs) > 0 {
		// Check combined MTM target / stop based on net short premium collected.
		netCredit := 0.0
		combinedMTM := 0.0
		for _, leg := range myLegs {
			if leg.Side == "SELL" {
				netCredit += leg.EntryPrice * float64(leg.Quantity)
			} else {
				netCredit -= leg.EntryPrice * float64(leg.Quantity)
			}
			combinedMTM += leg.UnrealizedPnL
		}
		if netCredit > 0 {
			if combinedMTM >= netCredit*ctx.Settings.CombinedTargetPct {
				return exitAll(myLegs, ctx.Snapshot, "COMBINED_TARGET")
			}
			if combinedMTM <= -netCredit*ctx.Settings.CombinedStopPct {
				return exitAll(myLegs, ctx.Snapshot, "COMBINED_SL")
			}
		}
		return checkCommonExits(ctx, myLegs)
	}

	if !canEnterCommon(ctx, 20) {
		return nil
	}
	// Do not enter if VIX is already spiking wildly (hazard guard).
	if ctx.Snapshot.VIXOpen > 0 && ctx.Snapshot.VIX >= ctx.Snapshot.VIXOpen*1.35 {
		return nil
	}
	// Wait until 09:20 IST (or step >= 3 in finite sessions) and stop fresh entries after 14:45 IST.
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

	groupID := fmt.Sprintf("S1-%s-%d", clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)
	slPct := ctx.Settings.LegStopLossPct
	if slPct < 0.20 {
		slPct = 0.28
	}

	// Place protective wings first for margin benefit.
	return []models.OrderIntent{
		{
			Tag: makeTag("S1B", ctx.Snapshot.StepIndex, longCE.Strike, "CE"),
			Strategy: models.StrategyS1, GroupID: groupID, Exchange: "NFO",
			Tradingsymbol: longCE.Tradingsymbol, Strike: longCE.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: longCE.Ask, Reason: "IRON_FLY_WING_CE",
			StopLossPct: 0.90, GTTTriggerPrice: round2(math.Max(1.0, longCE.Ask*0.15)),
		},
		{
			Tag: makeTag("S1B", ctx.Snapshot.StepIndex, longPE.Strike, "PE"),
			Strategy: models.StrategyS1, GroupID: groupID, Exchange: "NFO",
			Tradingsymbol: longPE.Tradingsymbol, Strike: longPE.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: longPE.Ask, Reason: "IRON_FLY_WING_PE",
			StopLossPct: 0.90, GTTTriggerPrice: round2(math.Max(1.0, longPE.Ask*0.15)),
		},
		{
			Tag: makeTag("S1S", ctx.Snapshot.StepIndex, shortCE.Strike, "CE"),
			Strategy: models.StrategyS1, GroupID: groupID, Exchange: "NFO",
			Tradingsymbol: shortCE.Tradingsymbol, Strike: shortCE.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: shortCE.Bid, Reason: "IRON_FLY_SHORT_CE",
			StopLossPct: slPct, GTTTriggerPrice: round2(shortCE.Bid * (1 + slPct)),
		},
		{
			Tag: makeTag("S1S", ctx.Snapshot.StepIndex, shortPE.Strike, "PE"),
			Strategy: models.StrategyS1, GroupID: groupID, Exchange: "NFO",
			Tradingsymbol: shortPE.Tradingsymbol, Strike: shortPE.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: shortPE.Bid, Reason: "IRON_FLY_SHORT_PE",
			StopLossPct: slPct, GTTTriggerPrice: round2(shortPE.Bid * (1 + slPct)),
		},
	}
}

func filterLegs(legs []models.PositionLeg, id models.StrategyID) []models.PositionLeg {
	out := make([]models.PositionLeg, 0)
	for _, l := range legs {
		if l.Status == "OPEN" && l.Strategy == id {
			out = append(out, l)
		}
	}
	return out
}
