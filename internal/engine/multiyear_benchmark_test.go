//go:build benchmark

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/config"
	"kite-edge/internal/feed"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
	"kite-edge/internal/store"
	"kite-edge/internal/strategy"
)

const bmCapital = 1250000.0

var (
	bmAll = []string{"NIFTY", "BANKNIFTY", "BHARTIARTL", "HDFCBANK", "ICICIBANK", "INFY", "LT", "RELIANCE", "SBIN", "TCS"}
	bmIdx = bmAll[:2]
	bmStk = bmAll[2:]
)

type bmSpec struct {
	Name         string
	Symbols      []string
	Prio         []models.StrategyID
	Baskets      int
	MaxLots      int
	Cooldown     int
	MaxEntries   int
	P2Cap        int
	P2NoPhx      bool
	NoRecMargin  bool
	KillSwitch   bool
	ScannerOrder bool
	EngineMode   bool
	Unlimited    bool
	Pure         bool
	Slippage     float64
	Wings        float64
	HoldWings    bool
	NoBuffer     bool
	PerStratGate bool
	VIXMin       float64
}

type bmStat struct {
	N   int
	PnL float64
}

type bmTrade struct {
	Key    string
	Strat  string
	Sym    string
	Group  string
	Opened string
	Closed string
	Reason string
	Entry  float64
	Exit   float64
	Qty    int
	Net    float64
	Cycle  string
	Round  int
}

type bmOpen struct {
	Key, Sym string
	Unreal   float64
}

type bmResult struct {
	Spec               bmSpec
	Years              map[string]float64
	Total              float64
	OpenUnreal         float64
	OpenLegs           []bmOpen
	Charges            float64
	MaxDD              float64
	MaxDDDate          string
	WorstDay           float64
	WorstDayDate       string
	WorstGap           float64
	WorstGapDesc       string
	WorstBasket        float64
	WorstBasketDesc    string
	PeakMargin         float64
	PeakMarginDate     string
	DaysOverEquity     int
	RecoveryOverEquity int
	RecoveryOpened     int
	ByStrat            map[string]bmStat
	Events             map[string]int
	Cycles             map[string]int
	CycleLoss          map[string]float64
	SLExact            int
	SLRange            int
	SLBad              []string
	SLRangeInfo        []string
	SameBarStop        int
	GhostTrades        int
	Trades             []bmTrade
	Months             map[string]float64

	prevMTM, peakMTM float64
	prevBasket       map[string]float64
	recSeen          map[string]bool
}

type bmRun struct {
	legCycle map[string]models.PositionLeg
	spec     bmSpec
	eng      *Engine
	st       *store.Store
	res      *bmResult
	seq      int
}

func newBMRun(t *testing.T, spec bmSpec, ds *feed.BhavcopyDataset, bhavDir string) *bmRun {
	t.Helper()
	paths, err := config.ResolvePaths(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(paths)
	if err != nil {
		t.Fatal(err)
	}
	cfg := mgr.Get()
	cfg.DefaultProduct = models.ProductNRML
	cfg.MarginCapitalINR = bmCapital
	cfg.CompoundProfitsForMargin = false
	cfg.BaseLots = 1
	cfg.MaxLots = spec.MaxLots
	cfg.PhoenixReservePct = 30
	cfg.DeliveryCutoffsEnabled = true
	cfg.SlippagePts = 0.5
	if spec.Slippage > 0 {
		cfg.SlippagePts = spec.Slippage
	}
	cfg.MaxConcurrentBaskets = spec.Baskets
	cfg.MaxEntriesPerDay = spec.MaxEntries
	cfg.ReentryCooldownMin = spec.Cooldown
	cfg.BhavcopyDir = bhavDir
	cfg.AIMode = models.AIModeMock
	cfg.SelectionMode = models.SelectManual
	cfg.ManualStrategy = models.StrategyS0
	cfg.ScannerEnabled = false
	enabled := map[string]bool{"S0": true}
	for _, s := range spec.Prio {
		enabled[string(s)] = true
	}
	for _, s := range []string{"P1", "P2", "P3", "P4", "P5", "S1", "S2", "S3"} {
		if !enabled[s] {
			enabled[s] = false
		}
	}
	cfg.EnabledStrategies = enabled
	if spec.EngineMode {
		cfg.SelectionMode = models.SelectAutoAI
		cfg.ScannerEnabled = true
	}
	if !spec.KillSwitch {
		cfg.MaxDailyLossINR = 1e12
		cfg.NRMLMaxDailyLossINR = 1e12
	}
	if spec.Unlimited || spec.Pure {
		cfg.MarginCapitalINR = 1e10
		cfg.MaxConcurrentBaskets, cfg.MaxEntriesPerDay, cfg.MaxLots, cfg.ReentryCooldownMin = 100, 20, 50, 0
		cfg.MaxDailyOrders = 100000
		cfg.PhoenixMaxCycleLossINR = 1e12
		spec.Baskets, spec.MaxEntries, spec.MaxLots, spec.Cooldown = 100, 20, 50, 0
	}
	if spec.Pure {
		cfg.DeliveryCutoffsEnabled = false
		cfg.SlippagePts = 0
	}
	got, err := mgr.Update(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxLots != spec.MaxLots || got.MaxConcurrentBaskets != spec.Baskets || got.ReentryCooldownMin != spec.Cooldown || got.MaxEntriesPerDay != spec.MaxEntries {
		t.Fatalf("%s: config sanitised: lots %d baskets %d cooldown %d entries %d", spec.Name, got.MaxLots, got.MaxConcurrentBaskets, got.ReentryCooldownMin, got.MaxEntriesPerDay)
	}
	st, err := store.Open(paths.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	kc := kite.NewClient("/nonexistent/kite", paths.KiteConfig, false, func() bool { return false })
	eng := New(paths, mgr, st, kc, false)
	eng.prepareVirtualSession(models.ModeReplay, models.AIModeMock, "", 0, true)
	eng.activeFeed = feed.NewUniverseBhavcopyReplayFeed(eng.virtualClk, ds, spec.Symbols[0], spec.Symbols)
	r := &bmRun{spec: spec, eng: eng, st: st, res: &bmResult{
		Spec: spec, Months: map[string]float64{}, Years: map[string]float64{}, ByStrat: map[string]bmStat{}, Events: map[string]int{},
		Cycles: map[string]int{}, CycleLoss: map[string]float64{}, prevBasket: map[string]float64{}, recSeen: map[string]bool{},
	}}
	if spec.Wings > 0 {
		eng.strategies[models.StrategyP1] = &bmFly{Strategy: eng.strategies[models.StrategyP1], r: r}
	}
	return r
}

// bmFly turns P1's short straddle into an iron fly using listed, traded wing strikes only.
type bmFly struct {
	strategy.Strategy
	r *bmRun
}

func bmWing(snap *models.MarketSnapshot, atm int, opt string, target float64) (models.OptionQuote, bool) {
	var best models.OptionQuote
	found := false
	for _, q := range snap.Quotes {
		if q.OptionType != opt || q.Expiry != snap.Expiry || q.LTP <= 0 || q.Volume <= 0 {
			continue
		}
		if (opt == "CE" && q.Strike <= atm) || (opt == "PE" && q.Strike >= atm) {
			continue
		}
		d, bd := math.Abs(float64(q.Strike)-target), math.Abs(float64(best.Strike)-target)
		if !found || d < bd || (d == bd && math.Abs(float64(q.Strike-atm)) < math.Abs(float64(best.Strike-atm))) {
			best, found = q, true
		}
	}
	return best, found
}

func (f *bmFly) Evaluate(ctx strategy.EvalContext) []models.OrderIntent {
	out := f.Strategy.Evaluate(ctx)
	snap := ctx.Snapshot
	if len(ctx.OpenLegs) == 0 {
		if len(out) != 2 {
			return out
		}
		atm := out[0].Strike
		ce, ok1 := bmWing(snap, atm, "CE", snap.Spot*(1+f.r.spec.Wings))
		pe, ok2 := bmWing(snap, atm, "PE", snap.Spot*(1-f.r.spec.Wings))
		if !ok1 || !ok2 {
			f.r.res.Events["fly_skip:no_traded_wing"]++
			return nil
		}
		qty := out[0].Quantity
		net := out[0].GroupNetCredit - (ce.Ask+pe.Ask)*float64(qty)
		if net <= 0 {
			f.r.res.Events["fly_skip:no_net_credit"]++
			return nil
		}
		wings := make([]models.OrderIntent, 0, 4)
		for i, q := range []models.OptionQuote{ce, pe} {
			w := out[i]
			w.Tradingsymbol, w.Strike, w.TransactionType = q.Tradingsymbol, q.Strike, "BUY"
			w.LimitPrice, w.StopLossPrice, w.GTTTriggerPrice = q.Ask, 0, 0
			w.Reason = "P1_FLY_WING_" + w.OptionType
			wings = append(wings, w)
		}
		all := append(wings, out...)
		for i := range all {
			all[i].GroupNetCredit = math.Round(net*100) / 100
		}
		return all
	}

	closing := map[string]bool{}
	for _, x := range out {
		closing[x.Tradingsymbol+x.GroupID] = true
	}
	shortsLeft := map[string]int{}
	stopped := map[string]bool{}
	for _, l := range ctx.OpenLegs {
		if l.Side != "SELL" {
			continue
		}
		if closing[l.Tradingsymbol+l.GroupID] {
			stopped[l.GroupID+l.OptionType] = true
		} else {
			shortsLeft[l.GroupID]++
		}
	}
	for _, l := range ctx.OpenLegs {
		if l.Side != "BUY" || closing[l.Tradingsymbol+l.GroupID] {
			continue
		}
		paired := !f.r.spec.HoldWings && stopped[l.GroupID+l.OptionType]
		if !paired && shortsLeft[l.GroupID] > 0 {
			continue
		}
		q, ok := snap.Quotes[l.Tradingsymbol]
		price := l.CurrentPrice
		if ok {
			price = q.Bid
		}
		out = append(out, models.OrderIntent{
			Strategy: l.Strategy, GroupID: l.GroupID, Underlying: l.Underlying, Exchange: l.Exchange,
			Tradingsymbol: l.Tradingsymbol, Strike: l.Strike, OptionType: l.OptionType, Expiry: l.Expiry,
			TransactionType: "SELL", OrderType: "LIMIT", Product: l.Product, Quantity: l.Quantity, Lots: l.Lots,
			LimitPrice: price, Reason: "WING_EXIT", IsExit: true,
		})
	}
	for _, x := range out {
		if x.TransactionType != "SELL" {
			continue
		}
		if q, ok := snap.Quotes[x.Tradingsymbol]; !ok || q.Volume <= 0 {
			f.r.res.Events["fly_wing_exit_untraded_day"]++
		}
	}
	return out
}

// budgetFly replaces the engine's naked-straddle margin with a hedged estimate (not SPAN).
func (r *bmRun) budgetFly(cfg models.Settings, snap *models.MarketSnapshot, entries []models.OrderIntent, avail float64) []models.OrderIntent {
	e := r.eng
	for i := range entries {
		in := &entries[i]
		q, ok := snap.Quotes[in.Tradingsymbol]
		if !ok {
			continue
		}
		lr := risk.CheckEntryLiquidity(q, in.TransactionType, in.Quantity, snap.IsStock, cfg)
		if !lr.Allowed {
			r.res.Events["fly_skip:liquidity"]++
			return nil
		}
		in.LimitPrice = lr.CappedLimit
	}
	atm, width := entries[2].Strike, 0
	for _, w := range entries[:2] {
		width = max(width, int(math.Abs(float64(w.Strike-atm))))
	}
	qty := float64(entries[0].Quantity)
	need := math.Max(0, float64(width)*qty-entries[0].GroupNetCredit)
	if !r.spec.NoBuffer {
		need += 0.02 * snap.Spot * qty
	}
	if need > avail {
		r.res.Events["fly_skip:margin"]++
		return nil
	}
	e.mu.Lock()
	e.sessLocked().groupMargins[entries[0].GroupID] = need
	e.mu.Unlock()
	return entries
}

var bmVIXDates []string
var bmVIX = map[string]float64{}

func bmPrevVIX(day string) float64 {
	i := sort.SearchStrings(bmVIXDates, day)
	if i == 0 {
		return 0
	}
	return bmVIX[bmVIXDates[i-1]]
}

// recoveryMargin reserves a notional short margin for recovery baskets, which the engine
// otherwise values at zero for P2/P3 (BUY-leg debit only).
func (r *bmRun) recoveryMargin() {
	e := r.eng
	up := e.activeFeed.(feed.UniverseProvider)
	e.mu.Lock()
	defer e.mu.Unlock()
	sess := e.sessLocked()
	type g struct {
		und             string
		legs, lots, qty int
	}
	groups := map[string]*g{}
	for _, l := range sess.openLegs {
		if l.PhoenixRound <= 0 || r.res.recSeen[l.GroupID] {
			continue
		}
		x := groups[l.GroupID]
		if x == nil {
			x = &g{und: l.Underlying}
			groups[l.GroupID] = x
		}
		x.legs++
		x.lots = max(x.lots, l.Lots)
		x.qty = max(x.qty, l.Quantity)
	}
	ids := make([]string, 0, len(groups))
	for id := range groups {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		x := groups[id]
		r.res.recSeen[id] = true
		r.res.RecoveryOpened++
		if r.spec.NoRecMargin {
			continue
		}
		snap := up.SnapshotFor(x.und)
		if snap == nil {
			continue
		}
		strat := models.StrategyP4
		if x.legs >= 2 {
			strat = models.StrategyP1
		}
		sess.groupMargins[id] = risk.EstimateStrategyMargin(strat, snap.IsStock, snap.Spot, x.qty, x.lots, 0)
		cfg := e.cfgMgr.Get()
		if e.marginUsedLocked(sess) > effectiveEquityBase(cfg, sess.realizedPnL, sess.unrealizedPnL) {
			r.res.RecoveryOverEquity++
		}
	}
}

func (r *bmRun) enter(ctx context.Context) {
	e := r.eng
	up := e.activeFeed.(feed.UniverseProvider)
	e.mu.RLock()
	sess := e.sessLocked()
	now := e.activeClk.Now()
	tripped := sess.riskGuard.IsTripped()
	lastExit := sess.lastExitTime
	snapP := sess.lastSnapshot
	e.mu.RUnlock()
	if tripped {
		return
	}
	cfg := e.mergeRuntimeFOBan(e.cfgMgr.Get(), now)
	if cfg.ReentryCooldownMin > 0 && !lastExit.IsZero() && now.Sub(lastExit) < time.Duration(cfg.ReentryCooldownMin)*time.Minute {
		return
	}
	gate := func() ([]models.PositionLeg, bool) {
		e.mu.RLock()
		defer e.mu.RUnlock()
		open := append([]models.PositionLeg(nil), sess.openLegs...)
		return open, countOpenBaskets(open) < cfg.MaxConcurrentBaskets && sess.entriesToday < cfg.MaxEntriesPerDay
	}
	if r.spec.ScannerOrder {
		if _, ok := gate(); ok {
			e.tryScannerEntries(ctx, sess, snapP, cfg, models.ModeReplay, now, models.ProductNRML, 1.0, "NEUTRAL", sess.realizedPnL+sess.unrealizedPnL, time.Time{})
		}
		return
	}
	for _, sid := range r.spec.Prio {
		for _, sym := range r.spec.Symbols {
			open, ok := gate()
			if !ok {
				return
			}
			if r.spec.PerStratGate {
				var mine []models.PositionLeg
				for _, l := range open {
					if l.Strategy == sid {
						mine = append(mine, l)
					}
				}
				open = mine
			}
			if hasOpenLegForUnderlying(open, sym) {
				continue
			}
			if r.spec.VIXMin > 0 && sid == models.StrategyP2 && bmPrevVIX(clock.TradingDateIST(now)) < r.spec.VIXMin {
				continue
			}
			base := up.SnapshotFor(sym)
			if base == nil {
				continue
			}
			snaps := []*models.MarketSnapshot{base}
			if sid == models.StrategyP5 && len(base.MonthlyExpiries) > 1 {
				snaps = snaps[:0]
				for _, exp := range base.MonthlyExpiries {
					cp := *base
					cp.Expiry = exp
					cp.TradingDTE = risk.TradingDaysToExpiry(now, exp)
					if et, err := time.ParseInLocation("2006-01-02", exp, clock.IST); err == nil {
						cp.DTE = int(math.Round(et.Sub(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, clock.IST)).Hours() / 24.0))
					}
					snaps = append(snaps, &cp)
				}
			}
			var entries []models.OrderIntent
			use := base
			for _, s := range snaps {
				for _, in := range e.strategies[sid].Evaluate(strategy.EvalContext{
					Now: now, Snapshot: s, Settings: cfg, Product: models.ProductNRML, AllowNewEntries: true,
					RiskMultiplier: 1.0, DirectionHint: "NEUTRAL", SessionMTM: sess.realizedPnL + sess.unrealizedPnL,
				}) {
					if !in.IsExit {
						entries = append(entries, in)
					}
				}
				if len(entries) > 0 {
					use = s
					break
				}
			}
			if len(entries) == 0 {
				continue
			}
			for i := range entries {
				r.seq++
				entries[i].Tag = fmt.Sprintf("BM%d", r.seq)
				entries[i].GroupID += "-" + sym
				if entries[i].CycleID != "" {
					entries[i].CycleID += "-" + sym
				}
			}
			budgetAs := sid
			if sid == models.StrategyP2 && r.spec.P2NoPhx {
				budgetAs = models.StrategyP5
			}
			var budgeted []models.OrderIntent
			if sid == models.StrategyP1 && r.spec.Wings > 0 {
				e.mu.RLock()
				avail := e.availableFreshEntryFundsLocked(sess, cfg)
				e.mu.RUnlock()
				budgeted = r.budgetFly(cfg, use, entries, avail)
			} else {
				budgeted = e.filterAndBudgetEntries(ctx, sess, use, cfg, budgetAs, entries, now, models.ModeReplay)
			}
			if len(budgeted) == 0 {
				continue
			}
			if sid == models.StrategyP2 && r.spec.P2Cap > 0 {
				for i := range budgeted {
					if p := budgeted[i].PendingPhoenix; p != nil {
						p.RoundMaxPlanned = min(p.RoundMaxPlanned, r.spec.P2Cap)
					}
				}
			}
			e.executeBasketWithRollback(ctx, sess, use, cfg, budgeted, models.ModeReplay)
		}
	}
}

// checkStops verifies each LEG_SL fill against the day's bar: gap-through fills at Open,
// an intraday breach at the stop, both with 0.50 adverse slippage.
func (r *bmRun) checkStops(pre map[string]models.PositionLeg, date string) {
	up := r.eng.activeFeed.(feed.UniverseProvider)
	trades, _ := r.st.ListClosedTradesByMode(models.ModeReplay, 40)
	for _, tr := range trades {
		if tr.TradingDate != date || tr.ExitReason != "LEG_SL" {
			continue
		}
		leg, ok := pre[tr.ID]
		if !ok {
			r.res.SameBarStop++
			continue
		}
		snap := up.SnapshotFor(leg.Underlying)
		if snap == nil {
			r.res.SLBad = append(r.res.SLBad, date+" "+tr.Symbol+" no snapshot")
			continue
		}
		q, ok := snap.Quotes[tr.Symbol]
		if !ok {
			r.res.SLBad = append(r.res.SLBad, date+" "+tr.Symbol+" no quote")
			continue
		}
		var base, exp, lo, hi float64
		slip := r.eng.cfgMgr.Get().SlippagePts
		if leg.Side == "SELL" {
			base = tr.ExitPrice - slip
			exp = math.Max(q.Open, leg.StopLossPrice)
			lo, hi = q.Open, q.High
		} else {
			base = tr.ExitPrice + slip
			exp = math.Min(q.Open, leg.StopLossPrice)
			lo, hi = q.Low, q.Open
		}
		switch {
		case math.Abs(base-exp) <= 0.051:
			r.res.SLExact++
		case base >= lo-0.051 && base <= hi+0.051:
			r.res.SLRangeInfo = append(r.res.SLRangeInfo, fmt.Sprintf("%s %s %s side=%s R%d mfe=%v exit=%.2f preSL=%.2f entry=%.2f O=%.2f H=%.2f L=%.2f", date, leg.Strategy, tr.Symbol, leg.Side, leg.PhoenixRound, leg.MFEActivated, tr.ExitPrice, leg.StopLossPrice, leg.EntryPrice, q.Open, q.High, q.Low))
			r.res.SLRange++
		default:
			r.res.SLBad = append(r.res.SLBad, fmt.Sprintf("%s %s side=%s exit=%.2f sl=%.2f O=%.2f H=%.2f L=%.2f C=%.2f", date, tr.Symbol, leg.Side, tr.ExitPrice, leg.StopLossPrice, q.Open, q.High, q.Low, q.LTP))
		}
	}
}

func (r *bmRun) measure(date string) {
	e, res := r.eng, r.res
	e.mu.Lock()
	defer e.mu.Unlock()
	sess := e.sessLocked()
	unreal := 0.0
	basket := map[string]float64{}
	desc := map[string]string{}
	for _, l := range sess.openLegs {
		unreal += l.UnrealizedPnL
		basket[l.GroupID] += l.UnrealizedPnL
		desc[l.GroupID] = fmt.Sprintf("%s %s", l.Strategy, l.Underlying)
	}
	for id := range basket {
		basket[id] += sess.groupRealizedPnL[id]
	}
	for id := range res.prevBasket {
		if _, ok := basket[id]; !ok {
			d := sess.groupRealizedPnL[id] - res.prevBasket[id]
			if d < res.WorstGap {
				res.WorstGap, res.WorstGapDesc = d, id+" on "+date
			}
		}
	}
	for id, v := range basket {
		if d := v - res.prevBasket[id]; d < res.WorstGap {
			res.WorstGap, res.WorstGapDesc = d, fmt.Sprintf("%s (%s) on %s", id, desc[id], date)
		}
	}
	res.prevBasket = basket

	mtm := sess.realizedPnL + unreal
	if d := mtm - res.prevMTM; d < res.WorstDay {
		res.WorstDay, res.WorstDayDate = d, date
	}
	res.Months[date[:7]] += mtm - res.prevMTM
	res.prevMTM = mtm
	res.peakMTM = math.Max(res.peakMTM, mtm)
	if dd := res.peakMTM - mtm; dd > res.MaxDD {
		res.MaxDD, res.MaxDDDate = dd, date
	}
	mu := e.marginUsedLocked(sess)
	if mu > res.PeakMargin {
		res.PeakMargin, res.PeakMarginDate = mu, date
	}
	if mu > effectiveEquityBase(e.cfgMgr.Get(), sess.realizedPnL, unreal) {
		res.DaysOverEquity++
	}
}

var bmDigits = regexp.MustCompile(`[0-9]+`)

var bmSkipRe = regexp.MustCompile(`max loss ₹(\d+)\), available ₹(-?\d+) / cycle cap ₹(\d+)`)

func (r *bmRun) classifyEvents(t *testing.T) {
	var all []models.EngineEvent
	for off := 0; ; off += 5000 {
		page, total, err := r.st.QueryEvents(5000, off, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page...)
		if len(all) >= total || len(page) == 0 {
			break
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	if p := os.Getenv("BENCH_EVENTS"); p != "" {
		b, _ := json.Marshal(all)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ev := r.res.Events
	lastBlock := ""
	for _, x := range all {
		m := x.Message
		switch {
		case strings.Contains(m, "Deferred Phoenix"):
			cat := "other"
			switch {
			case strings.Contains(m, "max_lots cap"):
				cat = "max_lots"
			case strings.Contains(m, "combined open lots"):
				cat = "combined_open_lots"
			case strings.Contains(m, "daily order"):
				cat = "max_daily_orders"
			case strings.Contains(m, "ban list"):
				cat = "fo_ban"
			case strings.Contains(m, "max_concurrent_baskets"):
				cat = "max_concurrent_baskets"
			case strings.Contains(m, "needs ₹"):
				cat = "margin"
			case strings.Contains(m, "Liquidity guard"):
				cat = "liquidity"
			case x.Category == "DELIVERY":
				cat = "delivery"
			case strings.Contains(m, "order rejected"):
				switch {
				case strings.Contains(lastBlock, "max_lots"):
					cat = "max_lots"
				case strings.Contains(lastBlock, "combined open lots"):
					cat = "combined_open_lots"
				case strings.Contains(lastBlock, "daily order"):
					cat = "max_daily_orders"
				case strings.Contains(lastBlock, "ban"):
					cat = "fo_ban"
				case strings.Contains(lastBlock, "duplicate"):
					cat = "duplicate_tag"
				default:
					cat = "rejected_other"
				}
			}
			if cat == "other" {
				cat += " " + x.Category + " " + bmDigits.ReplaceAllString(m[strings.Index(m, "): ")+1:], "N")
			}
			ev["rec_skip:"+cat]++
		case strings.Contains(m, "Blocked exit"):
			if strings.Contains(m, "duplicate") {
				ev["exit_blocked_duplicate_tag"]++
			} else {
				ev["exit_blocked_other"]++
			}
		case strings.Contains(m, "] Blocked BUY ") || strings.Contains(m, "] Blocked SELL "):
			lastBlock = m
			ev["order_blocked"]++
		case x.Category == "PHOENIX" && strings.Contains(m, "] Skipped "):
			if g := bmSkipRe.FindStringSubmatch(m); g != nil {
				loss, _ := strconv.Atoi(g[1])
				cp, _ := strconv.Atoi(g[3])
				if loss > cp {
					ev["entry_skip:phoenix_max_cycle_loss_inr"]++
				} else {
					ev["entry_skip:phoenix_margin"]++
				}
			} else {
				ev["entry_skip:phoenix_other"]++
			}
		case strings.Contains(m, "entry: required margin"):
			ev["entry_skip:margin"]++
		case x.Category == "RISK" && strings.Contains(m, "] Blocked P") && strings.Contains(m, " entry:"):
			ev["entry_skip:single_debit_cap"]++
		case strings.Contains(m, "Liquidity guard blocked"):
			ev["entry_skip:liquidity"]++
		case strings.Contains(m, "Partial multi-leg fill"):
			ev["partial_entry_rollback"]++
		case strings.Contains(m, "EXIT_PENDING_MANUAL"):
			ev["exit_pending_manual"]++
		case strings.Contains(m, "Black-Scholes"):
			ev["black_scholes_mtm"]++
		case strings.Contains(m, "No Bhavcopy bar for open leg"):
			ev["open_leg_missing_bar"]++
		case strings.Contains(m, "Half-filled recovery"), strings.Contains(m, "half-recovery"):
			ev["half_filled_recovery"]++
		case x.Category == "KILL_SWITCH" && x.Level == "CRITICAL":
			ev["kill_switch_trip"]++
		}
	}
}

func (r *bmRun) finish(t *testing.T) {
	r.classifyEvents(t)
	res := r.res
	trades, err := r.st.ListClosedTradesByMode(models.ModeReplay, 1000000)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(trades, func(i, j int) bool {
		a, b := trades[i], trades[j]
		if a.TradingDate != b.TradingDate {
			return a.TradingDate < b.TradingDate
		}
		if a.Symbol != b.Symbol {
			return a.Symbol < b.Symbol
		}
		return a.ID < b.ID
	})
	byGroup := map[string]float64{}
	for _, tr := range trades {
		sym := ""
		for _, s := range r.spec.Symbols {
			if strings.HasPrefix(tr.Symbol, s) && len(s) > len(sym) {
				sym = s
			}
		}
		if sym == "" {
			res.GhostTrades++
		}
		res.Years[tr.TradingDate[:4]] += tr.NetPnL
		res.Total += tr.NetPnL
		res.Charges += tr.Charges
		st := res.ByStrat[string(tr.Strategy)]
		st.N++
		st.PnL += tr.NetPnL
		res.ByStrat[string(tr.Strategy)] = st
		byGroup[tr.GroupID] += tr.NetPnL
		opened := tr.OpenedAt.In(clock.IST).Format("2006-01-02")
		res.Trades = append(res.Trades, bmTrade{
			Key: fmt.Sprintf("%s|%s|%s|%s", tr.Strategy, tr.Symbol, tr.Side, opened), Strat: string(tr.Strategy), Sym: tr.Symbol,
			Group: tr.GroupID, Opened: opened, Closed: tr.TradingDate, Reason: tr.ExitReason,
			Entry: tr.EntryPrice, Exit: tr.ExitPrice, Qty: tr.Quantity, Net: tr.NetPnL,
			Cycle: r.legCycle[tr.GroupID].CycleID, Round: r.legCycle[tr.GroupID].PhoenixRound,
		})
	}
	sess := r.eng.sessions[models.ModeReplay]
	for _, l := range sess.openLegs {
		res.OpenUnreal += l.UnrealizedPnL
		byGroup[l.GroupID] += l.UnrealizedPnL
		res.OpenLegs = append(res.OpenLegs, bmOpen{
			Key: fmt.Sprintf("%s|%s|%s|%s", l.Strategy, l.Tradingsymbol, l.Side, l.OpenedAt.In(clock.IST).Format("2006-01-02")),
			Sym: l.Tradingsymbol, Unreal: l.UnrealizedPnL,
		})
	}
	ids := make([]string, 0, len(byGroup))
	for id := range byGroup {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if byGroup[id] < res.WorstBasket {
			res.WorstBasket, res.WorstBasketDesc = byGroup[id], id
		}
	}
	for _, c := range sess.phoenixCycles {
		res.Cycles[c.Status]++
		res.CycleLoss[c.Status] += c.CumulativeLoss
	}
}

func TestMultiyearBenchmark(t *testing.T) {
	root, err := filepath.Abs("../../../trading-strategies")
	if err != nil {
		t.Fatal(err)
	}
	bhavDir := filepath.Join(root, "nse_fo_bhavcopy")
	out := os.Getenv("BENCH_OUT")
	if out == "" {
		t.Skip("BENCH_OUT not set")
	}
	specsRaw, err := os.ReadFile(os.Getenv("BENCH_SPECS"))
	if err != nil {
		t.Fatal(err)
	}
	var specs []bmSpec
	if err := json.Unmarshal(specsRaw, &specs); err != nil {
		t.Fatal(err)
	}

	files, err := filepath.Glob(filepath.Join(bhavDir, "*", "*", "*.zip"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var dates []string
	for _, f := range files {
		d := filepath.Base(f)[:10]
		if _, err := time.Parse("2006-01-02", d); err == nil && d >= "2021-01-01" && d <= "2026-12-23" && !seen[d] {
			seen[d] = true
			dates = append(dates, d)
		}
	}
	sort.Strings(dates)
	if to := os.Getenv("BENCH_TO"); to != "" {
		dates = dates[:sort.SearchStrings(dates, to)]
	}

	ds := &feed.BhavcopyDataset{Dates: dates, ByDaySym: map[string]map[string]*feed.BhavcopySymbolDay{}}
	loaded := map[string]bool{}
	loadedDates := 0
	load := func(month string) {
		if loaded[month] {
			return
		}
		loaded[month] = true
		part, err := feed.LoadBhavcopyDirRange(filepath.Join(bhavDir, month[:4], month[5:7]), bmAll, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if part.SkippedCorrupt > 0 {
			t.Fatalf("corrupt archives in %s", month)
		}
		for d, m := range part.ByDaySym {
			ds.ByDaySym[d] = m
			loadedDates++
		}
	}

	runs := make([]*bmRun, 0, len(specs))
	for _, s := range specs {
		runs = append(runs, newBMRun(t, s, ds, bhavDir))
	}

	if raw, err := os.ReadFile("/tmp/india_vix.csv"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n")[1:] {
			d, v, _ := strings.Cut(line, ",")
			if x, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				bmVIXDates, bmVIX[d] = append(bmVIXDates, d), x
			}
		}
		sort.Strings(bmVIXDates)
	}
	for _, s := range specs {
		if s.VIXMin > 0 && len(bmVIXDates) == 0 {
			t.Fatal("VIX gate requested but /tmp/india_vix.csv not loaded")
		}
	}

	ctx := context.Background()
	start := time.Now()
	month := ""
	peakHeap := uint64(0)
	for i, dt := range dates {
		if m := dt[:7]; m != month {
			month = m
			load(m)
			for _, later := range dates[i:] {
				if later[:7] != m {
					load(later[:7])
					break
				}
			}
			for d := range ds.ByDaySym {
				if d[:7] < m {
					delete(ds.ByDaySym, d)
				}
			}
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			peakHeap = max(peakHeap, ms.HeapAlloc)
		}
		for _, r := range runs {
			pre := map[string]models.PositionLeg{}
			for _, l := range r.eng.sessions[models.ModeReplay].openLegs {
				pre[l.ID] = l
			}
			if _, err := r.eng.Step(ctx); err != nil {
				t.Fatalf("%s %s: %v", r.spec.Name, dt, err)
			}
			if got := clock.TradingDateIST(r.eng.virtualClk.Now()); got != dt {
				t.Fatalf("%s: stream out of lockstep: %s != %s", r.spec.Name, got, dt)
			}
			r.checkStops(pre, dt)
			if r.spec.EngineMode && r.spec.P2Cap > 0 {
				for _, c := range r.eng.sessLocked().phoenixCycles {
					if c.Strategy == models.StrategyP2 {
						c.RoundMaxPlanned = min(c.RoundMaxPlanned, r.spec.P2Cap)
					}
				}
			}
			if r.spec.EngineMode {
				for _, c := range r.eng.sessLocked().scannerCandidates {
					if c.TradingDTE == 7 {
						why := "eligible"
						if !c.Eligible {
							why = bmDigits.ReplaceAllString(c.Reason, "N")
						}
						r.res.Events[fmt.Sprintf("cand:%s:%s:%s", c.Strategy, c.Underlying, why)]++
					}
				}
			}
			if !r.spec.EngineMode {
				r.recoveryMargin()
				r.enter(ctx)
			}
			r.measure(dt)
			for _, l := range r.eng.sessLocked().openLegs {
				if r.legCycle == nil {
					r.legCycle = map[string]models.PositionLeg{}
				}
				r.legCycle[l.GroupID] = l
			}
		}
	}

	results := make([]*bmResult, 0, len(runs))
	for _, r := range runs {
		r.finish(t)
		results = append(results, r.res)
		_ = r.st.Close()
	}
	raw, err := json.Marshal(results)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("runs=%d dates=%d loaded=%d peakHeapMB=%d elapsed=%s", len(runs), len(dates), loadedDates, peakHeap>>20, time.Since(start).Round(time.Second))
	for _, r := range results {
		t.Logf("%-28s total=%12.0f unreal=%10.0f trades=%5d maxDD=%10.0f worstBasket=%10.0f peakMargin=%10.0f ghost=%d sl=%d/%d/%d",
			r.Spec.Name, r.Total, r.OpenUnreal, len(r.Trades), r.MaxDD, r.WorstBasket, r.PeakMargin, r.GhostTrades, r.SLExact, r.SLRange, len(r.SLBad))
	}
}
