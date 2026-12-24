package strategy

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/feed"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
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
	ForceManual     bool // true when user explicitly locked a strategy in MANUAL mode
	SuppressLegSL   bool // true on mid-day scheduled checkpoints when eval_sl_eod_only=true
}

// Strategy is implemented deterministically by P1-P5 and S0-S3.
type Strategy interface {
	ID() models.StrategyID
	Name() string
	Evaluate(ctx EvalContext) []models.OrderIntent
}

// Registry returns all playbook strategies (P1-P5 + S0 + legacy S1-S3) keyed by ID.
func Registry() map[models.StrategyID]Strategy {
	return map[models.StrategyID]Strategy{
		models.StrategyS0: NewS0Cash(),
		models.StrategyS1: NewS1IronFly(),
		models.StrategyS2: NewS2LongStraddle(),
		models.StrategyS3: NewS3Spread(),
		models.StrategyP1: NewP1Short7D(),
		models.StrategyP2: NewP2LongPhoenix8(),
		models.StrategyP3: NewP3CELong7DPhoenix4(),
		models.StrategyP4: NewP4CEShort7DPhoenix4(),
		models.StrategyP5: NewP5CFG120251(),
	}
}

// canEnterCommon blocks new entries during MIS EOD cutoff, delivery cutoff, or missing snapshot.
func canEnterCommon(ctx EvalContext, minBeforeEOD int) bool {
	if !ctx.AllowNewEntries || len(ctx.OpenLegs) > 0 || ctx.Snapshot == nil {
		return false
	}
	mins := clock.MinutesOfDayIST(ctx.Now)
	if ctx.Product == models.ProductMIS && mins >= parseExitMinutes(ctx.Settings.IntradayExitHHMM)-minBeforeEOD {
		return false
	}
	if ctx.Product == models.ProductNRML && !ctx.Snapshot.IsStock && ctx.Snapshot.DTE <= ctx.Settings.NRMLMinDTEExit {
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

// offExpiry excludes the other monthly series that Bhavcopy snapshots carry alongside snap.Expiry.
func offExpiry(snap *models.MarketSnapshot, q models.OptionQuote) bool {
	return snap.Expiry != "" && q.Expiry != "" && q.Expiry != snap.Expiry
}

// snapATM matches Straddle Lab's `_select_atm_v2`: picks the listed strike with BOTH CE and PE
// quotes (> 0) minimizing |strike - Spot|, iterating ascending so lower strike wins exact ties
// (e.g., spot 767.5 -> 765 instead of 770, 1127.5 -> 1125, 1365.0 -> 1360). Falls back to
// RoundStrikeForStep when the snapshot has no listed CE+PE pairs.
func snapATM(snap *models.MarketSnapshot) int {
	if snap != nil && len(snap.Quotes) > 0 && snap.Spot > 0 {
		hasCE := make(map[int]bool)
		hasPE := make(map[int]bool)
		for _, q := range snap.Quotes {
			if offExpiry(snap, q) || (q.LTP <= 0 && q.Bid <= 0 && q.Ask <= 0) {
				continue
			}
			if q.OptionType == "CE" {
				hasCE[q.Strike] = true
			} else if q.OptionType == "PE" {
				hasPE[q.Strike] = true
			}
		}
		var valid []int
		for k := range hasCE {
			if hasPE[k] {
				valid = append(valid, k)
			}
		}
		if len(valid) > 0 {
			sort.Ints(valid)
			best := valid[0]
			bestDist := math.Abs(float64(best) - snap.Spot)
			for _, k := range valid[1:] {
				d := math.Abs(float64(k) - snap.Spot)
				if d < bestDist { // strict < keeps lower strike on exact midpoint ties
					best = k
					bestDist = d
				}
			}
			return best
		}
	}
	return feed.RoundStrikeForStep(snap.Spot, snapStep(snap))
}

func tradingDTEOf(now time.Time, snap *models.MarketSnapshot) int {
	if snap == nil {
		return 0
	}
	if snap.Expiry != "" {
		return risk.TradingDaysToExpiry(now, snap.Expiry)
	}
	return snap.TradingDTE
}

func findOption(snap *models.MarketSnapshot, targetStrike int, optType string) (models.OptionQuote, bool) {
	sym := feed.BuildOptionSymbol(snap.Underlying, snap.Expiry, targetStrike, optType)
	if q, ok := snap.Quotes[sym]; ok {
		return q, true
	}
	for _, item := range snap.Quotes {
		if item.Strike == targetStrike && item.OptionType == optType && !offExpiry(snap, item) {
			return item, true
		}
	}
	bestDist := math.MaxFloat64
	var best models.OptionQuote
	found := false
	for _, item := range snap.Quotes {
		if item.OptionType != optType || item.LTP <= 0 || offExpiry(snap, item) {
			continue
		}
		d := math.Abs(float64(item.Strike - targetStrike))
		// Lower strike wins an exact tie, as in snapATM; map order must not decide.
		if d < bestDist || (found && d == bestDist && item.Strike < best.Strike) {
			bestDist = d
			best = item
			found = true
		}
	}
	return best, found
}

// makeTag creates a strictly 1-20 char ASCII alphanumeric Kite order tag (zero hyphens).
func makeTag(prefix string, step int, strike int, optType string) string {
	return kite.SanitizeTag(fmt.Sprintf("%s%d%d%s", prefix, step, strike%1000, optType))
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
		if leg.Status != "OPEN" {
			continue
		}
		q, ok := ctx.Snapshot.Quotes[leg.Tradingsymbol]
		curr := leg.CurrentPrice
		if ok {
			if leg.Side == "SELL" {
				curr = q.Ask
			} else {
				curr = q.Bid
			}
		}

		stopExit := func() bool {
			if ctx.Snapshot.Source == "bhavcopy" && !leg.OpenedAt.IsZero() && clock.TradingDateIST(leg.OpenedAt) == clock.TradingDateIST(ctx.Now) {
				return false
			}
			if ctx.SuppressLegSL || leg.StopLossPrice <= 0 {
				return false
			}
			hit, fill := EvalStandingGTTStopLoss(leg.Side, leg.StopLossPrice, q, curr)
			if hit {
				exits = append(exits, exitIntent(leg, fill, ctx.Snapshot.StepIndex, "LEG_SL"))
			}
			return hit
		}

		// 1. Intraday MIS mandatory exit (default 15:15 IST).
		if leg.Product == models.ProductMIS && mins >= eodMins {
			exits = append(exits, exitIntent(leg, curr, ctx.Snapshot.StepIndex, "MIS_EOD_EXIT"))
			continue
		}

		// Bhavcopy bars carry the whole day's range, so a resting GTT fills before any 15:05 cutoff exit.
		if ctx.Snapshot.Source == "bhavcopy" && stopExit() {
			continue
		}

		// 2. Side-aware physical settlement cutoff for stock options (Long E-4, Short E-1) & Index min DTE.
		isStock := ctx.Snapshot.IsStock
		if leg.Underlying != "" && leg.Underlying != "NIFTY" && leg.Underlying != "BANKNIFTY" {
			isStock = true
		}
		dv := risk.CheckDelivery(risk.CutoffEvalTime(ctx.Now, ctx.Snapshot.Source), isStock, leg.Side, leg.Expiry, ctx.Settings)
		if dv.ForceExit {
			exits = append(exits, exitIntent(leg, curr, ctx.Snapshot.StepIndex, "DELIVERY_CUTOFF"))
			continue
		}

		// 3. Positional NRML index DTE exit rule (using the open leg's OWN expiry).
		if leg.Product == models.ProductNRML && !isStock {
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

		// 4. Leg-wise stop loss (skipped on mid-day scheduled checkpoints when eval_sl_eod_only=true).
		// Uses exact standing GTT OHLC fill rules when Open/High/Low bar data is present.
		if stopExit() {
			continue
		}
	}
	return exits
}

// EvalStandingGTTStopLoss replicates Straddle Lab's exact standing-GTT stop-loss check:
//   - When OHLC bar data is present (Open/High/Low > 0):
//     * SELL (short, SL above entry): Open >= SL -> fill at Open (gap-through); else High >= SL -> fill at SL.
//     * BUY  (long,  SL below entry): 0 < Open <= SL -> fill at Open (gap-through); else 0 < Low <= SL -> fill at SL.
//   - Otherwise (tick / synthetic quote with Open=High=Low=0): compares fallbackClose against SL.
func EvalStandingGTTStopLoss(side string, slPrice float64, q models.OptionQuote, fallbackClose float64) (bool, float64) {
	if slPrice <= 0 {
		return false, 0
	}
	hasOHLC := q.Open > 0 || q.High > 0 || q.Low > 0
	if hasOHLC {
		if side == "SELL" {
			if q.Open >= slPrice {
				return true, round2(q.Open)
			}
			if q.High >= slPrice {
				return true, round2(slPrice)
			}
			return false, 0
		}
		if q.Open > 0 && q.Open <= slPrice {
			return true, round2(q.Open)
		}
		if q.Low > 0 && q.Low <= slPrice {
			return true, round2(slPrice)
		}
		return false, 0
	}
	if side == "SELL" && fallbackClose >= slPrice {
		return true, fallbackClose
	}
	if side == "BUY" && fallbackClose <= slPrice {
		return true, fallbackClose
	}
	return false, 0
}

// ApplyRecoveryMoveToCost implements Straddle Lab's `rec_mtc = True` on 2-leg recovery short strangles:
// when one leg closes (SL hit) and a single SELL recovery leg survives in the same GroupID,
// move its StopLossPrice down to min(StopLossPrice, EntryPrice) (breakeven).
// Returns true if StopLossPrice was lowered.
func ApplyRecoveryMoveToCost(leg *models.PositionLeg) bool {
	if leg == nil || leg.Status != "OPEN" || leg.PhoenixRound <= 0 || leg.Side != "SELL" {
		return false
	}
	if leg.EntryPrice > 0 && (leg.StopLossPrice <= 0 || leg.EntryPrice < leg.StopLossPrice) {
		leg.StopLossPrice = round2(leg.EntryPrice)
		leg.GTTTriggerPrice = leg.StopLossPrice
		return true
	}
	return false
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
		Underlying:      leg.Underlying,
		CycleID:         leg.CycleID,
		PhoenixRound:    leg.PhoenixRound,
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
		LimitPrice:      risk.SnapTick05(limitPrice),
		Reason:          reason,
		IsExit:          true,
	}
}

func exitAll(legs []models.PositionLeg, snap *models.MarketSnapshot, reason string) []models.OrderIntent {
	out := make([]models.OrderIntent, 0, len(legs))
	for _, leg := range legs {
		if leg.Status != "OPEN" {
			continue
		}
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

func filterLegs(legs []models.PositionLeg, id models.StrategyID) []models.PositionLeg {
	out := make([]models.PositionLeg, 0)
	for _, l := range legs {
		if l.Status == "OPEN" && l.Strategy == id {
			out = append(out, l)
		}
	}
	return out
}

// groupTotals computes true basket-level P&L including realized P&L of already-closed legs
// in the same GroupID, along with original entry credit/debit.
func groupTotals(legs []models.PositionLeg) (netCredit, initialDebit, groupRealized, totalPnL, peakMTM float64, mfeActive bool) {
	unreal := 0.0
	sumBuyEntry := 0.0
	seenRealized := make(map[string]float64)
	for _, l := range legs {
		if l.GroupNetCredit > netCredit {
			netCredit = l.GroupNetCredit
		}
		if l.GroupInitialDebit > initialDebit {
			initialDebit = l.GroupInitialDebit
		}
		if l.GroupPeakMTM > peakMTM {
			peakMTM = l.GroupPeakMTM
		}
		if l.MFEActivated {
			mfeActive = true
		}
		if l.Side == "BUY" {
			sumBuyEntry += l.EntryPrice * float64(l.Quantity)
		}
		unreal += l.UnrealizedPnL
		if l.GroupRealizedPnL != 0 {
			seenRealized[l.GroupID] = l.GroupRealizedPnL
		}
	}
	for _, r := range seenRealized {
		groupRealized += r
	}
	if initialDebit <= 0 {
		initialDebit = sumBuyEntry
	}
	totalPnL = groupRealized + unreal
	if totalPnL > peakMTM {
		peakMTM = totalPnL
	}
	return netCredit, initialDebit, groupRealized, totalPnL, peakMTM, mfeActive
}

// round2 rounds to 2 decimals.
func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// BuildPhoenixRecoveryIntents generates the exact recovery round orders from trading-strategies:
//   - P2 (backtester_v3.py): OTM+1 short strangle (or 7D trend-filtered directional leg if |trend7D| > 3.0%),
//     rec_sl_mult = 0.75, R1 PT = 35% (cap 3x), R2..R PT = 40% (cap 5x), rec_eff = 0.28, sizing ceil((remLoss*1.15)/target).
//   - P3 / P4 (single_leg_v3_1.py): OTM+1 Short CE, rec_sl_pct = 75%, R1 PT = 35% (cap 3x), R2..R PT = 40% (cap 3x),
//     sizing ceil(remLoss / (ep * ptPct * baseQty)).
func BuildPhoenixRecoveryIntents(cycle models.PhoenixCycle, snap *models.MarketSnapshot, cfg models.Settings, product models.ProductType, baseQty int) []models.OrderIntent {
	if snap == nil || cycle.CumulativeLoss <= 0 || cycle.RoundCurrent >= cycle.RoundMaxPlanned {
		return nil
	}
	roundNum := cycle.RoundCurrent + 1
	// Match single_leg_v3_1.py & backtester_v3.py: R1 uses 35% PT only on same-expiry recovery;
	// if R1 skips same expiry and opens on next monthly expiry, it uses rec_r2_pt = 40% (and R2+ uses 40%).
	ptPct := 0.35
	capMult := 3
	sameExpR1 := roundNum == 1 && (cycle.LastExpiry == "" || cycle.LastExpiry == snap.Expiry)
	if !sameExpR1 {
		ptPct = 0.40
		if cycle.Strategy == models.StrategyP2 {
			capMult = 5
		}
	}
	step := snapStep(snap)
	atm := snapATM(snap)
	groupID := fmt.Sprintf("%sR%d-%s-%s-%d", cycle.Strategy, roundNum, snap.Underlying, clock.TradingDateIST(snap.Timestamp), snap.StepIndex)

	// P3 / P4: Single-leg OTM+1 Short CE recovery (sorted strike index matching single_leg_v3_1.py).
	if cycle.Strategy == models.StrategyP3 || cycle.Strategy == models.StrategyP4 {
		recStrike := atm + step
		strikeSet := make(map[int]bool)
		var strikes []int
		for _, sq := range snap.Quotes {
			if !strikeSet[sq.Strike] && !offExpiry(snap, sq) {
				strikeSet[sq.Strike] = true
				strikes = append(strikes, sq.Strike)
			}
		}
		if len(strikes) >= 2 {
			sort.Ints(strikes)
			ai := -1
			for i, k := range strikes {
				if k == atm {
					ai = i
					break
				}
			}
			if ai >= 0 && ai+1 < len(strikes) {
				recStrike = strikes[ai+1]
			} else if ai >= 0 {
				return nil
			}
		}
		q, ok := findOption(snap, recStrike, "CE")
		if !ok || q.Bid <= 0.5 {
			return nil
		}
		estWin := q.Bid * ptPct * float64(baseQty)
		mult := min(capMult, max(1, int(math.Ceil(cycle.CumulativeLoss/math.Max(estWin, 1.0)))))
		qty := baseQty * mult
		lots := max(1, cycle.BaseLots*mult)
		slPrice := risk.SnapTick05(q.Bid * 1.75) // 75% SL per single_leg_v3_1.py
		return []models.OrderIntent{{
			Tag: makeTag(string(cycle.Strategy)+"R", snap.StepIndex, q.Strike, "CE"),
			Strategy: cycle.Strategy, GroupID: groupID, Underlying: snap.Underlying,
			CycleID: cycle.CycleID, PhoenixRound: roundNum, Exchange: "NFO",
			Tradingsymbol: q.Tradingsymbol, Strike: q.Strike, OptionType: "CE", Expiry: snap.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(q.Bid), Reason: fmt.Sprintf("PHOENIX_R%d_SHORT_CE", roundNum),
			StopLossPct: 0.75, StopLossPrice: slPrice, GroupNetCredit: round2(q.Bid * float64(qty)),
			GTTTriggerPrice: slPrice,
		}}
	}

	// P2: OTM+1 Short Strangle with 7D trend filter (threshold = 3.0% per backtester_v3.py long_phoenix_8).
	// Pick OTM+1 by sorted available strike index (strikes[atmIdx +/- 1]), falling back to atm +/- step.
	ceStrike, peStrike := atm+step, atm-step
	strikeSet := make(map[int]bool)
	var strikes []int
	for _, q := range snap.Quotes {
		if !strikeSet[q.Strike] && !offExpiry(snap, q) {
			strikeSet[q.Strike] = true
			strikes = append(strikes, q.Strike)
		}
	}
	if len(strikes) >= 3 {
		sort.Ints(strikes)
		atmIdx := 0
		bestDist := math.MaxFloat64
		for i, k := range strikes {
			if d := math.Abs(float64(k) - snap.Spot); d < bestDist {
				bestDist = d
				atmIdx = i
			}
		}
		ceStrike = strikes[min(len(strikes)-1, atmIdx+1)]
		peStrike = strikes[max(0, atmIdx-1)]
	}
	ceQ, okCE := findOption(snap, ceStrike, "CE")
	peQ, okPE := findOption(snap, peStrike, "PE")
	// Match backtester_v3.py line 676: require BOTH OTM+1 quotes valid (> 0.5) before trend filter.
	if !okCE || !okPE || ceQ.Bid <= 0.5 || peQ.Bid <= 0.5 {
		return nil
	}
	sellCE, sellPE := true, true
	if snap.Trend7DPct > 3.0 {
		sellCE = false
	} else if snap.Trend7DPct < -3.0 {
		sellPE = false
	}
	netCr := 0.0
	if sellCE {
		netCr += ceQ.Bid
	}
	if sellPE {
		netCr += peQ.Bid
	}
	if netCr <= 0.5 {
		return nil
	}
	targetPerBaseLot := netCr * 0.28 * float64(baseQty) // rec_eff = 0.28
	needMult := (cycle.CumulativeLoss * 1.15) / math.Max(1.0, targetPerBaseLot)
	mult := min(capMult, max(1, int(math.Ceil(needMult))))
	qty := baseQty * mult
	lots := max(1, cycle.BaseLots*mult)

	refY := netCr
	if sellCE && sellPE {
		refY = math.Min(ceQ.Bid, peQ.Bid)
	}
	slOff := refY * 0.75 // rec_sl_mult = 0.75
	groupCredit := round2(netCr * float64(qty))

	out := make([]models.OrderIntent, 0, 2)
	if sellCE {
		sl := risk.SnapTick05(ceQ.Bid + slOff)
		out = append(out, models.OrderIntent{
			Tag: makeTag("P2R", snap.StepIndex, ceQ.Strike, "CE"),
			Strategy: models.StrategyP2, GroupID: groupID, Underlying: snap.Underlying,
			CycleID: cycle.CycleID, PhoenixRound: roundNum, Exchange: "NFO",
			Tradingsymbol: ceQ.Tradingsymbol, Strike: ceQ.Strike, OptionType: "CE", Expiry: snap.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(ceQ.Bid), Reason: fmt.Sprintf("PHOENIX_R%d_SHORT_CE", roundNum),
			StopLossPrice: sl, GroupNetCredit: groupCredit, GTTTriggerPrice: sl,
		})
	}
	if sellPE {
		sl := risk.SnapTick05(peQ.Bid + slOff)
		out = append(out, models.OrderIntent{
			Tag: makeTag("P2R", snap.StepIndex, peQ.Strike, "PE"),
			Strategy: models.StrategyP2, GroupID: groupID, Underlying: snap.Underlying,
			CycleID: cycle.CycleID, PhoenixRound: roundNum, Exchange: "NFO",
			Tradingsymbol: peQ.Tradingsymbol, Strike: peQ.Strike, OptionType: "PE", Expiry: snap.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: product, Quantity: qty, Lots: lots,
			LimitPrice: risk.SnapTick05(peQ.Bid), Reason: fmt.Sprintf("PHOENIX_R%d_SHORT_PE", roundNum),
			StopLossPrice: sl, GroupNetCredit: groupCredit, GTTTriggerPrice: sl,
		})
	}
	return out
}
