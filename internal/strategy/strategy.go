package strategy

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/feed"
	"kite-edge/internal/models"
)

// EvalContext provides read-only deterministic state to every strategy.
// Strategies never call time.Now() or invoke external I/O.
type EvalContext struct {
	Now             time.Time
	Snapshot        *models.MarketSnapshot
	Settings        models.Settings
	Product         models.ProductType
	OpenLegs        []models.PositionLeg
	AllowNewEntries bool
	RiskMultiplier  float64 // 0.0, 0.5, 1.0
	DirectionHint   string  // NEUTRAL, BULLISH, BEARISH
	SessionMTM      float64
	HasEnteredToday bool
}

// Strategy is implemented deterministically by S0, S1, S2, and S3.
type Strategy interface {
	ID() models.StrategyID
	Name() string
	Evaluate(ctx EvalContext) []models.OrderIntent
}

// Registry returns all 4 playbook strategies keyed by ID.
func Registry() map[models.StrategyID]Strategy {
	return map[models.StrategyID]Strategy{
		models.StrategyS0: NewS0Cash(),
		models.StrategyS1: NewS1IronFly(),
		models.StrategyS2: NewS2LongStraddle(),
		models.StrategyS3: NewS3Spread(),
	}
}

// canEnterCommon blocks new entries during NRML DTE exit zone, MIS EOD cutoff, or missing snapshot.
func canEnterCommon(ctx EvalContext, minBeforeEOD int) bool {
	if !ctx.AllowNewEntries || len(ctx.OpenLegs) > 0 || ctx.Snapshot == nil {
		return false
	}
	mins := clock.MinutesOfDayIST(ctx.Now)
	if ctx.Product == models.ProductMIS && mins >= parseExitMinutes(ctx.Settings.IntradayExitHHMM)-minBeforeEOD {
		return false
	}
	if ctx.Product == models.ProductNRML && ctx.Snapshot.DTE <= ctx.Settings.NRMLMinDTEExit {
		return false
	}
	return true
}

func parseExitMinutes(hhmm string) int {
	parts := strings.Split(strings.TrimSpace(hhmm), ":")
	if len(parts) != 2 {
		return 15*60 + 15
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 15*60 + 15
	}
	return h*60 + m
}

func scaledLots(ctx EvalContext) int {
	mult := ctx.RiskMultiplier
	if mult <= 0 {
		return 0
	}
	lots := int(math.Round(float64(ctx.Settings.BaseLots) * mult))
	if lots < 1 {
		lots = 1
	}
	if lots > ctx.Settings.MaxLots {
		lots = ctx.Settings.MaxLots
	}
	return lots
}

func snapStep(snap *models.MarketSnapshot) int {
	if snap.StrikeStep > 0 {
		return snap.StrikeStep
	}
	return feed.StrikeStep(snap.Underlying)
}

func snapATM(snap *models.MarketSnapshot) int {
	return feed.RoundStrikeForStep(snap.Spot, snapStep(snap))
}

func findOption(snap *models.MarketSnapshot, targetStrike int, optType string) (models.OptionQuote, bool) {
	sym := feed.BuildOptionSymbol(snap.Underlying, snap.Expiry, targetStrike, optType)
	if q, ok := snap.Quotes[sym]; ok {
		return q, true
	}
	for _, item := range snap.Quotes {
		if item.Strike == targetStrike && item.OptionType == optType {
			return item, true
		}
	}
	// Fallback to nearest available strike of the same option type (handles irregular stock chain spacing).
	bestDist := math.MaxFloat64
	var best models.OptionQuote
	found := false
	for _, item := range snap.Quotes {
		if item.OptionType != optType || item.LTP <= 0 {
			continue
		}
		d := math.Abs(float64(item.Strike - targetStrike))
		if d < bestDist {
			bestDist = d
			best = item
			found = true
		}
	}
	return best, found
}

func makeTag(prefix string, step int, strike int, optType string) string {
	t := fmt.Sprintf("%s%d%d%s", prefix, step, strike%1000, optType)
	if len(t) > 20 {
		t = t[:20]
	}
	return t
}

func legDTE(now time.Time, expiry string, fallback int) int {
	if expiry == "" {
		return fallback
	}
	exp, err := time.ParseInLocation("2006-01-02", expiry, clock.IST)
	if err != nil {
		return fallback
	}
	istNow := now.In(clock.IST)
	nowDay := time.Date(istNow.Year(), istNow.Month(), istNow.Day(), 0, 0, 0, 0, clock.IST)
	return int(exp.Sub(nowDay).Hours() / 24)
}

func checkCommonExits(ctx EvalContext, legs []models.PositionLeg) []models.OrderIntent {
	if len(legs) == 0 {
		return nil
	}
	var exits []models.OrderIntent
	mins := clock.MinutesOfDayIST(ctx.Now)
	eodMins := parseExitMinutes(ctx.Settings.IntradayExitHHMM)

	for _, leg := range legs {
		q, ok := ctx.Snapshot.Quotes[leg.Tradingsymbol]
		curr := leg.CurrentPrice
		if ok {
			if leg.Side == "SELL" {
				curr = q.Ask
			} else {
				curr = q.Bid
			}
		}

		// 1. Intraday MIS mandatory exit (default 15:15 IST).
		if leg.Product == models.ProductMIS && mins >= eodMins {
			exits = append(exits, exitIntent(leg, curr, ctx.Snapshot.StepIndex, "MIS_EOD_EXIT"))
			continue
		}

		// 2. Positional NRML DTE exit rule — ALWAYS check the OPEN LEG's OWN expiry (not rolled snap.Expiry!).
		if leg.Product == models.ProductNRML {
			d := legDTE(ctx.Now, leg.Expiry, ctx.Snapshot.DTE)
			if d < 0 {
				exits = append(exits, exitIntent(leg, curr, ctx.Snapshot.StepIndex, "EXPIRY_SETTLED"))
				continue
			}
			if d <= ctx.Settings.NRMLMinDTEExit {
				exits = append(exits, exitIntent(leg, curr, ctx.Snapshot.StepIndex, "NRML_DTE_EXIT"))
				continue
			}
		}

		// 3. Leg-wise stop loss.
		if leg.StopLossPrice > 0 {
			if leg.Side == "SELL" && curr >= leg.StopLossPrice {
				exits = append(exits, exitIntent(leg, curr, ctx.Snapshot.StepIndex, "LEG_SL"))
				continue
			}
			if leg.Side == "BUY" && curr <= leg.StopLossPrice {
				exits = append(exits, exitIntent(leg, curr, ctx.Snapshot.StepIndex, "LEG_SL"))
				continue
			}
		}
	}
	return exits
}

func exitIntent(leg models.PositionLeg, limitPrice float64, step int, reason string) models.OrderIntent {
	exitSide := "BUY"
	if leg.Side == "BUY" {
		exitSide = "SELL"
	}
	return models.OrderIntent{
		Tag:             makeTag("X"+string(leg.Strategy), step, leg.Strike, leg.OptionType),
		Strategy:        leg.Strategy,
		GroupID:         leg.GroupID,
		Exchange:        leg.Exchange,
		Tradingsymbol:   leg.Tradingsymbol,
		Strike:          leg.Strike,
		OptionType:      leg.OptionType,
		Expiry:          leg.Expiry,
		TransactionType: exitSide,
		OrderType:       "LIMIT",
		Product:         leg.Product,
		Quantity:        leg.Quantity,
		Lots:            leg.Lots,
		LimitPrice:      round2(limitPrice),
		Reason:          reason,
		IsExit:          true,
	}
}

func exitAll(legs []models.PositionLeg, snap *models.MarketSnapshot, reason string) []models.OrderIntent {
	out := make([]models.OrderIntent, 0, len(legs))
	for _, leg := range legs {
		q, ok := snap.Quotes[leg.Tradingsymbol]
		curr := leg.CurrentPrice
		if ok {
			if leg.Side == "SELL" {
				curr = q.Ask
			} else {
				curr = q.Bid
			}
		}
		out = append(out, exitIntent(leg, curr, snap.StepIndex, reason))
	}
	return out
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
