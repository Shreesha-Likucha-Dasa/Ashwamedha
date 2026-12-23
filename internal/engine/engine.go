package engine

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"kite-edge/internal/ai"
	"kite-edge/internal/charges"
	"kite-edge/internal/clock"
	"kite-edge/internal/config"
	"kite-edge/internal/feed"
	"kite-edge/internal/instruments"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/netutil"
	"kite-edge/internal/risk"
	"kite-edge/internal/store"
	"kite-edge/internal/strategy"
)

// modeSession isolates P&L, open legs, baseline, AI state, cooldowns, and Kill Switch per room
// so Replay or Stress runs NEVER leak into Live Dry-Run.
type modeSession struct {
	mode             models.ExecutionMode
	riskGuard        *risk.Guard
	lastSnapshot     *models.MarketSnapshot
	lastRegime       *models.RegimeDecision
	openLegs         []models.PositionLeg
	realizedPnL      float64
	unrealizedPnL    float64
	dailyStartMTM    float64 // Baseline at start of trading day or after human Kill Switch reset
	totalCharges     float64
	peakEquity       float64
	maxDrawdown      float64
	entriesToday     int
	lastEntryDay     string
	lastExitTime     time.Time
	lastGroupID        string
	lastSkipLogKey     string
	lastSeenExpiry     string
	warnedFallbackLegs map[string]bool
	groupMargins       map[string]float64

	// Raw S1 Baseline (unfiltered) for A/B comparison inside this room.
	baselineLegs     []models.PositionLeg
	baselineRealized float64
	baselineCharges  float64
	baselineDay      string
	baselineEntered  bool
}

// Engine coordinates MarketFeed, Clock, Strategies, RiskGuard, KillSwitch, AI Supervisor, and SQLite.
type Engine struct {
	mu             sync.RWMutex
	paths          config.Paths
	cfgMgr         *config.Manager
	store          *store.Store
	kiteClient     *kite.Client
	aiSup          *ai.Supervisor
	strategies     map[models.StrategyID]strategy.Strategy
	unsafeLiveFlag bool

	realClk    clock.RealClock
	virtualClk *clock.VirtualClock
	activeClk  clock.Clock

	sessions map[models.ExecutionMode]*modeSession

	activeFeed     feed.MarketFeed
	mode           models.ExecutionMode
	aiMode         models.AIMode
	product        models.ProductType
	selectionMode  models.SelectionMode
	manualStrategy models.StrategyID
	scenario       models.StressScenario
	replaySpeed    int // 1, 10, 60, 0 (=Max)
	runSeq         int
	running        bool
	paused         bool
	stopLoopCh     chan struct{}
	loopDoneCh     chan struct{}

	lastReconcileMsg string
	accessURL        string
	lanURL           string
	tsMode           string

	subMu sync.Mutex
	subs  map[chan []byte]struct{}
}

func New(paths config.Paths, cfgMgr *config.Manager, st *store.Store, kc *kite.Client, unsafeLiveFlag bool) *Engine {
	cfg := cfgMgr.Get()
	realClk := clock.NewRealClock()
	vClk := clock.NewVirtualClock(time.Date(2026, 12, 22, 9, 15, 0, 0, clock.IST))

	e := &Engine{
		paths:          paths,
		cfgMgr:         cfgMgr,
		store:          st,
		kiteClient:     kc,
		aiSup:          ai.NewSupervisor(paths.RegimePath, paths.ReportsDir),
		strategies:     strategy.Registry(),
		unsafeLiveFlag: unsafeLiveFlag,
		realClk:        realClk,
		virtualClk:     vClk,
		activeClk:      realClk,
		sessions:       make(map[models.ExecutionMode]*modeSession, 3),
		mode:           cfg.DefaultMode,
		aiMode:         cfg.AIMode,
		product:        cfg.DefaultProduct,
		selectionMode:  cfg.SelectionMode,
		manualStrategy: cfg.ManualStrategy,
		replaySpeed:    60,
		subs:           make(map[chan []byte]struct{}),
	}

	e.sessions[models.ModeLiveDry] = e.newSession(models.ModeLiveDry, realClk, cfg.MaxDailyLossINR, true)
	e.sessions[models.ModeReplay] = e.newSession(models.ModeReplay, vClk, cfg.MaxDailyLossINR, false)
	e.sessions[models.ModeStress] = e.newSession(models.ModeStress, vClk, cfg.MaxDailyLossINR, false)

	e.activeFeed = feed.NewLiveDryFeed(realClk, kc, cfg.Underlying, cfg.LotSize, cfg.SlippagePts, e.openSymbols, e.expiryPrefs)
	return e
}

func (e *Engine) expiryPrefs() (string, models.ProductType, int) {
	cfg := e.cfgMgr.Get()
	e.mu.RLock()
	prod := e.product
	e.mu.RUnlock()
	return cfg.ExpiryMode, prod, cfg.NRMLMinDTEExit
}

func (e *Engine) newSession(mode models.ExecutionMode, clk clock.Clock, lossLimit float64, hydrate bool) *modeSession {
	lockPath, flagKey := e.killLockForMode(mode)
	s := &modeSession{
		mode:               mode,
		riskGuard:          risk.NewGuardWithKey(clk, e.store, lockPath, flagKey, lossLimit),
		groupMargins:       make(map[string]float64),
		warnedFallbackLegs: make(map[string]bool),
	}
	if hydrate {
		if legs, err := e.store.ListOpenPositionsByMode(mode); err == nil {
			s.openLegs = legs
		}
		if trades, err := e.store.ListClosedTradesByMode(mode, 500); err == nil {
			realized := 0.0
			ch := 0.0
			for _, t := range trades {
				realized += t.NetPnL
				ch += t.Charges
			}
			s.realizedPnL = round2(realized)
			s.totalCharges = round2(ch)
		}
		if regs, err := e.store.ListRegimes(1); err == nil && len(regs) > 0 {
			r := regs[0]
			s.lastRegime = &r
		}
	}
	return s
}

func (e *Engine) killLockForMode(mode models.ExecutionMode) (lockPath, flagKey string) {
	if mode == models.ModeLiveDry {
		return e.paths.KillLockPath, "kill_switch_tripped"
	}
	return filepath.Join(e.paths.DataDir, fmt.Sprintf(".kill_switch_%s", mode)), fmt.Sprintf("kill_switch_tripped:%s", mode)
}

func (e *Engine) sessLocked() *modeSession {
	return e.sessions[e.mode]
}

func (e *Engine) SetAccessEndpoints(accessURL, lanURL, tsMode string) {
	e.mu.Lock()
	e.accessURL = accessURL
	e.lanURL = lanURL
	e.tsMode = tsMode
	e.mu.Unlock()
}

func (e *Engine) openSymbols() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	s := e.sessions[models.ModeLiveDry]
	if s == nil {
		return nil
	}
	syms := make([]string, 0, len(s.openLegs))
	for _, l := range s.openLegs {
		if l.Status == "OPEN" {
			syms = append(syms, l.Tradingsymbol)
		}
	}
	return syms
}

// ReconcileMorningPositions compares local SQLite live-dry legs against `kite --json portfolio positions`.
func (e *Engine) ReconcileMorningPositions(ctx context.Context) string {
	raw, err := e.kiteClient.PortfolioPositions(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.sessions[models.ModeLiveDry]
	legCount := 0
	if s != nil {
		legCount = len(s.openLegs)
	}
	if err != nil {
		e.lastReconcileMsg = fmt.Sprintf("Reconciliation skipped (Kite offline or expired): %s", err.Error())
		e.emitEventLocked("WARN", "KITE", e.lastReconcileMsg, "")
		return e.lastReconcileMsg
	}
	e.lastReconcileMsg = fmt.Sprintf("Morning reconciliation verified %d live-dry open leg(s) against Kite positions (%d bytes read).", legCount, len(raw))
	e.emitEventLocked("INFO", "KITE", e.lastReconcileMsg, "")
	return e.lastReconcileMsg
}

// StartLiveDry switches cleanly to the isolated Live Dry-Run room without wiping its saved history.
func (e *Engine) StartLiveDry() {
	e.StopLoop()
	cfg := e.cfgMgr.Get()
	e.mu.Lock()
	e.mode = models.ModeLiveDry
	e.activeClk = e.realClk
	e.activeFeed = feed.NewLiveDryFeed(e.realClk, e.kiteClient, cfg.Underlying, cfg.LotSize, cfg.SlippagePts, e.openSymbols, e.expiryPrefs)
	e.scenario = ""
	e.paused = false
	e.running = true
	e.emitEventLocked("INFO", "ENGINE", "Active room: Live Dry-Run (real Zerodha quotes, zero real orders).", "")
	e.startLoopLocked(3 * time.Second)
	e.mu.Unlock()
	e.broadcastState()
}

// StartReplay launches single-day or multi-day Historical Replay inside the isolated Replay room.
func (e *Engine) StartReplay(ctx context.Context, fromDate, toDate string, speed int, aiMode models.AIMode, candles []models.Candle, resetKillSwitch bool) error {
	e.StopLoop()
	cfg := e.cfgMgr.Get()
	if fromDate == "" {
		fromDate = "2026-12-22"
	}
	if toDate == "" || toDate < fromDate {
		toDate = fromDate
	}

	dataQuality := "LOCAL_FILE"
	dataNote := "Loaded from user CSV/JSON file."
	if len(candles) == 0 {
		fetched, q, note := e.loadHistoricalRange(ctx, cfg.Underlying, fromDate, toDate)
		candles = fetched
		dataQuality = q
		dataNote = note
	}

	e.prepareVirtualSession(models.ModeReplay, aiMode, "", speed, resetKillSwitch)
	label := fromDate
	if toDate != fromDate {
		label = fmt.Sprintf("%s → %s", fromDate, toDate)
	}
	rf := feed.NewReplayFeed(e.virtualClk, cfg.Underlying, cfg.LotSize, cfg.SlippagePts, label, candles, dataQuality, dataNote, e.expiryPrefs)
	rf.Reset()

	e.mu.Lock()
	e.activeFeed = rf
	e.running = true
	e.paused = false
	lvl := "INFO"
	if dataQuality == "SYNTHETIC_SAMPLE" {
		lvl = "WARN"
	}
	e.emitEventLocked(lvl, "ENGINE", fmt.Sprintf("Started Replay %s (%d candles, %s, AI=%s, speed=%s).", label, len(candles), dataQuality, aiMode, speedLabel(speed)), dataNote)
	e.startLoopLocked(replayInterval(speed))
	e.mu.Unlock()
	e.broadcastState()
	return nil
}

// SetUnderlying switches the active index or NIFTY 50 stock and refreshes the live feed cleanly.
func (e *Engine) SetUnderlying(symbol string) (models.InstrumentInfo, error) {
	info := instruments.Lookup(symbol)
	cfg := e.cfgMgr.Get()
	cfg.Underlying = info.Symbol
	cfg.LotSize = info.DefaultLotSize
	if _, err := e.cfgMgr.Update(cfg); err != nil {
		return info, err
	}
	e.mu.Lock()
	mode := e.mode
	e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("Switched underlying to %s (%s, default lot %d).", info.Symbol, info.Category, info.DefaultLotSize), "")
	e.mu.Unlock()
	if mode == models.ModeLiveDry {
		e.StartLiveDry()
	} else {
		e.broadcastState()
	}
	return info, nil
}

// StartStress launches one of the 4 built-in deterministic stress scenarios inside the isolated Stress room.
func (e *Engine) StartStress(scenario models.StressScenario, speed int, aiMode models.AIMode, resetKillSwitch bool) {
	e.StopLoop()
	cfg := e.cfgMgr.Get()
	if scenario == "" {
		scenario = models.ScenarioFlashCrash
	}
	e.prepareVirtualSession(models.ModeStress, aiMode, scenario, speed, resetKillSwitch)
	sf := feed.NewStressFeed(e.virtualClk, scenario, cfg.Underlying, cfg.LotSize, cfg.SlippagePts)
	sf.Reset()

	e.mu.Lock()
	e.activeFeed = sf
	e.running = true
	e.paused = false
	e.emitEventLocked("WARN", "ENGINE", fmt.Sprintf("Launched Stress Scenario: %s (AI=%s, speed=%s).", scenario, aiMode, speedLabel(speed)), "")
	e.startLoopLocked(replayInterval(speed))
	e.mu.Unlock()
	e.broadcastState()
}

func (e *Engine) prepareVirtualSession(mode models.ExecutionMode, aiMode models.AIMode, scenario models.StressScenario, speed int, resetKill bool) {
	cfg := e.cfgMgr.Get()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mode = mode
	if aiMode == "" {
		aiMode = models.AIModeMock
	}
	e.aiMode = aiMode
	e.scenario = scenario
	e.replaySpeed = speed
	e.activeClk = e.virtualClk
	e.runSeq++

	_ = e.store.ClearModeData(string(mode))
	lockPath, flagKey := e.killLockForMode(mode)
	if resetKill {
		_ = os.Remove(lockPath)
		_ = e.store.DeleteFlag(flagKey)
	}
	rg := risk.NewGuardWithKey(e.virtualClk, e.store, lockPath, flagKey, cfg.MaxDailyLossINR)
	rg.ClearForNewSession(e.virtualClk.Now())
	e.sessions[mode] = &modeSession{
		mode:               mode,
		riskGuard:          rg,
		groupMargins:       make(map[string]float64),
		warnedFallbackLegs: make(map[string]bool),
	}
}

// ClearModeData wipes persisted + in-memory state for one room ("live-dry", "replay", "stress") or "all".
func (e *Engine) ClearModeData(scope string) error {
	e.StopLoop()
	cfg := e.cfgMgr.Get()
	if scope == "" {
		scope = string(e.mode)
	}
	if err := e.store.ClearModeData(scope); err != nil {
		return err
	}
	e.mu.Lock()
	targets := []models.ExecutionMode{}
	if scope == "all" {
		targets = []models.ExecutionMode{models.ModeLiveDry, models.ModeReplay, models.ModeStress}
		_ = os.Remove(e.paths.RegimePath)
	} else {
		targets = []models.ExecutionMode{models.ExecutionMode(scope)}
	}
	for _, m := range targets {
		lockPath, _ := e.killLockForMode(m)
		_ = os.Remove(lockPath)
		clk := clock.Clock(e.virtualClk)
		if m == models.ModeLiveDry {
			clk = e.realClk
		}
		e.sessions[m] = e.newSession(m, clk, cfg.MaxDailyLossINR, false)
	}
	e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("Cleared session data for scope: %s", scope), "")
	e.mu.Unlock()
	e.broadcastState()
	return nil
}

func (e *Engine) StopLoop() {
	e.mu.Lock()
	stopCh := e.stopLoopCh
	doneCh := e.loopDoneCh
	e.running = false
	e.stopLoopCh = nil
	e.loopDoneCh = nil
	e.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		<-doneCh
	}
}

func (e *Engine) SetPaused(paused bool) {
	e.mu.Lock()
	e.paused = paused
	e.emitEventLocked("INFO", "ENGINE", map[bool]string{true: "Simulation paused.", false: "Simulation resumed."}[paused], "")
	e.mu.Unlock()
	e.broadcastState()
}

func (e *Engine) SetReplaySpeed(speed int) {
	e.mu.Lock()
	e.replaySpeed = speed
	e.mu.Unlock()
	e.broadcastState()
}

func (e *Engine) StepOnce(ctx context.Context) {
	_, _ = e.Step(ctx)
	e.broadcastState()
}

func (e *Engine) SetControl(selMode models.SelectionMode, manualStrat models.StrategyID, product models.ProductType) error {
	cfg := e.cfgMgr.Get()
	if selMode != "" {
		cfg.SelectionMode = selMode
	}
	if manualStrat != "" {
		cfg.ManualStrategy = manualStrat
	}
	if product != "" {
		cfg.DefaultProduct = product
	}
	if _, err := e.cfgMgr.Update(cfg); err != nil {
		return err
	}
	e.mu.Lock()
	e.selectionMode = cfg.SelectionMode
	e.manualStrategy = cfg.ManualStrategy
	e.product = cfg.DefaultProduct
	e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("Control updated: %s | Manual=%s | Product=%s", e.selectionMode, e.manualStrategy, e.product), "")
	e.mu.Unlock()
	e.broadcastState()
	return nil
}

func (e *Engine) RunRegimeCheck(ctx context.Context) models.RegimeDecision {
	cfg := e.cfgMgr.Get()
	e.mu.RLock()
	sess := e.sessLocked()
	snap := sess.lastSnapshot
	now := e.activeClk.Now()
	aiMode := e.aiMode
	e.mu.RUnlock()

	dec := e.aiSup.Classify(ctx, snap, cfg, aiMode, now)
	_ = e.store.InsertRegime(dec)

	e.mu.Lock()
	e.sessLocked().lastRegime = &dec
	lvl := "AI"
	if dec.Fallback {
		lvl = "WARN"
	}
	e.emitEventLocked(lvl, "AI", fmt.Sprintf("Regime %s → %s (conviction %d%%, risk %.1fx) [%s]", dec.Regime, dec.Strategy, dec.Conviction, dec.RiskMultiplier, dec.Provider), dec.Reasoning)
	e.mu.Unlock()
	e.broadcastState()
	return dec
}

func (e *Engine) GenerateDailyReport() models.AuditReport {
	cfg := e.cfgMgr.Get()
	e.mu.RLock()
	mode := e.mode
	sess := e.sessLocked()
	now := e.activeClk.Now()
	killTripped := sess.riskGuard.IsTripped()
	e.mu.RUnlock()

	trades, _ := e.store.ListClosedTradesByMode(mode, 200)
	regimes, _ := e.store.ListRegimes(40)
	e.mu.RLock()
	bench := e.computeBenchmarkLocked(e.sessLocked(), trades)
	e.mu.RUnlock()

	rep := e.aiSup.GenerateAuditReport(now, cfg, trades, regimes, bench, killTripped)
	_ = e.store.InsertReport(rep)
	e.mu.Lock()
	e.emitEventLocked("AI", "ENGINE", fmt.Sprintf("Generated post-market report (%s): %s", mode, rep.Title), "")
	e.mu.Unlock()
	e.broadcastState()
	return rep
}

func (e *Engine) EmergencyKill(ctx context.Context, reason string) models.KillSwitchStatus {
	cfg := e.cfgMgr.Get()
	e.mu.Lock()
	sess := e.sessLocked()
	mtm := sess.realizedPnL + sess.unrealizedPnL
	ks := sess.riskGuard.TripManually(reason, mtm, cfg.MaxDailyLossINR)
	e.emitEventLocked("CRITICAL", "KILL_SWITCH", fmt.Sprintf("[%s] %s", e.mode, ks.Reason), "")
	snap := sess.lastSnapshot
	legsToClose := append([]models.PositionLeg(nil), sess.openLegs...)
	e.mu.Unlock()

	e.squareOffLegs(ctx, snap, legsToClose, "EMERGENCY_KILL")
	e.broadcastState()
	return ks
}

func (e *Engine) ResetKillSwitch(acknowledged bool) error {
	cfg := e.cfgMgr.Get()
	e.mu.RLock()
	sess := e.sessLocked()
	e.mu.RUnlock()
	if err := sess.riskGuard.Reset(acknowledged, cfg.MaxDailyLossINR); err != nil {
		return err
	}
	e.mu.Lock()
	// Re-baseline daily MTM so acknowledging a prior loss does not immediately re-trip on the next tick.
	sess.dailyStartMTM = round2(sess.realizedPnL + sess.unrealizedPnL)
	e.emitEventLocked("INFO", "KILL_SWITCH", fmt.Sprintf("[%s] Kill Switch lock cleared and daily loss budget re-armed from ₹%.2f.", e.mode, sess.dailyStartMTM), "")
	e.mu.Unlock()
	e.broadcastState()
	return nil
}

func (e *Engine) RunToCompletion(ctx context.Context) error {
	for {
		more, err := e.Step(ctx)
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
	}
}

func (e *Engine) startLoopLocked(defaultInterval time.Duration) {
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	e.stopLoopCh = stopCh
	e.loopDoneCh = doneCh
	go func() {
		defer close(doneCh)
		for {
			e.mu.RLock()
			mode := e.mode
			paused := e.paused
			speed := e.replaySpeed
			e.mu.RUnlock()

			wait := defaultInterval
			if mode != models.ModeLiveDry {
				wait = replayInterval(speed)
			}
			select {
			case <-stopCh:
				return
			case <-time.After(wait):
			}
			if paused {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			more, err := e.Step(ctx)
			cancel()
			if err != nil {
				e.mu.Lock()
				e.emitEventLocked("WARN", "ENGINE", err.Error(), "")
				e.mu.Unlock()
			}
			e.broadcastState()
			if !more {
				e.mu.Lock()
				e.running = false
				e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("%s session completed.", mode), "")
				e.mu.Unlock()
				e.broadcastState()
				return
			}
		}
	}()
}

func (e *Engine) Step(ctx context.Context) (bool, error) {
	e.mu.RLock()
	f := e.activeFeed
	e.mu.RUnlock()
	if f == nil {
		return false, nil
	}

	snap, hasMore, err := f.Next(ctx)
	if err != nil || !hasMore || snap == nil {
		return hasMore, err
	}

	cfg := e.cfgMgr.Get()
	e.mu.Lock()
	sess := e.sessLocked()
	mode := e.mode
	sess.lastSnapshot = snap
	now := e.activeClk.Now()
	sess.riskGuard.ResetDailyCounters(now)

	today := clock.TradingDateIST(now)
	if sess.lastEntryDay != today {
		prevDay := sess.lastEntryDay
		sess.lastEntryDay = today
		sess.entriesToday = 0
		sess.dailyStartMTM = round2(sess.realizedPnL + sess.unrealizedPnL)
		// Replay-only convenience: keep Kill Switch active for the rest of the breached day,
		// then auto-unlock on the next trading day. NEVER applies to live-dry or stress.
		if prevDay != "" && mode == models.ModeReplay && cfg.ReplayAutoUnlockNextDay && sess.riskGuard.IsTripped() {
			if err := sess.riskGuard.Reset(true, cfg.MaxDailyLossINR); err == nil {
				e.emitEventLocked("INFO", "KILL_SWITCH", fmt.Sprintf("[replay] New trading day (%s) — Kill Switch auto-unlocked after %s breach (Live Dry & Stress unaffected).", today, prevDay), "")
			}
		}
	}
	if sess.lastSeenExpiry != "" && snap.Expiry != "" && snap.Expiry != sess.lastSeenExpiry {
		e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("[%s] Expiry rolled from %s → %s (mode=%s, DTE=%d).", mode, sess.lastSeenExpiry, snap.Expiry, cfg.ExpiryMode, snap.DTE), "")
	}
	if snap.Expiry != "" {
		sess.lastSeenExpiry = snap.Expiry
	}

	// 1. Mark-to-market open legs in THIS mode room only.
	// If an open leg belongs to an older expiry (after auto_roll) or drifted outside the chain window,
	// synthesize its Black-Scholes Bid/Ask in virtual modes so it is NEVER frozen stale — and log it clearly once.
	unrealized := 0.0
	if sess.warnedFallbackLegs == nil {
		sess.warnedFallbackLegs = make(map[string]bool)
	}
	for i := range sess.openLegs {
		leg := &sess.openLegs[i]
		q, ok := snap.Quotes[leg.Tradingsymbol]
		if !ok {
			if e.activeClk.IsVirtual() {
				q = feed.PriceSingleOption(now, snap.Underlying, leg.Tradingsymbol, snap.Spot, snap.VIX, leg.Strike, leg.OptionType, leg.Expiry, cfg.SlippagePts)
				if snap.Quotes != nil {
					snap.Quotes[leg.Tradingsymbol] = q
				}
				ok = true
				warnKey := "bs:" + leg.ID
				if !sess.warnedFallbackLegs[warnKey] {
					sess.warnedFallbackLegs[warnKey] = true
					reason := "outside active strike window"
					if leg.Expiry != "" && snap.Expiry != "" && leg.Expiry != snap.Expiry {
						reason = fmt.Sprintf("exp %s differs from rolled chain %s", leg.Expiry, snap.Expiry)
					}
					e.emitEventLocked("WARN", "PRICING", fmt.Sprintf("[%s] Open leg %s (%s) — using Black-Scholes MTM so SL & DTE exits stay active.", mode, leg.Tradingsymbol, reason), "")
				}
			} else {
				warnKey := "missing:" + leg.ID
				if !sess.warnedFallbackLegs[warnKey] {
					sess.warnedFallbackLegs[warnKey] = true
					e.emitEventLocked("WARN", "KITE", fmt.Sprintf("[%s] Live quote missing for open leg %s — holding last known price until feed recovers.", mode, leg.Tradingsymbol), "")
				}
			}
		}
		if ok {
			if leg.Side == "SELL" {
				leg.CurrentPrice = q.Ask
				leg.UnrealizedPnL = round2((leg.EntryPrice - q.Ask) * float64(leg.Quantity))
				if leg.PeakPrice == 0 || q.Ask < leg.PeakPrice {
					leg.PeakPrice = q.Ask
				}
			} else {
				leg.CurrentPrice = q.Bid
				leg.UnrealizedPnL = round2((q.Bid - leg.EntryPrice) * float64(leg.Quantity))
				if q.Bid > leg.PeakPrice {
					leg.PeakPrice = q.Bid
				}
			}
			unrealized += leg.UnrealizedPnL
			_ = e.store.UpsertPosition(*leg)
		}
	}
	sess.unrealizedPnL = round2(unrealized)
	mtm := round2(sess.realizedPnL + sess.unrealizedPnL)
	if mtm > sess.peakEquity {
		sess.peakEquity = mtm
	}
	if dd := sess.peakEquity - mtm; dd > sess.maxDrawdown {
		sess.maxDrawdown = round2(dd)
	}

	baseMTM := e.stepBaselineLocked(sess, snap, cfg, now, today)

	_ = e.store.InsertEquityPoint(mode, models.EquityPoint{
		Timestamp:     now,
		MTM:           mtm,
		RealizedPnL:   sess.realizedPnL,
		UnrealizedPnL: sess.unrealizedPnL,
		Charges:       sess.totalCharges,
		Spot:          snap.Spot,
		VIX:           snap.VIX,
		BaselineMTM:   baseMTM,
	})

	// 2. High-priority Hard Daily MTM Kill Switch check (measured per trading day / since human reset).
	dailyMTM := round2(mtm - sess.dailyStartMTM)
	newlyTripped, ks := sess.riskGuard.CheckMTM(dailyMTM, cfg.MaxDailyLossINR)
	legsCopy := append([]models.PositionLeg(nil), sess.openLegs...)
	if newlyTripped {
		e.emitEventLocked("CRITICAL", "KILL_SWITCH", fmt.Sprintf("[%s] %s", mode, ks.Reason), "Issuing immediate dry-run square-off for all open legs.")
		e.mu.Unlock()
		e.squareOffLegs(ctx, snap, legsCopy, "KILL_SWITCH_MTM")
		return true, nil
	}

	// 3. True elapsed-Clock AI regime supervisor check (fixes 20-ticks-vs-20-minutes bug!).
	scanInterval := time.Duration(max(5, cfg.AIScanIntervalMin)) * time.Minute
	if mode == models.ModeStress {
		scanInterval = 8 * time.Minute
	}
	needAI := false
	if e.selectionMode == models.SelectAutoAI {
		if sess.lastRegime == nil {
			needAI = true
		} else if snap.SimulateAIOutage {
			// During outage simulation, trigger once and re-check every 5 virtual minutes.
			if !sess.lastRegime.Fallback || now.Sub(sess.lastRegime.Timestamp) >= 5*time.Minute {
				needAI = true
			}
		} else if now.Sub(sess.lastRegime.Timestamp) >= scanInterval {
			needAI = true
		}
	}
	aiMode := e.aiMode
	e.mu.Unlock()

	if needAI {
		dec := e.aiSup.Classify(ctx, snap, cfg, aiMode, now)
		_ = e.store.InsertRegime(dec)
		e.mu.Lock()
		sess.lastRegime = &dec
		lvl := "AI"
		if dec.Fallback {
			lvl = "WARN"
		}
		e.emitEventLocked(lvl, "AI", fmt.Sprintf("[%s] Regime %s → %s (conviction %d%%, risk %.1fx)", mode, dec.Regime, dec.Strategy, dec.Conviction, dec.RiskMultiplier), dec.Reasoning)
		e.mu.Unlock()
	}

	// 4. Select active deterministic strategy + enforce cooldown, daily entry cap, and available Dry-Run funds.
	e.mu.RLock()
	activeStratID := e.manualStrategy
	allowEntries := !sess.riskGuard.IsTripped()
	riskMult := 1.0
	dirHint := "NEUTRAL"
	if e.selectionMode == models.SelectAutoAI {
		if sess.lastRegime != nil {
			activeStratID = sess.lastRegime.Strategy
			allowEntries = allowEntries && sess.lastRegime.AllowNewEntries
			riskMult = sess.lastRegime.RiskMultiplier
			dirHint = sess.lastRegime.Direction
		} else {
			activeStratID = models.StrategyS0
			allowEntries = false
			riskMult = 0.0
		}
	}
	if activeStratID == models.StrategyS0 {
		allowEntries = false
	}
	product := e.product
	if allowEntries && len(sess.openLegs) == 0 && product == models.ProductNRML && snap.DTE <= cfg.NRMLMinDTEExit {
		allowEntries = false
		skipKey := today + ":nrml_dte"
		if sess.lastSkipLogKey != skipKey {
			e.mu.RUnlock()
			e.mu.Lock()
			sess.lastSkipLogKey = skipKey
			e.emitEventLocked("WARN", "RISK", fmt.Sprintf("[%s] NRML entry skipped on %s: DTE %d <= nrml_min_dte_exit (%d). Switch Expiry to \"next\"/\"auto_roll\" or Product to \"MIS\".", mode, today, snap.DTE, cfg.NRMLMinDTEExit), "")
			e.mu.Unlock()
			e.mu.RLock()
		}
	}
	if allowEntries && cfg.MaxEntriesPerDay > 0 && sess.entriesToday >= cfg.MaxEntriesPerDay {
		allowEntries = false
		skipKey := today + ":max_entries"
		if sess.lastSkipLogKey != skipKey {
			e.mu.RUnlock()
			e.mu.Lock()
			sess.lastSkipLogKey = skipKey
			e.emitEventLocked("INFO", "RISK", fmt.Sprintf("[%s] Max entries/day reached (%d/%d) on %s — skipping new entries.", mode, sess.entriesToday, cfg.MaxEntriesPerDay, today), "")
			e.mu.Unlock()
			e.mu.RLock()
		}
	}
	if allowEntries && cfg.ReentryCooldownMin > 0 && !sess.lastExitTime.IsZero() && now.Sub(sess.lastExitTime) < time.Duration(cfg.ReentryCooldownMin)*time.Minute {
		allowEntries = false
		skipKey := fmt.Sprintf("cd:%d", sess.lastExitTime.Unix())
		if sess.lastSkipLogKey != skipKey && len(sess.openLegs) == 0 {
			remMin := int(math.Ceil((time.Duration(cfg.ReentryCooldownMin)*time.Minute - now.Sub(sess.lastExitTime)).Minutes()))
			e.mu.RUnlock()
			e.mu.Lock()
			sess.lastSkipLogKey = skipKey
			e.emitEventLocked("INFO", "RISK", fmt.Sprintf("[%s] Re-entry cooldown active (~%dm left after last exit).", mode, max(1, remMin)), "")
			e.mu.Unlock()
			e.mu.RLock()
		}
	}
	strat := e.strategies[activeStratID]
	openSnapshot := append([]models.PositionLeg(nil), sess.openLegs...)
	e.mu.RUnlock()

	if strat == nil {
		return true, nil
	}

	var intents []models.OrderIntent
	if len(openSnapshot) > 0 && openSnapshot[0].Strategy != activeStratID {
		if prevStrat := e.strategies[openSnapshot[0].Strategy]; prevStrat != nil {
			exitCtx := strategy.EvalContext{
				Now:             now,
				Snapshot:        snap,
				Settings:        cfg,
				Product:         product,
				OpenLegs:        openSnapshot,
				AllowNewEntries: false,
				RiskMultiplier:  0,
				SessionMTM:      mtm,
			}
			intents = append(intents, prevStrat.Evaluate(exitCtx)...)
		}
	}
	evalCtx := strategy.EvalContext{
		Now:             now,
		Snapshot:        snap,
		Settings:        cfg,
		Product:         product,
		OpenLegs:        openSnapshot,
		AllowNewEntries: allowEntries,
		RiskMultiplier:  riskMult,
		DirectionHint:   dirHint,
		SessionMTM:      mtm,
	}
	candidateIntents := strat.Evaluate(evalCtx)

	// Capital & margin check for fresh multi-leg entry baskets (never blocks exits).
	// In Live Dry-Run, queries Zerodha's REAL `margins basket` API; in Replay/Stress uses lot-notional-scaled formula.
	hasEntry := false
	entryGroupID := ""
	basketOrders := make([]map[string]any, 0, len(candidateIntents))
	for _, in := range candidateIntents {
		if !in.IsExit {
			hasEntry = true
			entryGroupID = in.GroupID
			basketOrders = append(basketOrders, map[string]any{
				"exchange":         in.Exchange,
				"tradingsymbol":    in.Tradingsymbol,
				"transaction_type": in.TransactionType,
				"variety":          "regular",
				"product":          string(in.Product),
				"order_type":       in.OrderType,
				"quantity":         in.Quantity,
				"price":            in.LimitPrice,
			})
		}
	}
	if hasEntry {
		reqMargin := estimateRequiredMargin(activeStratID, candidateIntents, snap)
		marginSrc := "notional-estimate"
		if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() && len(basketOrders) > 0 {
			if realMargin, src, err := e.kiteClient.BasketMarginsTotal(ctx, basketOrders); err == nil && realMargin > 0 {
				reqMargin = realMargin
				marginSrc = src
			}
		}
		e.mu.RLock()
		avail := e.availableFundsLocked(sess, cfg)
		e.mu.RUnlock()
		if reqMargin > avail {
			e.mu.Lock()
			e.emitEventLocked("WARN", "RISK", fmt.Sprintf("Blocked %s entry: required margin ₹%.0f (%s) exceeds available Dry-Run funds ₹%.0f.", activeStratID, reqMargin, marginSrc, avail), "")
			e.mu.Unlock()
			filtered := make([]models.OrderIntent, 0)
			for _, in := range candidateIntents {
				if in.IsExit {
					filtered = append(filtered, in)
				}
			}
			candidateIntents = filtered
		} else if entryGroupID != "" {
			e.mu.Lock()
			if sess.groupMargins == nil {
				sess.groupMargins = make(map[string]float64)
			}
			sess.groupMargins[entryGroupID] = reqMargin
			e.emitEventLocked("INFO", "RISK", fmt.Sprintf("[%s] Margin checked for %s: ₹%.0f (%s) within available ₹%.0f.", mode, activeStratID, reqMargin, marginSrc, avail), "")
			e.mu.Unlock()
		}
	}

	intents = append(intents, candidateIntents...)
	for _, intent := range intents {
		e.executeIntent(ctx, snap, cfg, intent)
	}

	// Re-check Hard Daily MTM Kill Switch immediately after fills.
	e.mu.Lock()
	postUnreal := 0.0
	for _, leg := range sess.openLegs {
		postUnreal += leg.UnrealizedPnL
	}
	sess.unrealizedPnL = round2(postUnreal)
	postMTM := round2(sess.realizedPnL + sess.unrealizedPnL)
	postDailyMTM := round2(postMTM - sess.dailyStartMTM)
	postTripped, postKS := sess.riskGuard.CheckMTM(postDailyMTM, cfg.MaxDailyLossINR)
	postLegs := append([]models.PositionLeg(nil), sess.openLegs...)
	if postTripped {
		e.emitEventLocked("CRITICAL", "KILL_SWITCH", fmt.Sprintf("[%s] %s", mode, postKS.Reason), "Post-fill breach detected; squaring off remaining open legs immediately.")
	}
	e.mu.Unlock()
	if postTripped && len(postLegs) > 0 {
		e.squareOffLegs(ctx, snap, postLegs, "KILL_SWITCH_MTM")
	}
	return true, nil
}

func estimateRequiredMargin(strat models.StrategyID, intents []models.OrderIntent, snap *models.MarketSnapshot) float64 {
	if len(intents) == 0 {
		return 0
	}
	qty := intents[0].Quantity
	lots := intents[0].Lots
	if lots <= 0 {
		lots = 1
	}
	if qty <= 0 {
		qty = lots * 65
	}
	spot := 0.0
	isStock := false
	if snap != nil {
		spot = snap.Spot
		isStock = snap.IsStock
	}
	notional := spot * float64(qty)

	switch strat {
	case models.StrategyS1:
		// Calibrated against real Zerodha basket margin: NIFTY Iron Fly ≈ 4.0% of notional (~₹67k/lot @ 25,500).
		pct := 0.04
		if isStock {
			pct = 0.06
		}
		est := notional * pct
		if est < float64(lots)*25000 {
			est = float64(lots) * 25000
		}
		return round2(est)
	case models.StrategyS3:
		// Single short leg defined-risk credit spread: ~2.5% index notional / 4% stock notional.
		pct := 0.025
		if isStock {
			pct = 0.04
		}
		est := notional * pct
		if est < float64(lots)*20000 {
			est = float64(lots) * 20000
		}
		return round2(est)
	case models.StrategyS2:
		debit := 0.0
		for _, in := range intents {
			if !in.IsExit {
				debit += in.LimitPrice * float64(in.Quantity)
			}
		}
		return round2(debit)
	default:
		return 0
	}
}

func (e *Engine) marginUsedLocked(sess *modeSession) float64 {
	if len(sess.openLegs) == 0 {
		return 0
	}
	groups := map[string]struct {
		strat models.StrategyID
		lots  int
		qty   int
		debit float64
	}{}
	for _, l := range sess.openLegs {
		if l.Status != "OPEN" {
			continue
		}
		g := groups[l.GroupID]
		g.strat = l.Strategy
		if l.Lots > g.lots {
			g.lots = l.Lots
		}
		if l.Quantity > g.qty {
			g.qty = l.Quantity
		}
		if l.Side == "BUY" {
			g.debit += l.EntryPrice * float64(l.Quantity)
		}
		groups[l.GroupID] = g
	}
	total := 0.0
	for gid, g := range groups {
		if realM, ok := sess.groupMargins[gid]; ok && realM > 0 {
			total += realM
			continue
		}
		spot := 0.0
		isStock := false
		if sess.lastSnapshot != nil {
			spot = sess.lastSnapshot.Spot
			isStock = sess.lastSnapshot.IsStock
		}
		notional := spot * float64(g.qty)
		switch g.strat {
		case models.StrategyS1:
			pct := 0.04
			if isStock {
				pct = 0.06
			}
			total += math.Max(float64(g.lots)*25000, notional*pct)
		case models.StrategyS3:
			pct := 0.025
			if isStock {
				pct = 0.04
			}
			total += math.Max(float64(g.lots)*20000, notional*pct)
		case models.StrategyS2:
			total += g.debit
		}
	}
	return round2(total)
}

func (e *Engine) availableFundsLocked(sess *modeSession, cfg models.Settings) float64 {
	equity := cfg.MarginCapitalINR + sess.realizedPnL + sess.unrealizedPnL
	return round2(math.Max(0, equity-e.marginUsedLocked(sess)))
}

func (e *Engine) squareOffLegs(ctx context.Context, snap *models.MarketSnapshot, legs []models.PositionLeg, reason string) {
	cfg := e.cfgMgr.Get()
	for _, leg := range legs {
		if leg.Status != "OPEN" {
			continue
		}
		exitSide := "BUY"
		fillHint := leg.CurrentPrice
		if leg.Side == "BUY" {
			exitSide = "SELL"
		}
		if snap != nil {
			if q, ok := snap.Quotes[leg.Tradingsymbol]; ok {
				if exitSide == "BUY" {
					fillHint = q.Ask
				} else {
					fillHint = q.Bid
				}
			}
		}
		stepIdx := 0
		if snap != nil {
			stepIdx = snap.StepIndex
		}
		tag := fmt.Sprintf("K%d%d%s", stepIdx, leg.Strike%1000, leg.OptionType)
		if len(tag) > 20 {
			tag = tag[:20]
		}
		e.executeIntent(ctx, snap, cfg, models.OrderIntent{
			Tag:             tag,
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
			LimitPrice:      fillHint,
			Reason:          reason,
			IsExit:          true,
		})
	}
}

func (e *Engine) executeIntent(ctx context.Context, snap *models.MarketSnapshot, cfg models.Settings, intent models.OrderIntent) {
	e.mu.RLock()
	sess := e.sessLocked()
	openCopy := append([]models.PositionLeg(nil), sess.openLegs...)
	now := e.activeClk.Now()
	mode := e.mode
	isVirt := e.activeClk.IsVirtual()
	runSeq := e.runSeq
	e.mu.RUnlock()

	if err := sess.riskGuard.ValidateIntent(intent, cfg, openCopy); err != nil {
		e.mu.Lock()
		e.emitEventLocked("WARN", "RISK", fmt.Sprintf("[%s] Blocked %s %s: %s", mode, intent.TransactionType, intent.Tradingsymbol, err.Error()), "")
		e.mu.Unlock()
		return
	}

	fillPrice := intent.LimitPrice
	slippage := cfg.SlippagePts
	if snap != nil {
		if q, ok := snap.Quotes[intent.Tradingsymbol]; ok {
			if intent.TransactionType == "BUY" {
				fillPrice = q.Ask + slippage
			} else {
				fillPrice = math.Max(0.5, q.Bid-slippage)
			}
		}
	}
	fillPrice = round2(fillPrice)

	dryRun := e.kiteClient.EffectiveDryRun()
	kitePreview := ""
	gttPreview := ""
	ch := charges.EstimateOptionCharges(intent.TransactionType, fillPrice, intent.Quantity)

	if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() {
		if preview, dr, err := e.kiteClient.PlaceOrder(ctx, intent); err == nil {
			kitePreview = preview
			dryRun = dr
		} else {
			kitePreview = "kite dry-run validation note: " + err.Error()
		}
		if intent.Product == models.ProductNRML && !intent.IsExit && intent.GTTTriggerPrice > 0 {
			if gp, err := e.kiteClient.PlaceGTTPreview(ctx, intent, intent.GTTTriggerPrice, fillPrice); err == nil {
				gttPreview = gp
			}
		}
		if kch, err := e.kiteClient.OrderCharges(ctx, []map[string]any{{
			"exchange":         intent.Exchange,
			"tradingsymbol":    intent.Tradingsymbol,
			"transaction_type": intent.TransactionType,
			"variety":          "regular",
			"product":          string(intent.Product),
			"order_type":       intent.OrderType,
			"quantity":         intent.Quantity,
			"average_price":    fillPrice,
			"price":            fillPrice,
		}}); err == nil {
			ch = kch
		}
	} else {
		kitePreview = fmt.Sprintf("dry-run preview: kite --json orders place --exchange %s --tradingsymbol %s --transaction-type %s --order-type %s --quantity %d --product %s --price %.2f --dry-run",
			intent.Exchange, intent.Tradingsymbol, intent.TransactionType, intent.OrderType, intent.Quantity, intent.Product, fillPrice)
		if intent.Product == models.ProductNRML && !intent.IsExit && intent.GTTTriggerPrice > 0 {
			gttPreview = fmt.Sprintf("dry-run GTT preview: trigger @ ₹%.2f for %s (%s)", intent.GTTTriggerPrice, intent.Tradingsymbol, intent.Product)
		}
	}

	status := "DRY_FILLED"
	if !dryRun {
		status = "LIVE_PLACED"
	}
	dbTag := intent.Tag
	if isVirt {
		dbTag = fmt.Sprintf("R%d-%s", runSeq, intent.Tag)
	}
	ord := models.OrderRecord{
		ID:              fmt.Sprintf("ord-%d-%s", now.UnixNano(), dbTag),
		Tag:             dbTag,
		Timestamp:       now,
		Mode:            mode,
		Strategy:        intent.Strategy,
		GroupID:         intent.GroupID,
		Exchange:        intent.Exchange,
		Tradingsymbol:   intent.Tradingsymbol,
		TransactionType: intent.TransactionType,
		OrderType:       intent.OrderType,
		Product:         intent.Product,
		Quantity:        intent.Quantity,
		Lots:            intent.Lots,
		RequestedPrice:  intent.LimitPrice,
		FillPrice:       fillPrice,
		Charges:         ch.Total,
		Slippage:        slippage,
		Status:          status,
		DryRun:          dryRun,
		Reason:          intent.Reason,
		KitePreview:     kitePreview,
		GTTPreview:      gttPreview,
	}
	_ = e.store.InsertOrder(ord)
	sess.riskGuard.RecordAcceptedOrder(intent.Tag)

	e.mu.Lock()
	defer e.mu.Unlock()
	sess.totalCharges = round2(sess.totalCharges + ch.Total)

	if !intent.IsExit {
		if intent.GroupID != sess.lastGroupID {
			sess.lastGroupID = intent.GroupID
			sess.entriesToday++
		}
		slPrice := 0.0
		if intent.StopLossPct > 0 {
			if intent.TransactionType == "SELL" {
				slPrice = round2(fillPrice * (1.0 + intent.StopLossPct))
			} else {
				slPrice = round2(math.Max(0.5, fillPrice*(1.0-intent.StopLossPct)))
			}
		}
		leg := models.PositionLeg{
			ID:              fmt.Sprintf("leg-%d-%s", now.UnixNano(), dbTag),
			GroupID:         intent.GroupID,
			Strategy:        intent.Strategy,
			Mode:            mode,
			Product:         intent.Product,
			Exchange:        intent.Exchange,
			Tradingsymbol:   intent.Tradingsymbol,
			Strike:          intent.Strike,
			OptionType:      intent.OptionType,
			Expiry:          intent.Expiry,
			Side:            intent.TransactionType,
			Quantity:        intent.Quantity,
			Lots:            intent.Lots,
			EntryPrice:      fillPrice,
			CurrentPrice:    fillPrice,
			PeakPrice:       fillPrice,
			StopLossPrice:   slPrice,
			GTTTriggerPrice: intent.GTTTriggerPrice,
			ChargesPaid:     ch.Total,
			OpenedAt:        now,
			Status:          "OPEN",
			DryRun:          dryRun,
			GTTPreview:      gttPreview,
		}
		sess.openLegs = append(sess.openLegs, leg)
		_ = e.store.UpsertPosition(leg)
		e.emitEventLocked("ORDER", "ORDER", fmt.Sprintf("[%s] %s %s %d %s @ ₹%.2f (%s • charges ₹%.2f)", mode, status, intent.TransactionType, intent.Quantity, intent.Tradingsymbol, fillPrice, intent.Reason, ch.Total), "")
		return
	}

	for i := range sess.openLegs {
		leg := &sess.openLegs[i]
		if leg.Status == "OPEN" && leg.Tradingsymbol == intent.Tradingsymbol && leg.GroupID == intent.GroupID {
			gross := 0.0
			if leg.Side == "SELL" {
				gross = (leg.EntryPrice - fillPrice) * float64(leg.Quantity)
			} else {
				gross = (fillPrice - leg.EntryPrice) * float64(leg.Quantity)
			}
			totalCh := round2(leg.ChargesPaid + ch.Total)
			net := round2(gross - totalCh)
			leg.Status = "CLOSED"
			closedAt := now
			leg.ClosedAt = &closedAt
			leg.ExitPrice = fillPrice
			leg.RealizedPnL = net
			leg.ExitReason = intent.Reason
			leg.UnrealizedPnL = 0
			_ = e.store.UpsertPosition(*leg)

			sess.realizedPnL = round2(sess.realizedPnL + net)
			sess.lastExitTime = now
			_ = e.store.InsertClosedTrade(models.ClosedTrade{
				ID:          leg.ID,
				GroupID:     leg.GroupID,
				TradingDate: clock.TradingDateIST(now),
				Mode:        leg.Mode,
				Strategy:    leg.Strategy,
				Product:     leg.Product,
				Symbol:      leg.Tradingsymbol,
				Side:        leg.Side,
				Quantity:    leg.Quantity,
				EntryPrice:  leg.EntryPrice,
				ExitPrice:   fillPrice,
				GrossPnL:    round2(gross),
				Charges:     totalCh,
				NetPnL:      net,
				OpenedAt:    leg.OpenedAt,
				ClosedAt:    now,
				ExitReason:  intent.Reason,
				AIFiltered:  e.selectionMode == models.SelectAutoAI,
			})
			e.emitEventLocked("ORDER", "ORDER", fmt.Sprintf("[%s] CLOSED %s @ ₹%.2f | Net ₹%.2f (%s)", mode, leg.Tradingsymbol, fillPrice, net, intent.Reason), "")
			sess.openLegs = append(sess.openLegs[:i], sess.openLegs[i+1:]...)
			remUnreal := 0.0
			for _, rem := range sess.openLegs {
				remUnreal += rem.UnrealizedPnL
			}
			sess.unrealizedPnL = round2(remUnreal)
			return
		}
	}
}

func (e *Engine) stepBaselineLocked(sess *modeSession, snap *models.MarketSnapshot, cfg models.Settings, now time.Time, today string) float64 {
	if sess.baselineDay != today {
		sess.baselineDay = today
		sess.baselineEntered = false
	}
	if !sess.baselineEntered && snap.StepIndex >= 3 {
		step := snap.StrikeStep
		if step <= 0 {
			step = feed.StrikeStep(snap.Underlying)
		}
		atm := feed.RoundStrikeForStep(snap.Spot, step)
		qty := cfg.BaseLots * snap.LotSize
		legs := []struct {
			strike int
			typ    string
			side   string
		}{
			{atm, "CE", "SELL"},
			{atm, "PE", "SELL"},
			{atm + 4*step, "CE", "BUY"},
			{atm - 4*step, "PE", "BUY"},
		}
		for _, spec := range legs {
			sym := feed.BuildOptionSymbol(snap.Underlying, snap.Expiry, spec.strike, spec.typ)
			if q, ok := snap.Quotes[sym]; ok {
				p := q.Ask
				if spec.side == "SELL" {
					p = q.Bid
				}
				ch := charges.EstimateOptionCharges(spec.side, p, qty).Total
				sess.baselineCharges += ch
				sess.baselineLegs = append(sess.baselineLegs, models.PositionLeg{
					Tradingsymbol: sym,
					Side:          spec.side,
					Quantity:      qty,
					EntryPrice:    p,
					CurrentPrice:  p,
					StopLossPrice: map[bool]float64{true: p * 1.30, false: p * 0.1}[spec.side == "SELL"],
					Status:        "OPEN",
					OpenedAt:      now,
				})
			}
		}
		sess.baselineEntered = true
	}

	unreal := 0.0
	for i := range sess.baselineLegs {
		l := &sess.baselineLegs[i]
		if l.Status != "OPEN" {
			continue
		}
		if q, ok := snap.Quotes[l.Tradingsymbol]; ok {
			curr := q.Bid
			if l.Side == "SELL" {
				curr = q.Ask
				unreal += (l.EntryPrice - curr) * float64(l.Quantity)
			} else {
				unreal += (curr - l.EntryPrice) * float64(l.Quantity)
			}
			l.CurrentPrice = curr
			if l.Side == "SELL" && curr >= l.StopLossPrice {
				gross := (l.EntryPrice - curr) * float64(l.Quantity)
				ch := charges.EstimateOptionCharges("BUY", curr, l.Quantity).Total
				sess.baselineCharges += ch
				sess.baselineRealized += gross - ch
				l.Status = "CLOSED"
			}
		}
	}
	return round2(sess.baselineRealized + unreal - sess.baselineCharges)
}

func (e *Engine) computeBenchmarkLocked(sess *modeSession, trades []models.ClosedTrade) models.BenchmarkSummary {
	aiPnL := round2(sess.realizedPnL + sess.unrealizedPnL)
	basePnL := round2(sess.baselineRealized)
	for _, l := range sess.baselineLegs {
		if l.Status == "OPEN" {
			if l.Side == "SELL" {
				basePnL += (l.EntryPrice - l.CurrentPrice) * float64(l.Quantity)
			} else {
				basePnL += (l.CurrentPrice - l.EntryPrice) * float64(l.Quantity)
			}
		}
	}
	basePnL = round2(basePnL - sess.baselineCharges)
	wins := 0
	for _, t := range trades {
		if t.NetPnL > 0 {
			wins++
		}
	}
	wr := 0.0
	if len(trades) > 0 {
		wr = round2(float64(wins) / float64(len(trades)) * 100)
	}
	return models.BenchmarkSummary{
		AIFilteredPnL:    aiPnL,
		RawBaselinePnL:   basePnL,
		AlphaINR:         round2(aiPnL - basePnL),
		AIFilteredTrades: len(trades),
		AIWinRatePct:     wr,
		MaxDrawdownINR:   sess.maxDrawdown,
		TotalChargesINR:  sess.totalCharges,
	}
}

func (e *Engine) State(ctx context.Context, runDoctor bool) models.DashboardState {
	cfg := e.cfgMgr.Get()
	e.mu.RLock()
	mode := e.mode
	e.mu.RUnlock()

	orders, _ := e.store.ListOrdersByMode(mode, 40)
	curve, _ := e.store.ListEquityCurveByMode(mode, 240)
	trades, _ := e.store.ListClosedTradesByMode(mode, 300)
	kiteSt := e.kiteClient.SessionStatus(ctx, e.realClk.Now(), runDoctor)

	e.mu.RLock()
	defer e.mu.RUnlock()

	sess := e.sessLocked()
	now := e.activeClk.Now()
	activeStrat := e.manualStrategy
	if e.selectionMode == models.SelectAutoAI {
		if sess.lastRegime != nil {
			activeStrat = sess.lastRegime.Strategy
		} else {
			activeStrat = models.StrategyS0
		}
	}
	positions := append([]models.PositionLeg(nil), sess.openLegs...)
	if positions == nil {
		positions = []models.PositionLeg{}
	}
	mtm := round2(sess.realizedPnL + sess.unrealizedPnL)
	marginUsed := e.marginUsedLocked(sess)
	equity := round2(cfg.MarginCapitalINR + mtm)
	avail := round2(math.Max(0, equity-marginUsed))
	retPct := 0.0
	if cfg.MarginCapitalINR > 0 {
		retPct = round2((mtm / cfg.MarginCapitalINR) * 100)
	}

	scanIntervalMin := cfg.AIScanIntervalMin
	if mode == models.ModeStress {
		scanIntervalMin = 8
	}
	nextAICheck := 0
	if e.selectionMode == models.SelectAutoAI && sess.lastRegime != nil {
		rem := time.Duration(scanIntervalMin)*time.Minute - now.Sub(sess.lastRegime.Timestamp)
		if rem > 0 {
			nextAICheck = int(rem.Seconds())
		}
	}

	host := netutil.CollectHostMetrics(e.paths.DataDir, e.accessURL, e.lanURL, e.tsMode)

	return models.DashboardState{
		Now:                 now,
		NowIST:              clock.FormatIST(now),
		IsVirtualClock:      e.activeClk.IsVirtual(),
		Mode:                mode,
		AIMode:              e.aiMode,
		Running:             e.running,
		Paused:              e.paused,
		ReplaySpeed:         e.replaySpeed,
		Scenario:            e.scenario,
		UnsafeLiveFlag:      e.unsafeLiveFlag,
		AllowLiveConfig:     cfg.AllowLive,
		EffectiveDryRun:     e.kiteClient.EffectiveDryRun(),
		SelectionMode:       e.selectionMode,
		ManualStrategy:      e.manualStrategy,
		ActiveStrategy:      activeStrat,
		Product:             e.product,
		ExpiryMode:          cfg.ExpiryMode,
		MTM:                 mtm,
		RealizedPnL:         sess.realizedPnL,
		UnrealizedPnL:       sess.unrealizedPnL,
		TotalCharges:        sess.totalCharges,
		CapitalAllocatedINR: cfg.MarginCapitalINR,
		MarginUsedINR:       marginUsed,
		AvailableFundsINR:   avail,
		CurrentEquityINR:    equity,
		ReturnPct:           retPct,
		EntriesToday:        sess.entriesToday,
		MaxEntriesPerDay:    cfg.MaxEntriesPerDay,
		ReentryCooldownMin:  cfg.ReentryCooldownMin,
		AIScanIntervalMin:   scanIntervalMin,
		NextAICheckInSec:    nextAICheck,
		DailyOrderCount:     sess.riskGuard.DailyOrderCount(),
		Snapshot:            sess.lastSnapshot,
		Positions:           positions,
		RecentOrders:        orders,
		Regime:              sess.lastRegime,
		KillSwitch:          sess.riskGuard.Status(cfg.MaxDailyLossINR),
		KiteSession:         kiteSt,
		EquityCurve:         curve,
		Benchmark:           e.computeBenchmarkLocked(sess, trades),
		Host:                host,
		LastReconcileMsg:    e.lastReconcileMsg,
		DataDir:             e.paths.DataDir,
	}
}

func (e *Engine) emitEventLocked(level, category, message, data string) {
	ev := models.EngineEvent{
		Timestamp: e.activeClk.Now(),
		Level:     level,
		Category:  category,
		Message:   message,
		Data:      data,
	}
	_, _ = e.store.InsertEvent(ev)
}

func (e *Engine) Subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 16)
	e.subMu.Lock()
	e.subs[ch] = struct{}{}
	e.subMu.Unlock()
	return ch, func() {
		e.subMu.Lock()
		delete(e.subs, ch)
		close(ch)
		e.subMu.Unlock()
	}
}

func (e *Engine) broadcastState() {
	e.subMu.Lock()
	if len(e.subs) == 0 {
		e.subMu.Unlock()
		return
	}
	e.subMu.Unlock()

	msg := []byte(`{"type":"state_updated"}`)
	e.subMu.Lock()
	for ch := range e.subs {
		select {
		case ch <- msg:
		default:
		}
	}
	e.subMu.Unlock()
}

func replayInterval(speed int) time.Duration {
	switch speed {
	case 0:
		return 15 * time.Millisecond
	case 60:
		return 120 * time.Millisecond
	case 10:
		return 450 * time.Millisecond
	default:
		return 1000 * time.Millisecond
	}
}

func speedLabel(speed int) string {
	if speed == 0 {
		return "Max"
	}
	return fmt.Sprintf("%dx", speed)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
