package strategy

import (
	"fmt"
	"math"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
)

// S2LongStraddle buys ATM CE+PE on coiled volatility + breakout/VIX expansion trigger.
// Uses strict time-stop and trailing profit lock to prevent theta bleed.
type S2LongStraddle struct{}

func NewS2LongStraddle() *S2LongStraddle { return &S2LongStraddle{} }

func (s *S2LongStraddle) ID() models.StrategyID { return models.StrategyS2 }
func (s *S2LongStraddle) Name() string          { return "Long Straddle Breakout" }

func (s *S2LongStraddle) Evaluate(ctx EvalContext) []models.OrderIntent {
	myLegs := filterLegs(ctx.OpenLegs, models.StrategyS2)
	if len(myLegs) > 0 {
		// Strict time-stop (90 minutes) to curb theta bleed.
		oldest := myLegs[0].OpenedAt
		elapsed := ctx.Now.Sub(oldest)
		entryPremium := 0.0
		currentMTM := 0.0
		peakGain := 0.0
		for _, l := range myLegs {
			entryPremium += l.EntryPrice * float64(l.Quantity)
			currentMTM += l.UnrealizedPnL
			if l.PeakPrice > l.EntryPrice {
				peakGain += (l.PeakPrice - l.EntryPrice) * float64(l.Quantity)
			}
		}
		timeStopMin := ctx.Settings.S2TimeStopMin
		if timeStopMin <= 0 {
			timeStopMin = 90
		}
		trailAct := ctx.Settings.S2TrailActivatePct
		if trailAct <= 0 {
			trailAct = 0.20
		}
		trailLock := ctx.Settings.S2TrailLockPct
		if trailLock <= 0 {
			trailLock = 0.55
		}
		combSL := ctx.Settings.S2CombinedStopPct
		if combSL <= 0 {
			combSL = 0.22
		}
		if elapsed.Minutes() >= float64(timeStopMin) && currentMTM <= entryPremium*0.05 {
			return exitAll(myLegs, ctx.Snapshot, "TIME_STOP")
		}
		// Trailing profit lock: once gain > trailAct of debit, protect trailLock of peak gain.
		if entryPremium > 0 && peakGain >= entryPremium*trailAct && currentMTM <= peakGain*trailLock {
			return exitAll(myLegs, ctx.Snapshot, "TRAILING_LOCK")
		}
		// Hard combined SL at -combSL of debit paid.
		if entryPremium > 0 && currentMTM <= -entryPremium*combSL {
			return exitAll(myLegs, ctx.Snapshot, "COMBINED_SL")
		}
		return checkCommonExits(ctx, myLegs)
	}

	if !canEnterCommon(ctx, 30) {
		return nil
	}
	// Require coiled vol breakout OR VIX surge expansion.
	breakout := ctx.Snapshot.Spot > ctx.Snapshot.ORBHigh || ctx.Snapshot.Spot < ctx.Snapshot.ORBLow
	vixRising := ctx.Snapshot.VIXOpen > 0 && ctx.Snapshot.VIX >= ctx.Snapshot.VIXOpen*1.08
	if !breakout && !vixRising {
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
	if !ok1 || !ok2 {
		return nil
	}

	groupID := fmt.Sprintf("S2-%s-%d", clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)
	slPct := math.Min(0.30, ctx.Settings.LegStopLossPct)
	return []models.OrderIntent{
		{
			Tag: makeTag("S2B", ctx.Snapshot.StepIndex, ce.Strike, "CE"),
			Strategy: models.StrategyS2, GroupID: groupID, Exchange: "NFO",
			Tradingsymbol: ce.Tradingsymbol, Strike: ce.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: ce.Ask, Reason: "LONG_STRADDLE_CE",
			StopLossPct: slPct, GTTTriggerPrice: round2(math.Max(1.0, ce.Ask*(1-slPct))),
		},
		{
			Tag: makeTag("S2B", ctx.Snapshot.StepIndex, pe.Strike, "PE"),
			Strategy: models.StrategyS2, GroupID: groupID, Exchange: "NFO",
			Tradingsymbol: pe.Tradingsymbol, Strike: pe.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: pe.Ask, Reason: "LONG_STRADDLE_PE",
			StopLossPct: slPct, GTTTriggerPrice: round2(math.Max(1.0, pe.Ask*(1-slPct))),
		},
	}
}
