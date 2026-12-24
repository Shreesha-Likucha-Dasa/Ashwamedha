package strategy

import (
	"fmt"
	"math"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// S3Spread opens a defined-risk Bull Put Credit Spread or Bear Call Credit Spread
// aligned with Opening Range Breakout (ORB) + VWAP trend.
type S3Spread struct{}

func NewS3Spread() *S3Spread { return &S3Spread{} }

func (s *S3Spread) ID() models.StrategyID { return models.StrategyS3 }
func (s *S3Spread) Name() string          { return "Directional Spread" }

func (s *S3Spread) Evaluate(ctx EvalContext) []models.OrderIntent {
	myLegs := filterLegs(ctx.OpenLegs, models.StrategyS3)
	if len(myLegs) > 0 {
		netCredit, _, _, totalPnL, _, _ := groupTotals(myLegs)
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

	if !canEnterCommon(ctx, 25) {
		return nil
	}

	spot := ctx.Snapshot.Spot
	vwap := ctx.Snapshot.VWAP
	bullish := spot > ctx.Snapshot.ORBHigh && spot > vwap
	bearish := spot < ctx.Snapshot.ORBLow && spot < vwap
	if !bullish && !bearish {
		return nil
	}
	if bullish && ctx.DirectionHint == "BEARISH" {
		return nil
	}
	if bearish && ctx.DirectionHint == "BULLISH" {
		return nil
	}

	lots := scaledLots(ctx)
	if lots <= 0 {
		return nil
	}
	qty := lots * ctx.Snapshot.LotSize
	step := snapStep(ctx.Snapshot)
	atm := snapATM(ctx.Snapshot)
	shortOff := ctx.Settings.S3ShortOffsetSteps
	if shortOff < 0 {
		shortOff = 1
	}
	hedgeOff := ctx.Settings.S3HedgeOffsetSteps
	if hedgeOff <= shortOff {
		hedgeOff = shortOff + 2
	}
	groupID := fmt.Sprintf("S3-%s-%s-%d", ctx.Snapshot.Underlying, clock.TradingDateIST(ctx.Now), ctx.Snapshot.StepIndex)
	slPct := ctx.Settings.LegStopLossPct

	if bullish {
		shortPE, ok1 := findOption(ctx.Snapshot, atm-shortOff*step, "PE")
		longPE, ok2 := findOption(ctx.Snapshot, atm-hedgeOff*step, "PE")
		if !ok1 || !ok2 {
			return nil
		}
		netCredit := round2((shortPE.Bid - longPE.Ask) * float64(qty))
		return []models.OrderIntent{
			{
				Tag: makeTag("S3B", ctx.Snapshot.StepIndex, longPE.Strike, "PE"),
				Strategy: models.StrategyS3, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
				Tradingsymbol: longPE.Tradingsymbol, Strike: longPE.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
				TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
				LimitPrice: risk.SnapTick05(longPE.Ask), Reason: "BULL_PUT_HEDGE",
				StopLossPct: 0.90, GroupNetCredit: netCredit, GTTTriggerPrice: risk.SnapTick05(math.Max(1.0, longPE.Ask*0.15)),
			},
			{
				Tag: makeTag("S3S", ctx.Snapshot.StepIndex, shortPE.Strike, "PE"),
				Strategy: models.StrategyS3, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
				Tradingsymbol: shortPE.Tradingsymbol, Strike: shortPE.Strike, OptionType: "PE", Expiry: ctx.Snapshot.Expiry,
				TransactionType: "SELL", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
				LimitPrice: risk.SnapTick05(shortPE.Bid), Reason: "BULL_PUT_SHORT",
				StopLossPct: slPct, GroupNetCredit: netCredit, GTTTriggerPrice: risk.SnapTick05(shortPE.Bid * (1 + slPct)),
			},
		}
	}

	shortCE, ok1 := findOption(ctx.Snapshot, atm+shortOff*step, "CE")
	longCE, ok2 := findOption(ctx.Snapshot, atm+hedgeOff*step, "CE")
	if !ok1 || !ok2 {
		return nil
	}
	netCredit := round2((shortCE.Bid - longCE.Ask) * float64(qty))
	return []models.OrderIntent{
		{
			Tag: makeTag("S3B", ctx.Snapshot.StepIndex, longCE.Strike, "CE"),
			Strategy: models.StrategyS3, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: longCE.Tradingsymbol, Strike: longCE.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "BUY", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(longCE.Ask), Reason: "BEAR_CALL_HEDGE",
			StopLossPct: 0.90, GroupNetCredit: netCredit, GTTTriggerPrice: risk.SnapTick05(math.Max(1.0, longCE.Ask*0.15)),
		},
		{
			Tag: makeTag("S3S", ctx.Snapshot.StepIndex, shortCE.Strike, "CE"),
			Strategy: models.StrategyS3, GroupID: groupID, Underlying: ctx.Snapshot.Underlying, Exchange: "NFO",
			Tradingsymbol: shortCE.Tradingsymbol, Strike: shortCE.Strike, OptionType: "CE", Expiry: ctx.Snapshot.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: ctx.Product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(shortCE.Bid), Reason: "BEAR_CALL_SHORT",
			StopLossPct: slPct, GroupNetCredit: netCredit, GTTTriggerPrice: risk.SnapTick05(shortCE.Bid * (1 + slPct)),
		},
	}
}
