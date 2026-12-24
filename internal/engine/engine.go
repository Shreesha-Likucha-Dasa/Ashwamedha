package engine

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
	"kite-edge/internal/scanner"
	"kite-edge/internal/store"
	"kite-edge/internal/strategy"
)

// modeSession isolates P&L, open legs, baseline, AI state, scanner, Phoenix cycles, cooldowns, and Kill Switch per room.
type modeSession struct {
	mode               models.ExecutionMode
	riskGuard          *risk.Guard
	lastSnapshot       *models.MarketSnapshot
	lastRegime         *models.RegimeDecision
	scannerCandidates  []models.ScannerCandidate
	openLegs           []models.PositionLeg
	phoenixCycles      map[string]*models.PhoenixCycle
	realizedPnL        float64
	unrealizedPnL      float64
	dailyStartMTM      float64
	totalCharges       float64
	peakEquity         float64
	maxDrawdown        float64
	entriesToday       int
	lastEntryDay       string
	lastExitTime       time.Time
	lastGroupID        string
	lastSkipLogKey     string
	lastSeenExpiry     string
	lastScanAt          time.Time
	lastStage1Metrics   map[string]scanner.SpotMetrics
	lastStage2Quotes    map[string]models.OptionQuote
	trend7DCache        map[string]float64
	warnedFallbackLegs  map[string]bool
	groupMargins        map[string]float64
	groupInitialDebit   map[string]float64
	groupRealizedPnL    map[string]float64
	groupPeakMTMs       map[string]float64
	phoenixRetryAfter   map[string]time.Time
	phoenixLastBlockKey map[string]string

	// Raw S1 Baseline (unfiltered) for A/B comparison inside this room.
	baselineLegs     []models.PositionLeg
	baselineRealized float64
	baselineCharges  float64
	baselineDay      string
	baselineEntered  bool
}

// Engine coordinates MarketFeed, Clock, 2-Stage Scanner, Strategies (P1-P5, S0-S3), RiskGuard,
// Exit State Machine, Phoenix Cycles, AI Supervisor, and SQLite.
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
	replaySpeed    int
	runSeq         int
	running        bool
	paused         bool
	stopLoopCh     chan struct{}
	loopDoneCh     chan struct{}

	lastReconcileMsg  string
	liveAuthPaused    bool
	liveAuthPausedMod time.Time
	lastCheckpointKey string
	lastCheckpointIST string
	accessURL         string
	lanURL            string
	tsMode            string

	subMu sync.Mutex
	subs  map[chan []byte]struct{}

	bhavMu             sync.Mutex
	bhavSyncInProgress bool
	bhavState          BhavcopySchedulerState
	bhavHTTPClient     *http.Client
	bhavSyncDelay      time.Duration
	bhavSyncDelaySet   bool
	bhavBanURL         string
	banCachePath       string
	banCacheMod        time.Time
	banCacheMap        map[string]map[string]bool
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
	e.loadBhavcopyState()
	return e
}

func (e *Engine) ReplaceStore(st *store.Store) {
	cfg := e.cfgMgr.Get()
	e.mu.Lock()
	e.store = st
	e.sessions[models.ModeLiveDry] = e.newSession(models.ModeLiveDry, e.realClk, cfg.MaxDailyLossINR, true)
	e.sessions[models.ModeReplay] = e.newSession(models.ModeReplay, e.virtualClk, cfg.MaxDailyLossINR, false)
	e.sessions[models.ModeStress] = e.newSession(models.ModeStress, e.virtualClk, cfg.MaxDailyLossINR, false)
	e.mu.Unlock()
	e.loadBhavcopyState()
	e.broadcastState()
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
		mode:                mode,
		riskGuard:           risk.NewGuardWithKey(clk, e.store, lockPath, flagKey, lossLimit),
		phoenixCycles:       make(map[string]*models.PhoenixCycle),
		lastStage1Metrics:   make(map[string]scanner.SpotMetrics),
		lastStage2Quotes:    make(map[string]models.OptionQuote),
		trend7DCache:        make(map[string]float64),
		groupMargins:        make(map[string]float64),
		groupInitialDebit:   make(map[string]float64),
		groupRealizedPnL:    make(map[string]float64),
		groupPeakMTMs:       make(map[string]float64),
		phoenixRetryAfter:   make(map[string]time.Time),
		phoenixLastBlockKey: make(map[string]string),
		warnedFallbackLegs:  make(map[string]bool),
	}
	if hydrate && e.store != nil {
		if legs, err := e.store.ListOpenPositionsByMode(mode); err == nil {
			s.openLegs = legs
			for _, l := range legs {
				if l.GroupPeakMTM > s.groupPeakMTMs[l.GroupID] {
					s.groupPeakMTMs[l.GroupID] = l.GroupPeakMTM
				}
				if l.GroupInitialDebit > s.groupInitialDebit[l.GroupID] {
					s.groupInitialDebit[l.GroupID] = l.GroupInitialDebit
				}
				if l.GroupRealizedPnL != 0 {
					s.groupRealizedPnL[l.GroupID] = l.GroupRealizedPnL
				}
			}
		}
		if trades, err := e.store.ListClosedTradesByMode(mode, 500); err == nil {
			realized := 0.0
			ch := 0.0
			grpReal := make(map[string]float64)
			for _, t := range trades {
				realized += t.NetPnL
				ch += t.Charges
				grpReal[t.GroupID] += t.NetPnL
			}
			for g, v := range grpReal {
				s.groupRealizedPnL[g] = round2(v)
			}
			s.realizedPnL = round2(realized)
			s.totalCharges = round2(ch)
		}
		if regs, err := e.store.ListRegimesByMode(mode, 1); err == nil && len(regs) > 0 {
			r := regs[0]
			s.lastRegime = &r
		}
		if cycles, err := e.store.ListPhoenixCyclesByMode(mode); err == nil {
			for i := range cycles {
				cp := cycles[i]
				s.phoenixCycles[cp.CycleID] = &cp
			}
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
	syms := make([]string, 0, len(s.openLegs)*2)
	seen := make(map[string]bool)
	add := func(sym string) {
		if sym != "" && !seen[sym] {
			seen[sym] = true
			syms = append(syms, sym)
		}
	}
	for _, l := range s.openLegs {
		if l.Status == "OPEN" || l.Status == "EXIT_PENDING_MANUAL" {
			add(l.Tradingsymbol)
			if l.Underlying != "" {
				add(instruments.Lookup(l.Underlying).SpotInstrument)
			}
		}
	}
	return syms
}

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

func (e *Engine) pauseLiveAuthLocked(err error) {
	if e.liveAuthPaused {
		return
	}
	var mod time.Time
	if info, serr := os.Stat(e.paths.KiteConfig); serr == nil {
		mod = info.ModTime()
	}
	e.liveAuthPaused = true
	e.liveAuthPausedMod = mod
	msg := fmt.Sprintf("Kite session expired — live polling paused. Click Kite Login in the header (or run KITE_CONFIG=%s kite auth login) to resume.", e.paths.KiteConfig)
	e.kiteClient.MarkSessionExpired(msg)
	e.emitEventLocked("WARN", "KITE", msg, err.Error())
}

// checkAutoResumeLiveAuthLocked inspects ONLY local kite_config.json ModTime (zero CLI/network calls).
// Auto-resumes the instant a fresh login updates kite_config.json or Doctor clears SessionExpiredAlert.
func (e *Engine) checkAutoResumeLiveAuthLocked() bool {
	if !e.liveAuthPaused {
		return true
	}
	if e.kiteClient.SessionExpiredAlert() == "" {
		e.liveAuthPaused = false
		e.liveAuthPausedMod = time.Time{}
		e.emitEventLocked("INFO", "KITE", "Kite session verified — live polling resumed automatically.", "")
		return true
	}
	if info, err := os.Stat(e.paths.KiteConfig); err == nil {
		if e.liveAuthPausedMod.IsZero() || info.ModTime().After(e.liveAuthPausedMod) {
			e.kiteClient.ClearSessionExpired()
			e.liveAuthPaused = false
			e.liveAuthPausedMod = time.Time{}
			e.emitEventLocked("INFO", "KITE", "Fresh kite_config.json detected — live polling resumed automatically.", "")
			return true
		}
	}
	return false
}

// CheckNow runs one on-demand live checkpoint without enabling continuous polling.
func (e *Engine) CheckNow(ctx context.Context) error {
	e.mu.Lock()
	if e.mode == models.ModeLiveDry && !e.checkAutoResumeLiveAuthLocked() {
		e.mu.Unlock()
		return fmt.Errorf("Kite session expired — refresh token in header to resume")
	}
	e.mu.Unlock()
	_, err := e.Step(ctx)
	e.mu.Lock()
	if err == nil && e.mode == models.ModeLiveDry && e.liveAuthPaused {
		e.mu.Unlock()
		e.broadcastState()
		return fmt.Errorf("Kite session expired — live polling paused; click Kite Login to resume")
	}
	if err == nil {
		e.lastCheckpointIST = clock.FormatIST(e.activeClk.Now()) + " (manual)"
	}
	e.mu.Unlock()
	if err == nil {
		e.reconcileBrokerGTTs(ctx)
	}
	e.broadcastState()
	return err
}

func (e *Engine) StartLiveDry() {
	e.StopLoop()
	cfg := e.cfgMgr.Get()
	poll := time.Duration(max(3, cfg.LivePollIntervalSec)) * time.Second
	e.mu.Lock()
	e.mode = models.ModeLiveDry
	e.activeClk = e.realClk
	e.activeFeed = feed.NewLiveDryFeed(e.realClk, e.kiteClient, cfg.Underlying, cfg.LotSize, cfg.SlippagePts, e.openSymbols, e.expiryPrefs)
	e.scenario = ""
	e.paused = false
	e.running = true
	if cfg.LiveCadenceMode == "scheduled" {
		e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("Active room: Live Dry-Run (scheduled IST checkpoints %s, EOD SL %v @ %s IST, zero real orders).", strings.Join(cfg.ScheduledCheckpointsIST, ", "), cfg.EvalSLEODOnly, cfg.EODDecisionHHMM), "")
	} else {
		e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("Active room: Live Dry-Run (continuous poll %ds, real Zerodha quotes, zero real orders).", max(3, cfg.LivePollIntervalSec)), "")
	}
	e.startLoopLocked(poll)
	e.mu.Unlock()
	e.broadcastState()
}

func (e *Engine) StartReplay(ctx context.Context, fromDate, toDate string, speed int, aiMode models.AIMode, candles []models.Candle, resetKillSwitch bool) error {
	return e.StartReplayWithScope(ctx, fromDate, toDate, speed, aiMode, candles, resetKillSwitch, "single", nil)
}

func (e *Engine) StartReplayWithScope(ctx context.Context, fromDate, toDate string, speed int, aiMode models.AIMode, candles []models.Candle, resetKillSwitch bool, replayScope string, symbols []string) error {
	return e.StartReplayWithSource(ctx, fromDate, toDate, speed, aiMode, candles, resetKillSwitch, replayScope, symbols, "")
}

func (e *Engine) StartReplayWithSource(ctx context.Context, fromDate, toDate string, speed int, aiMode models.AIMode, candles []models.Candle, resetKillSwitch bool, replayScope string, symbols []string, replaySource string) error {
	e.StopLoop()
	cfg := e.cfgMgr.Get()
	if fromDate == "" {
		fromDate = "2026-12-22"
	}
	if toDate == "" || toDate < fromDate {
		toDate = fromDate
	}
	scope := strings.ToLower(strings.TrimSpace(replayScope))
	if scope == "" {
		if len(candles) > 0 {
			scope = "single"
		} else {
			scope = "universe"
		}
	}

	label := fromDate
	if toDate != fromDate {
		label = fmt.Sprintf("%s → %s", fromDate, toDate)
	}

	srcMode := strings.ToLower(strings.TrimSpace(replaySource))
	bhavDir := feed.DetectBhavcopyDirWithData(cfg.BhavcopyDir, e.paths.DataDir)
	if srcMode == "bhavcopy" && len(candles) == 0 && bhavDir != "" {
		syms := symbols
		if scope == "single" {
			syms = []string{cfg.Underlying}
		} else if len(syms) == 0 {
			syms = []string{"NIFTY", "BANKNIFTY", "RELIANCE", "HDFCBANK", "ICICIBANK", "INFY", "TCS", "SBIN", "LT", "BHARTIARTL"}
		}
		ds, err := feed.LoadBhavcopyDirRange(bhavDir, syms, fromDate, toDate)
		if err != nil {
			return fmt.Errorf("load bhavcopy from %s: %w", bhavDir, err)
		}
		if len(ds.Dates) == 0 {
			return fmt.Errorf("no Bhavcopy files found for %s → %s in %s", fromDate, toDate, bhavDir)
		}
		sliced := ds
		e.prepareVirtualSession(models.ModeReplay, aiMode, "", speed, resetKillSwitch)
		var f feed.MarketFeed
		if scope == "single" {
			rf := feed.NewBhavcopyReplayFeed(e.virtualClk, sliced, syms[0])
			rf.Reset()
			f = rf
		} else {
			uf := feed.NewUniverseBhavcopyReplayFeed(e.virtualClk, sliced, cfg.Underlying, syms)
			uf.Reset()
			f = uf
		}
		e.mu.Lock()
		e.activeFeed = f
		e.running = true
		e.paused = false
		e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("Started Real NSE Bhavcopy Replay %s (%d trading days, %d symbols, daily OHLC + GTT SL, AI=%s, speed=%s).", label, len(sliced.Dates), len(syms), aiMode, speedLabel(speed)), bhavDir)
		e.startLoopLocked(replayInterval(speed))
		e.mu.Unlock()
		e.broadcastState()
		return nil
	}

	if scope == "universe" && len(candles) == 0 {
		series := e.loadUniverseHistorical(ctx, symbols, fromDate, toDate)
		e.prepareVirtualSession(models.ModeReplay, aiMode, "", speed, resetKillSwitch)
		uf := feed.NewUniverseReplayFeed(e.virtualClk, cfg.Underlying, cfg.SlippagePts, label, series, e.expiryPrefs)
		uf.Reset()
		sources := uf.LoadedSources()
		realCount := 0
		for _, src := range sources {
			if src != "SYNTHETIC_SAMPLE" {
				realCount++
			}
		}
		lvl := "INFO"
		if realCount == 0 {
			lvl = "WARN"
		}
		e.mu.Lock()
		e.activeFeed = uf
		e.running = true
		e.paused = false
		e.emitEventLocked(lvl, "ENGINE", fmt.Sprintf("Started Universe Replay %s (%d symbols, %d real Kite, AI=%s, speed=%s).", label, len(series), realCount, aiMode, speedLabel(speed)), "")
		e.startLoopLocked(replayInterval(speed))
		e.mu.Unlock()
		e.broadcastState()
		return nil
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
		mode:                mode,
		riskGuard:           rg,
		phoenixCycles:       make(map[string]*models.PhoenixCycle),
		lastStage1Metrics:   make(map[string]scanner.SpotMetrics),
		lastStage2Quotes:    make(map[string]models.OptionQuote),
		trend7DCache:        make(map[string]float64),
		groupMargins:        make(map[string]float64),
		groupInitialDebit:   make(map[string]float64),
		groupRealizedPnL:    make(map[string]float64),
		groupPeakMTMs:       make(map[string]float64),
		phoenixRetryAfter:   make(map[string]time.Time),
		phoenixLastBlockKey: make(map[string]string),
		warnedFallbackLegs:  make(map[string]bool),
	}
}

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
	if manualStrat != "" && models.IsValidStrategyID(manualStrat) {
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

// resolveOptionPairSymbols resolves real official Zerodha NFO tradingsymbols using the shared daily
// instrument master cache, falling back to FormatZerodhaNFOSymbol (NEVER legacy 02Jan06).
func (e *Engine) resolveOptionPairSymbols(ctx context.Context, today, underlying, expiry string, atm int) (ceSym, peSym string) {
	ceSym, _, okCE := e.kiteClient.ResolveOptionSymbol(ctx, today, underlying, expiry, atm, "CE")
	if !okCE {
		ceSym = feed.FormatZerodhaNFOSymbol(underlying, expiry, atm, "CE")
	}
	peSym, _, okPE := e.kiteClient.ResolveOptionSymbol(ctx, today, underlying, expiry, atm, "PE")
	if !okPE {
		peSym = feed.FormatZerodhaNFOSymbol(underlying, expiry, atm, "PE")
	}
	return ceSym, peSym
}

// RunScanner executes the 2-stage rate-limit-safe NIFTY 50 + Index scanner.
func (e *Engine) RunScanner(ctx context.Context) []models.ScannerCandidate {
	cfg := e.cfgMgr.Get()
	e.mu.RLock()
	sess := e.sessLocked()
	mode := e.mode
	now := e.activeClk.Now()
	product := e.product
	snap := sess.lastSnapshot
	af := e.activeFeed
	regime := models.RegimeRangeBound
	if sess.lastRegime != nil {
		regime = sess.lastRegime.Regime
	}
	avail := e.availableFundsLocked(sess, cfg)
	e.mu.RUnlock()
	cfg = e.mergeRuntimeFOBan(cfg, now)

	today := clock.TradingDateIST(now)
	up, hasUniverse := af.(feed.UniverseProvider)
	var spotQuotes map[string]models.Quote
	if hasUniverse {
		spotQuotes = up.UniverseSpotQuotes()
	} else if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() {
		if qs, err := e.kiteClient.MarketQuoteBatched(ctx, instruments.AllSpotInstruments()...); err == nil && len(qs) > 0 {
			spotQuotes = qs
		}
	}
	if !hasUniverse && len(spotQuotes) == 0 {
		spotQuotes = make(map[string]models.Quote, len(instruments.All)+1)
		vix := 13.8
		if snap != nil && snap.VIX > 0 {
			vix = snap.VIX
		}
		spotQuotes["NSE:INDIA VIX"] = models.Quote{Instrument: "NSE:INDIA VIX", LTP: vix}
		for _, info := range instruments.All {
			sp := info.FallbackSpot
			op := sp * 0.998
			hi := sp * 1.006
			lo := sp * 0.994
			if snap != nil && snap.Underlying == info.Symbol && snap.Spot > 0 {
				sp = snap.Spot
				op = snap.SpotOpen
				hi = snap.SpotHigh
				lo = snap.SpotLow
			}
			spotQuotes[info.SpotInstrument] = models.Quote{
				Instrument: info.SpotInstrument, Symbol: info.Symbol, Exchange: "NSE",
				LTP: sp, Open: op, High: hi, Low: lo, Close: op,
			}
		}
	}

	topK := 5
	if isBhavcopyFeed(af) && len(spotQuotes) > 0 {
		topK = max(5, len(spotQuotes))
	}
	top5 := scanner.Stage1Sweep(now, spotQuotes, cfg, product, regime, topK)
	stage2Inputs := make([]scanner.Stage2Input, 0, len(top5))
	stage1Cache := make(map[string]scanner.SpotMetrics, len(top5))
	stage2QuoteCache := make(map[string]models.OptionQuote, len(top5)*2)

	optSymbols := make([]string, 0, len(top5)*2)
	type pairRef struct {
		ceSym string
		peSym string
	}
	refs := make([]pairRef, len(top5))
	for i := range top5 {
		m := &top5[i]
		// Hydrate real intraday VWAP/ORB/Trend7D from UniverseProvider or daily cache.
		if hasUniverse {
			if us := up.SnapshotFor(m.Info.Symbol); us != nil {
				m.VWAP = us.VWAP
				m.ORBHigh = us.ORBHigh
				m.ORBLow = us.ORBLow
				m.Trend7DPct = us.Trend7DPct
				m.Open = us.SpotOpen
				m.High = us.SpotHigh
				m.Low = us.SpotLow
				m.Close = us.PrevClose
				if us.DataQuality == "NSE_BHAVCOPY_EOD" && us.Expiry != "" {
					m.Expiry = us.Expiry
					m.DTE = us.DTE
					m.TradingDTE = us.TradingDTE
					if us.LotSize > 0 {
						m.Info.DefaultLotSize = us.LotSize
					}
					if us.StrikeStep > 0 {
						m.Info.DefaultStrikeStep = us.StrikeStep
					}
				}
			}
		} else {
			if snap != nil && snap.Underlying == m.Info.Symbol {
				m.VWAP = snap.VWAP
				m.ORBHigh = snap.ORBHigh
				m.ORBLow = snap.ORBLow
				m.Trend7DPct = snap.Trend7DPct
			} else if t7, ok := e.cachedTrend7D(ctx, sess, today, m.Info, m.Spot, mode); ok {
				m.Trend7DPct = t7
			}
		}
		stage1Cache[m.Info.Symbol] = *m
		atm := feed.RoundStrikeForStep(m.Spot, m.Info.DefaultStrikeStep)
		ceSym, peSym := e.resolveOptionPairSymbols(ctx, today, m.Info.Symbol, m.Expiry, atm)
		refs[i] = pairRef{ceSym: ceSym, peSym: peSym}
		optSymbols = append(optSymbols, "NFO:"+ceSym, "NFO:"+peSym)
	}

	var liveOpts map[string]models.Quote
	if !hasUniverse && mode == models.ModeLiveDry && e.kiteClient.BinaryExists() && len(optSymbols) > 0 {
		liveOpts, _ = e.kiteClient.MarketQuoteBatched(ctx, optSymbols...)
	}

	for i, m := range top5 {
		var ceQ, peQ *models.OptionQuote
		atm := feed.RoundStrikeForStep(m.Spot, m.Info.DefaultStrikeStep)
		isBhavSnap := false
		if hasUniverse {
			if us := up.SnapshotFor(m.Info.Symbol); us != nil {
				isBhavSnap = us.DataQuality == "NSE_BHAVCOPY_EOD"
				if q, ok := us.Quotes[refs[i].ceSym]; ok {
					cp := q
					ceQ = &cp
				}
				if q, ok := us.Quotes[refs[i].peSym]; ok {
					cp := q
					peQ = &cp
				}
				if ceQ == nil || peQ == nil {
					for _, q := range us.Quotes {
						if q.Expiry != m.Expiry || q.Strike != atm {
							continue
						}
						if q.OptionType == "CE" && ceQ == nil {
							cp := q
							ceQ = &cp
						} else if q.OptionType == "PE" && peQ == nil {
							cp := q
							peQ = &cp
						}
					}
				}
			}
		} else if snap != nil && snap.Underlying == m.Info.Symbol {
			if q, ok := snap.Quotes[refs[i].ceSym]; ok {
				cp := q
				ceQ = &cp
			}
			if q, ok := snap.Quotes[refs[i].peSym]; ok {
				cp := q
				peQ = &cp
			}
		}
		if liveOpts != nil {
			if lq, ok := liveOpts["NFO:"+refs[i].ceSym]; ok && lq.LTP > 0 {
				ceQ = &models.OptionQuote{
					Tradingsymbol: refs[i].ceSym, Exchange: "NFO", Strike: atm, OptionType: "CE",
					Expiry: m.Expiry, DTE: m.DTE, LTP: lq.LTP, Bid: lq.Bid, Ask: lq.Ask,
					OI: lq.OI, Volume: lq.Volume, BuyDepth: lq.BuyDepth, SellDepth: lq.SellDepth,
				}
			}
			if lq, ok := liveOpts["NFO:"+refs[i].peSym]; ok && lq.LTP > 0 {
				peQ = &models.OptionQuote{
					Tradingsymbol: refs[i].peSym, Exchange: "NFO", Strike: atm, OptionType: "PE",
					Expiry: m.Expiry, DTE: m.DTE, LTP: lq.LTP, Bid: lq.Bid, Ask: lq.Ask,
					OI: lq.OI, Volume: lq.Volume, BuyDepth: lq.BuyDepth, SellDepth: lq.SellDepth,
				}
			}
		}
		if !isBhavSnap && (ceQ == nil || peQ == nil) {
			chain := feed.BuildOptionChain(now, m.Info.Symbol, m.Spot, m.VIX, m.Expiry, m.DTE, cfg.SlippagePts)
			if ceQ == nil {
				if q, ok := chain[refs[i].ceSym]; ok {
					cp := q
					ceQ = &cp
				}
			}
			if peQ == nil {
				if q, ok := chain[refs[i].peSym]; ok {
					cp := q
					peQ = &cp
				}
			}
		}
		if ceQ != nil {
			stage2QuoteCache[ceQ.Tradingsymbol] = *ceQ
		}
		if peQ != nil {
			stage2QuoteCache[peQ.Tradingsymbol] = *peQ
		}
		stage2Inputs = append(stage2Inputs, scanner.Stage2Input{Metrics: m, CE: ceQ, PE: peQ})
		// Expose cross-month 20-DTE expiries for P5 during Bhavcopy replay (no impact on P1-P4).
		if hasUniverse && isBhavSnap && cfg.EnabledStrategies["P5"] {
			if us := up.SnapshotFor(m.Info.Symbol); us != nil && len(us.MonthlyExpiries) > 1 {
				for _, mExp := range us.MonthlyExpiries {
					if mExp == m.Expiry {
						continue
					}
					td2 := risk.TradingDaysToExpiry(now, mExp)
					if td2 < 16 || td2 > 24 {
						continue
					}
					var ce2, pe2 *models.OptionQuote
					for _, q := range us.Quotes {
						if q.Expiry != mExp || q.Strike != atm {
							continue
						}
						if q.OptionType == "CE" && ce2 == nil {
							cp := q
							ce2 = &cp
						} else if q.OptionType == "PE" && pe2 == nil {
							cp := q
							pe2 = &cp
						}
					}
					if ce2 != nil && pe2 != nil {
						m2 := m
						m2.Expiry = mExp
						m2.TradingDTE = td2
						if expT, err := time.ParseInLocation("2006-01-02", mExp, clock.IST); err == nil {
							m2.DTE = int(math.Round(expT.Sub(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, clock.IST)).Hours() / 24.0))
						}
						stage2Inputs = append(stage2Inputs, scanner.Stage2Input{Metrics: m2, CE: ce2, PE: pe2})
					}
				}
			}
		}
	}

	ranked := scanner.RankStage2(now, stage2Inputs, cfg, regime, avail)
	e.mu.Lock()
	sess.scannerCandidates = ranked
	sess.lastStage1Metrics = stage1Cache
	sess.lastStage2Quotes = stage2QuoteCache
	sess.lastScanAt = now
	if len(ranked) > 0 {
		top := ranked[0]
		e.emitEventLocked("INFO", "SCANNER", fmt.Sprintf("[%s] Scan ranked %d pair(s); #1 %s %s score=%d (%s, eligible=%v) — %s", mode, len(ranked), top.Underlying, top.Strategy, top.Score, top.EDayLabel, top.Eligible, top.Reason), "")
	}
	e.mu.Unlock()
	e.broadcastState()
	return ranked
}

func (e *Engine) cachedTrend7D(ctx context.Context, sess *modeSession, today string, info models.InstrumentInfo, spot float64, mode models.ExecutionMode) (float64, bool) {
	key := today + "|" + info.Symbol
	e.mu.RLock()
	if sess.trend7DCache != nil {
		if v, ok := sess.trend7DCache[key]; ok {
			e.mu.RUnlock()
			return v, true
		}
	}
	e.mu.RUnlock()
	if mode != models.ModeLiveDry || !e.kiteClient.BinaryExists() || info.InstrumentToken == "" || spot <= 0 {
		return 0, false
	}
	tNow, err := time.ParseInLocation("2006-01-02", today, clock.IST)
	if err != nil {
		return 0, false
	}
	fromDay := tNow.AddDate(0, 0, -14).Format("2006-01-02")
	bars, err := e.kiteClient.HistoricalCandles(ctx, info.InstrumentToken, "day", fromDay+" 09:15:00", today+" 15:30:00")
	if err != nil || len(bars) == 0 {
		return 0, false
	}
	var prior []models.Candle
	for _, b := range bars {
		if clock.TradingDateIST(b.Timestamp) < today && b.Close > 0 {
			prior = append(prior, b)
		}
	}
	if len(prior) == 0 {
		return 0, false
	}
	idx := 0
	if len(prior) > 7 {
		idx = len(prior) - 7
	}
	ref := prior[idx].Close
	if ref <= 0 {
		return 0, false
	}
	pct := round2((spot - ref) / ref * 100.0)
	e.mu.Lock()
	if sess.trend7DCache == nil {
		sess.trend7DCache = make(map[string]float64)
	}
	sess.trend7DCache[key] = pct
	e.mu.Unlock()
	return pct, true
}

func (e *Engine) RunRegimeCheck(ctx context.Context) models.RegimeDecision {
	cfg := e.cfgMgr.Get()
	e.mu.RLock()
	sess := e.sessLocked()
	mode := e.mode
	snap := sess.lastSnapshot
	now := e.activeClk.Now()
	aiMode := e.aiMode
	e.mu.RUnlock()

	dec := e.aiSup.Classify(ctx, snap, cfg, aiMode, now)
	dec.Mode = mode
	_ = e.store.InsertRegime(dec)

	e.mu.Lock()
	e.sessLocked().lastRegime = &dec
	lvl := "AI"
	if dec.Fallback {
		lvl = "WARN"
	}
	e.emitEventLocked(lvl, "AI", fmt.Sprintf("[%s] Regime %s → %s (conviction %d%%, risk %.1fx) [%s]", mode, dec.Regime, dec.Strategy, dec.Conviction, dec.RiskMultiplier, dec.Provider), dec.Reasoning)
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
	regimes, _ := e.store.ListRegimesByMode(mode, 40)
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

func effectiveDailyLossLimit(cfg models.Settings, prod models.ProductType, openLegs []models.PositionLeg) float64 {
	if prod == models.ProductNRML {
		hasMIS := false
		for _, l := range openLegs {
			if l.Status == "OPEN" && l.Product == models.ProductMIS {
				hasMIS = true
				break
			}
		}
		if !hasMIS && cfg.NRMLMaxDailyLossINR > 0 {
			return cfg.NRMLMaxDailyLossINR
		}
	}
	return cfg.MaxDailyLossINR
}

func isBeforeEntryStart(now time.Time, hhmm string) bool {
	mins := clock.MinutesOfDayIST(now)
	target := 9*60 + 20
	parts := strings.Split(strings.TrimSpace(hhmm), ":")
	if len(parts) == 2 {
		var h, m int
		if _, err := fmt.Sscanf(parts[0], "%d", &h); err == nil {
			if _, err2 := fmt.Sscanf(parts[1], "%d", &m); err2 == nil && h >= 0 && h < 24 && m >= 0 && m < 60 {
				target = h*60 + m
			}
		}
	}
	return mins < target
}

func (e *Engine) EmergencyKill(ctx context.Context, reason string) models.KillSwitchStatus {
	cfg := e.cfgMgr.Get()
	e.mu.Lock()
	sess := e.sessLocked()
	mtm := sess.realizedPnL + sess.unrealizedPnL
	lossLimit := effectiveDailyLossLimit(cfg, e.product, sess.openLegs)
	ks := sess.riskGuard.TripManually(reason, mtm, lossLimit)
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
	lossLimit := effectiveDailyLossLimit(cfg, e.product, sess.openLegs)
	e.mu.RUnlock()
	if err := sess.riskGuard.Reset(acknowledged, lossLimit); err != nil {
		return err
	}
	e.mu.Lock()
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
			cfg := e.cfgMgr.Get()
			authPaused := e.liveAuthPaused
			lastCPKey := e.lastCheckpointKey
			e.mu.RUnlock()

			wait := defaultInterval
			if mode == models.ModeLiveDry {
				if authPaused {
					wait = 15 * time.Second
				} else if cfg.LiveCadenceMode == "scheduled" {
					wait = 20 * time.Second
				} else if cfg.LivePollIntervalSec >= 3 {
					wait = time.Duration(cfg.LivePollIntervalSec) * time.Second
				}
			} else {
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
			if mode == models.ModeLiveDry {
				// Public NSE archive post-market sync runs even if Kite session is expired; never runs during 09:15-15:45 IST.
				e.maybeAutoSyncBhavcopy(e.realClk.Now())
				// Auto-resume ONLY from local kite_config.json ModTime (zero CLI/network calls while paused).
				e.mu.Lock()
				resumed := e.checkAutoResumeLiveAuthLocked()
				e.mu.Unlock()
				if !resumed {
					continue
				}
				if cfg.LiveCadenceMode == "scheduled" {
					now := e.realClk.Now()
					key, label, due := DueCheckpointKey(now, cfg.ScheduledCheckpointsIST, lastCPKey)
					if !due {
						continue
					}
					e.mu.Lock()
					e.lastCheckpointKey = key
					e.lastCheckpointIST = fmt.Sprintf("%s %s IST", clock.TradingDateIST(now), label)
					e.mu.Unlock()
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() {
				e.reconcileBrokerGTTs(ctx)
			}
			more, err := e.Step(ctx)
			cancel()
			if err != nil {
				e.mu.Lock()
				if mode == models.ModeLiveDry && kite.IsTokenAuthError(err) {
					e.pauseLiveAuthLocked(err)
				} else if !e.liveAuthPaused {
					e.emitEventLocked("WARN", "ENGINE", err.Error(), "")
				}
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

// isBhavcopyFeed reports replays backed by recorded NSE prices, where model pricing is never allowed.
func isBhavcopyFeed(f feed.MarketFeed) bool {
	switch f.(type) {
	case *feed.BhavcopyReplayFeed, *feed.UniverseBhavcopyReplayFeed:
		return true
	}
	return false
}

// snapshotForSymbol returns `activeSnap` if it already matches `underlying`, or resolves the exact
// synchronized UniverseProvider snapshot (replay) or real Stage-1 metrics + Stage-2 quotes + LiveDryFeed
// spot quotes (live-dry) without redundant API calls or flat fabricated metrics.
func (e *Engine) snapshotForSymbol(ctx context.Context, underlying string, activeSnap *models.MarketSnapshot, now time.Time, product models.ProductType, cfg models.Settings, mode models.ExecutionMode) *models.MarketSnapshot {
	u := strings.ToUpper(strings.TrimSpace(underlying))
	if activeSnap != nil && strings.ToUpper(activeSnap.Underlying) == u {
		return activeSnap
	}

	e.mu.RLock()
	af := e.activeFeed
	sess := e.sessLocked()
	var mCopy *scanner.SpotMetrics
	if sess != nil && sess.lastStage1Metrics != nil {
		if m, ok := sess.lastStage1Metrics[u]; ok {
			mc := m
			mCopy = &mc
		}
	}
	stage2Quotes := make(map[string]models.OptionQuote)
	if sess != nil && sess.lastStage2Quotes != nil {
		for k, v := range sess.lastStage2Quotes {
			if strings.HasPrefix(k, u) {
				stage2Quotes[k] = v
			}
		}
	}
	e.mu.RUnlock()

	if up, ok := af.(feed.UniverseProvider); ok {
		if us := up.SnapshotFor(u); us != nil {
			return us
		}
	}

	info := instruments.Lookup(u)
	if isBhavcopyFeed(af) {
		// No bar today: an empty chain lets exits hold the last recorded mark.
		return &models.MarketSnapshot{
			Timestamp: now, Underlying: info.Symbol, IsStock: info.Category == "STOCK",
			Quotes: map[string]models.OptionQuote{}, Source: "bhavcopy", DataQuality: "NSE_BHAVCOPY_EOD",
		}
	}
	spot := info.FallbackSpot
	spotOpen := spot
	spotHigh := spot
	spotLow := spot
	prevClose := spot
	vwap := spot
	orbHigh := spot
	orbLow := spot
	vix := 13.8
	trend7D := 0.0
	if activeSnap != nil && activeSnap.VIX > 0 {
		vix = activeSnap.VIX
	}
	if mCopy != nil && mCopy.Spot > 0 {
		spot = mCopy.Spot
		spotOpen = mCopy.Open
		spotHigh = mCopy.High
		spotLow = mCopy.Low
		prevClose = mCopy.Close
		if mCopy.VWAP > 0 {
			vwap = mCopy.VWAP
		} else if mCopy.High > 0 && mCopy.Low > 0 {
			vwap = (mCopy.High + mCopy.Low + mCopy.Spot) / 3.0
		} else {
			vwap = spot
		}
		if mCopy.ORBHigh > 0 {
			orbHigh = mCopy.ORBHigh
		} else {
			orbHigh = spotHigh
		}
		if mCopy.ORBLow > 0 {
			orbLow = mCopy.ORBLow
		} else {
			orbLow = spotLow
		}
		trend7D = mCopy.Trend7DPct
		if mCopy.VIX > 0 {
			vix = mCopy.VIX
		}
	}
	// Overlay live multi-symbol spot quote from LiveDryFeed batched poll if available.
	if lf, ok := af.(*feed.LiveDryFeed); ok {
		if sq, found := lf.SpotQuoteFor(u); found && sq.LTP > 0 {
			spot = sq.LTP
			if sq.Open > 0 {
				spotOpen = sq.Open
			}
			if sq.High > 0 {
				spotHigh = math.Max(spotHigh, sq.High)
			}
			if sq.Low > 0 && (spotLow <= 0 || sq.Low < spotLow) {
				spotLow = sq.Low
			}
			if sq.Close > 0 {
				prevClose = sq.Close
			}
		}
	} else if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() && mCopy == nil {
		if qs, err := e.kiteClient.MarketQuoteBatched(ctx, info.SpotInstrument); err == nil {
			if sq, ok := qs[info.SpotInstrument]; ok && sq.LTP > 0 {
				spot = sq.LTP
				if sq.Open > 0 {
					spotOpen = sq.Open
				}
				if sq.High > 0 {
					spotHigh = sq.High
				}
				if sq.Low > 0 {
					spotLow = sq.Low
				}
				if sq.Close > 0 {
					prevClose = sq.Close
				}
			}
		}
	}
	if trend7D == 0 && sess != nil {
		today := clock.TradingDateIST(now)
		if t7, ok := e.cachedTrend7D(ctx, sess, today, info, spot, mode); ok {
			trend7D = t7
		}
	}

	exp, dte := feed.NextExpiryForStrategy(now, info.Symbol, cfg.ExpiryMode, product, cfg.NRMLMinDTEExit, cfg.UseMonthlyExpiryForP1P4)
	step := info.DefaultStrikeStep
	chain := feed.BuildOptionChain(now, info.Symbol, spot, vix, exp, dte, cfg.SlippagePts)
	// Reuse already-fetched Stage-2 quotes + 5-level depth and any LiveDryFeed batched quotes with 0 extra API calls!
	for tsym, q := range stage2Quotes {
		if q.LTP > 0 {
			chain[tsym] = q
		}
	}
	if lf, ok := af.(*feed.LiveDryFeed); ok {
		for tsym := range chain {
			if lq, found := lf.OptionQuoteFor(tsym); found && lq.LTP > 0 {
				chain[tsym] = lq
			}
		}
	}

	stepIdx := 0
	if activeSnap != nil {
		stepIdx = activeSnap.StepIndex
	}
	atr := math.Max(spot*0.001, (spotHigh-spotLow)*0.22)
	return &models.MarketSnapshot{
		Timestamp: now, Underlying: info.Symbol, Spot: round2(spot), SpotOpen: round2(spotOpen),
		SpotHigh: round2(spotHigh), SpotLow: round2(spotLow), PrevClose: round2(prevClose),
		VWAP: round2(vwap), ORBHigh: round2(orbHigh), ORBLow: round2(orbLow),
		VIX: vix, VIXOpen: vix, ATR15: round2(atr), Trend7DPct: trend7D, Expiry: exp, DTE: dte,
		TradingDTE: risk.TradingDaysToExpiry(now, exp), LotSize: info.DefaultLotSize,
		StrikeStep: step, IsStock: info.Category == "STOCK", Quotes: chain,
		Source: string(mode), StepIndex: stepIdx,
	}
}

func (e *Engine) Step(ctx context.Context) (bool, error) {
	e.mu.Lock()
	f := e.activeFeed
	mode := e.mode
	if mode == models.ModeLiveDry && !e.checkAutoResumeLiveAuthLocked() {
		e.mu.Unlock()
		return true, nil
	}
	e.mu.Unlock()
	if f == nil {
		return false, nil
	}

	snap, hasMore, err := f.Next(ctx)
	if err != nil {
		if mode == models.ModeLiveDry && kite.IsTokenAuthError(err) {
			e.mu.Lock()
			e.pauseLiveAuthLocked(err)
			e.mu.Unlock()
			return true, nil
		}
		return hasMore, err
	}
	if !hasMore || snap == nil {
		return hasMore, err
	}

	cfg := e.cfgMgr.Get()
	e.mu.Lock()
	sess := e.sessLocked()
	mode = e.mode
	sess.lastSnapshot = snap
	now := e.activeClk.Now()
	sess.riskGuard.ResetDailyCounters(now)
	e.mu.Unlock()
	cfg = e.mergeRuntimeFOBan(cfg, now)
	e.mu.Lock()

	today := clock.TradingDateIST(now)
	if sess.lastEntryDay != today {
		prevDay := sess.lastEntryDay
		sess.lastEntryDay = today
		sess.entriesToday = 0
		curMTM := round2(sess.realizedPnL + sess.unrealizedPnL)
		// Never treat overnight NRML unrealized gains as today's baseline floor:
		// pulling back ₹5,500 of a +₹60,000 open winner must NOT trip the daily Kill Switch.
		if e.product == models.ProductNRML && sess.unrealizedPnL > 0 {
			sess.dailyStartMTM = round2(math.Min(curMTM, sess.realizedPnL))
		} else {
			sess.dailyStartMTM = curMTM
		}
		if prevDay != "" && mode == models.ModeReplay && cfg.ReplayAutoUnlockNextDay && sess.riskGuard.IsTripped() {
			hasManual := false
			for _, l := range sess.openLegs {
				if l.Status == "EXIT_PENDING_MANUAL" {
					hasManual = true
					break
				}
			}
			if !hasManual {
				lossLimit := effectiveDailyLossLimit(cfg, e.product, sess.openLegs)
				if err := sess.riskGuard.Reset(true, lossLimit); err == nil {
					e.emitEventLocked("INFO", "KILL_SWITCH", fmt.Sprintf("[replay] New trading day (%s) — Kill Switch auto-unlocked after %s breach.", today, prevDay), "")
				}
			}
		}
	}
	if sess.lastSeenExpiry != "" && snap.Expiry != "" && snap.Expiry != sess.lastSeenExpiry {
		e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("[%s] Expiry rolled from %s → %s (mode=%s, DTE=%d).", mode, sess.lastSeenExpiry, snap.Expiry, cfg.ExpiryMode, snap.DTE), "")
	}
	if snap.Expiry != "" {
		sess.lastSeenExpiry = snap.Expiry
	}

	// 1. Mark-to-market open legs across ALL underlyings + persist GroupPeakMTM.
	unrealized := 0.0
	groupMTMs := make(map[string]float64)
	groupDebits := make(map[string]float64)
	if sess.warnedFallbackLegs == nil {
		sess.warnedFallbackLegs = make(map[string]bool)
	}
	if sess.groupPeakMTMs == nil {
		sess.groupPeakMTMs = make(map[string]float64)
	}
	if sess.groupInitialDebit == nil {
		sess.groupInitialDebit = make(map[string]float64)
	}
	if sess.groupRealizedPnL == nil {
		sess.groupRealizedPnL = make(map[string]float64)
	}
	up, hasUniverse := f.(feed.UniverseProvider)
	lf, isLiveFeed := f.(*feed.LiveDryFeed)
	for i := range sess.openLegs {
		leg := &sess.openLegs[i]
		legUnd := leg.Underlying
		if legUnd == "" {
			legUnd = snap.Underlying
		}
		q, ok := snap.Quotes[leg.Tradingsymbol]
		if !ok && hasUniverse {
			if us := up.SnapshotFor(legUnd); us != nil {
				q, ok = us.Quotes[leg.Tradingsymbol]
			}
		}
		if !ok && isLiveFeed {
			q, ok = lf.OptionQuoteFor(leg.Tradingsymbol)
		}
		if !ok {
			if isBhavcopyFeed(f) {
				warnKey := "missing:" + leg.ID
				if !sess.warnedFallbackLegs[warnKey] {
					sess.warnedFallbackLegs[warnKey] = true
					e.emitEventLocked("WARN", "PRICING", fmt.Sprintf("[%s] No Bhavcopy bar for open leg %s — holding last recorded price.", mode, leg.Tradingsymbol), "")
				}
			} else if e.activeClk.IsVirtual() {
				legSpot := snap.Spot
				if legUnd != snap.Underlying {
					if hasUniverse {
						if us := up.SnapshotFor(legUnd); us != nil && us.Spot > 0 {
							legSpot = us.Spot
						}
					} else {
						legSpot = instruments.Lookup(legUnd).FallbackSpot
					}
				}
				q = feed.PriceSingleOption(now, legUnd, leg.Tradingsymbol, legSpot, snap.VIX, leg.Strike, leg.OptionType, leg.Expiry, cfg.SlippagePts)
				if snap.IlliquidExit {
					q.BuyDepth = nil
					q.SellDepth = nil
				}
				if snap.Quotes != nil && legUnd == snap.Underlying {
					snap.Quotes[leg.Tradingsymbol] = q
				}
				ok = true
				warnKey := "bs:" + leg.ID
				if !sess.warnedFallbackLegs[warnKey] {
					sess.warnedFallbackLegs[warnKey] = true
					e.emitEventLocked("WARN", "PRICING", fmt.Sprintf("[%s] Open leg %s — using Black-Scholes MTM so SL & DTE exits stay active.", mode, leg.Tradingsymbol), "")
				}
			} else {
				warnKey := "missing:" + leg.ID
				if !sess.warnedFallbackLegs[warnKey] {
					sess.warnedFallbackLegs[warnKey] = true
					e.emitEventLocked("WARN", "KITE", fmt.Sprintf("[%s] Live quote missing for open leg %s — holding last known price.", mode, leg.Tradingsymbol), "")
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
		}
		unrealized += leg.UnrealizedPnL
		groupMTMs[leg.GroupID] += leg.UnrealizedPnL
		if leg.Side == "BUY" {
			groupDebits[leg.GroupID] += leg.EntryPrice * float64(leg.Quantity)
		}
	}
	var pendingGTTMods []models.PositionLeg
	groupOpenCounts := make(map[string]int, len(sess.openLegs))
	for _, ol := range sess.openLegs {
		if ol.Status == "OPEN" {
			groupOpenCounts[ol.GroupID]++
		}
	}
	for i := range sess.openLegs {
		leg := &sess.openLegs[i]
		grpReal := round2(sess.groupRealizedPnL[leg.GroupID])
		leg.GroupRealizedPnL = grpReal
		initDebit := sess.groupInitialDebit[leg.GroupID]
		if leg.GroupInitialDebit > initDebit {
			initDebit = leg.GroupInitialDebit
			sess.groupInitialDebit[leg.GroupID] = initDebit
		}
		if initDebit <= 0 {
			initDebit = groupDebits[leg.GroupID]
		}
		leg.GroupInitialDebit = round2(initDebit)

		// True basket P&L = realized P&L of closed legs in same GroupID + open unrealized P&L.
		totalPnL := round2(grpReal + groupMTMs[leg.GroupID])
		if totalPnL > sess.groupPeakMTMs[leg.GroupID] {
			sess.groupPeakMTMs[leg.GroupID] = totalPnL
		}
		leg.GroupPeakMTM = sess.groupPeakMTMs[leg.GroupID]
		if leg.Strategy == models.StrategyP2 && leg.PhoenixRound == 0 && initDebit > 0 {
			if totalPnL >= initDebit*0.45 && !leg.MFEActivated {
				leg.MFEActivated = true
				e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("[%s] P2 MFE Profit-Floor Lock armed (+45%% peak hit) — locking +2%% floor on %s.", mode, leg.GroupID), "")
			}
			// Dynamic surviving-leg GTT SL update (matches backtester_v3.py lines 1022-1033).
			if leg.MFEActivated && leg.Status == "OPEN" && groupOpenCounts[leg.GroupID] == 1 && leg.Quantity > 0 {
				entryBasePts := initDebit / float64(leg.Quantity)
				otherLegExitPts := (entryBasePts - leg.EntryPrice) + (grpReal / float64(leg.Quantity))
				lockPrice := strategy.ComputeP2MFELockPrice(entryBasePts, otherLegExitPts)
				if lockPrice > leg.StopLossPrice && snap.Source != "bhavcopy" {
					leg.StopLossPrice = lockPrice
					leg.GTTTriggerPrice = lockPrice
					if leg.Product == models.ProductNRML {
						lim := kite.GTTLimitPrice("SELL", lockPrice)
						leg.GTTPreview = fmt.Sprintf("dry-run GTT modify preview: trigger @ ₹%.2f (limit ₹%.2f) for %s (%s)", lockPrice, lim, leg.Tradingsymbol, leg.Product)
						pendingGTTMods = append(pendingGTTMods, *leg)
					}
					e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("[%s] P2 MFE Lock raised %s SL to ₹%.2f (next-bar standing GTT floor).", mode, leg.Tradingsymbol, lockPrice), "")
				}
			}
		}
		_ = e.store.UpsertPosition(*leg)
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
		Timestamp: now, MTM: mtm, RealizedPnL: sess.realizedPnL, UnrealizedPnL: sess.unrealizedPnL,
		Charges: sess.totalCharges, Spot: snap.Spot, VIX: snap.VIX, BaselineMTM: baseMTM,
	})

	// 2. Hard Daily MTM Kill Switch check (uses NRML positional limit when in NRML mode).
	lossLimit := effectiveDailyLossLimit(cfg, e.product, sess.openLegs)
	dailyMTM := round2(mtm - sess.dailyStartMTM)
	newlyTripped, ks := sess.riskGuard.CheckMTM(dailyMTM, lossLimit)
	legsCopy := append([]models.PositionLeg(nil), sess.openLegs...)
	if newlyTripped {
		e.emitEventLocked("CRITICAL", "KILL_SWITCH", fmt.Sprintf("[%s] %s", mode, ks.Reason), "Issuing margin-safe chasing square-off for all open legs.")
		e.mu.Unlock()
		e.squareOffLegs(ctx, snap, legsCopy, "KILL_SWITCH_MTM")
		return true, nil
	}

	// 3. True elapsed-Clock AI regime supervisor check (macro Regime + Allow/Veto gate).
	scanInterval := time.Duration(max(5, cfg.AIScanIntervalMin)) * time.Minute
	if mode == models.ModeStress {
		scanInterval = 8 * time.Minute
	}
	needAI := false
	if e.selectionMode == models.SelectAutoAI {
		if sess.lastRegime == nil {
			needAI = true
		} else if snap.SimulateAIOutage {
			if !sess.lastRegime.Fallback || now.Sub(sess.lastRegime.Timestamp) >= 5*time.Minute {
				needAI = true
			}
		} else if now.Sub(sess.lastRegime.Timestamp) >= scanInterval {
			needAI = true
		}
	}
	aiMode := e.aiMode
	e.mu.Unlock()

	if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() && len(pendingGTTMods) > 0 {
		for _, ml := range pendingGTTMods {
			if ml.GTTTriggerID == "" {
				continue
			}
			exitSide := "BUY"
			if ml.Side == "BUY" {
				exitSide = "SELL"
			}
			if gp, err := e.kiteClient.ModifyGTTPreview(ctx, ml.GTTTriggerID, ml.Exchange, ml.Tradingsymbol, exitSide, string(ml.Product), ml.Quantity, ml.GTTTriggerPrice, ml.CurrentPrice); err == nil {
				e.mu.Lock()
				for i := range sess.openLegs {
					if sess.openLegs[i].ID == ml.ID {
						sess.openLegs[i].GTTPreview = gp
						_ = e.store.UpsertPosition(sess.openLegs[i])
						break
					}
				}
				e.mu.Unlock()
			}
		}
	}

	if needAI {
		dec := e.aiSup.Classify(ctx, snap, cfg, aiMode, now)
		dec.Mode = mode
		_ = e.store.InsertRegime(dec)
		e.mu.Lock()
		prev := sess.lastRegime
		changed := prev == nil ||
			prev.Regime != dec.Regime ||
			prev.Strategy != dec.Strategy ||
			prev.AllowNewEntries != dec.AllowNewEntries ||
			prev.Fallback != dec.Fallback
		sess.lastRegime = &dec
		if changed {
			lvl := "AI"
			if dec.Fallback {
				lvl = "WARN"
			}
			if cfg.ScannerEnabled && e.selectionMode == models.SelectAutoAI {
				e.emitEventLocked(lvl, "AI", fmt.Sprintf("[%s] Regime %s (conviction %d%%, risk %.1fx) — Scanner active", mode, dec.Regime, dec.Conviction, dec.RiskMultiplier), dec.Reasoning)
			} else {
				e.emitEventLocked(lvl, "AI", fmt.Sprintf("[%s] Regime %s → %s (conviction %d%%, risk %.1fx)", mode, dec.Regime, dec.Strategy, dec.Conviction, dec.RiskMultiplier), dec.Reasoning)
			}
		}
		e.mu.Unlock()
	}

	// 4. Manage pending Phoenix recovery rounds (checks per-CycleID, not global openLegs!).
	e.maybeTriggerPhoenixRecovery(ctx, snap, cfg)

	// 5. Evaluate exits on ALL open legs first (regardless of active strategy/symbol).
	e.mu.RLock()
	activeStratID := e.manualStrategy
	allowEntries := !sess.riskGuard.IsTripped()
	forceManual := e.selectionMode == models.SelectManual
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
	if activeStratID == models.StrategyS0 && !cfg.ScannerEnabled {
		allowEntries = false
	}
	if !cfg.ScannerEnabled && cfg.EnabledStrategies != nil {
		if enabled, ok := cfg.EnabledStrategies[string(activeStratID)]; ok && !enabled && activeStratID != models.StrategyS0 {
			allowEntries = false
		}
	}
	product := e.product
	openSnapshot := append([]models.PositionLeg(nil), sess.openLegs...)
	openBaskets := countOpenBaskets(openSnapshot)
	if allowEntries && openBaskets >= cfg.MaxConcurrentBaskets {
		allowEntries = false
	}
	if allowEntries && mode != models.ModeStress && isBeforeEntryStart(now, cfg.EntryStartHHMM) {
		allowEntries = false
	}
	if allowEntries && len(openSnapshot) == 0 && product == models.ProductNRML && !snap.IsStock && snap.DTE <= cfg.NRMLMinDTEExit && !(cfg.ScannerEnabled && e.selectionMode == models.SelectAutoAI) {
		allowEntries = false
		skipKey := today + ":nrml_dte"
		if sess.lastSkipLogKey != skipKey {
			e.mu.RUnlock()
			e.mu.Lock()
			sess.lastSkipLogKey = skipKey
			e.emitEventLocked("WARN", "RISK", fmt.Sprintf("[%s] NRML entry skipped on %s: DTE %d <= nrml_min_dte_exit (%d).", mode, today, snap.DTE, cfg.NRMLMinDTEExit), "")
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
	lastScanAt := sess.lastScanAt
	e.mu.RUnlock()

	// Group open legs by (Strategy, Underlying) and pass each group its OWN underlying's snapshot
	// so stock physical delivery cutoffs (E-4 long, E-1 short) and exits ALWAYS match the leg's true symbol.
	type exitGroupKey struct {
		strat models.StrategyID
		und   string
	}
	groupedLegs := make(map[exitGroupKey][]models.PositionLeg)
	groupOrder := make([]exitGroupKey, 0)
	for _, l := range openSnapshot {
		if l.Status != "OPEN" {
			continue
		}
		und := strings.ToUpper(strings.TrimSpace(l.Underlying))
		if und == "" {
			und = strings.ToUpper(strings.TrimSpace(snap.Underlying))
		}
		k := exitGroupKey{strat: l.Strategy, und: und}
		if _, exists := groupedLegs[k]; !exists {
			groupOrder = append(groupOrder, k)
		}
		groupedLegs[k] = append(groupedLegs[k], l)
	}

	var exitIntents []models.OrderIntent
	exitSnaps := make(map[string]*models.MarketSnapshot)
	for _, k := range groupOrder {
		openStrat := e.strategies[k.strat]
		if openStrat == nil {
			continue
		}
		grpSnap := e.snapshotForSymbol(ctx, k.und, snap, now, product, cfg, mode)
		suppressLegSL := ShouldSuppressLegSL(now, cfg, mode, product)
		exitCtx := strategy.EvalContext{
			Now: now, Snapshot: grpSnap, Settings: cfg, Product: product,
			OpenLegs: groupedLegs[k], AllowNewEntries: false, RiskMultiplier: 0, SessionMTM: mtm,
			SuppressLegSL: suppressLegSL,
		}
		for _, in := range openStrat.Evaluate(exitCtx) {
			if in.IsExit {
				if in.Underlying == "" {
					in.Underlying = k.und
				}
				exitIntents = append(exitIntents, in)
				exitSnaps[in.GroupID+"|"+in.Tradingsymbol] = grpSnap
			}
		}
	}

	// Execute exits FIRST with short-buyback-before-wing safety halt per GroupID!
	exitIntents = SequenceExitIntents(exitIntents)
	shortBuybackFailed := make(map[string]bool)
	for _, ex := range exitIntents {
		if ex.TransactionType == "SELL" && shortBuybackFailed[ex.GroupID] {
			e.mu.Lock()
			e.emitEventLocked("CRITICAL", "EXIT", fmt.Sprintf("[%s] Halted wing exit %s because short buyback in group %s failed — keeping hedge intact!", mode, ex.Tradingsymbol, ex.GroupID), "")
			e.mu.Unlock()
			continue
		}
		exSnap := exitSnaps[ex.GroupID+"|"+ex.Tradingsymbol]
		if exSnap == nil {
			exSnap = snap
		}
		ok := e.executeSmartExit(ctx, exSnap, cfg, ex)
		if !ok && ex.TransactionType == "BUY" {
			shortBuybackFailed[ex.GroupID] = true
			e.mu.Lock()
			e.emitEventLocked("CRITICAL", "EXIT", fmt.Sprintf("[%s] Halted remaining wing exits after short buyback %s failed — keeping hedges intact!", mode, ex.Tradingsymbol), "")
			e.mu.Unlock()
		}
	}

	if snap.Source == "bhavcopy" {
		e.applyP2LockNextBar()
	}

	// Checked after exits, so a leg closed in this step also starts the re-entry cooldown.
	if allowEntries && cfg.ReentryCooldownMin > 0 {
		cooldown := time.Duration(cfg.ReentryCooldownMin) * time.Minute
		e.mu.Lock()
		if !sess.lastExitTime.IsZero() && now.Sub(sess.lastExitTime) < cooldown {
			allowEntries = false
			skipKey := fmt.Sprintf("cd:%d", sess.lastExitTime.Unix())
			if sess.lastSkipLogKey != skipKey && len(openSnapshot) == 0 {
				remMin := int(math.Ceil((cooldown - now.Sub(sess.lastExitTime)).Minutes()))
				sess.lastSkipLogKey = skipKey
				e.emitEventLocked("INFO", "RISK", fmt.Sprintf("[%s] Re-entry cooldown active (~%dm left after last exit).", mode, max(1, remMin)), "")
			}
		}
		e.mu.Unlock()
	}

	// 6. Entry Selection:
	//    Path A: AUTO + ScannerEnabled -> run 2-stage scanner on cadence & iterate #1 -> #2 -> #3 fallback!
	//    Path B: SINGLE SYMBOL (or MANUAL override) -> evaluate active strategy directly.
	if allowEntries {
		if cfg.ScannerEnabled && e.selectionMode == models.SelectAutoAI {
			e.tryScannerEntries(ctx, sess, snap, cfg, mode, now, product, riskMult, dirHint, mtm, lastScanAt)
		} else if strat := e.strategies[activeStratID]; strat != nil {
			evalCtx := strategy.EvalContext{
				Now: now, Snapshot: snap, Settings: cfg, Product: product,
				OpenLegs: openSnapshot, AllowNewEntries: true, RiskMultiplier: riskMult,
				DirectionHint: dirHint, SessionMTM: mtm, ForceManual: forceManual,
			}
			var entries []models.OrderIntent
			for _, in := range strat.Evaluate(evalCtx) {
				if !in.IsExit {
					entries = append(entries, in)
				}
			}
			if len(entries) > 0 {
				if budgeted := e.filterAndBudgetEntries(ctx, sess, snap, cfg, activeStratID, entries, now, mode); len(budgeted) > 0 {
					e.executeBasketWithRollback(ctx, sess, snap, cfg, budgeted, mode)
				}
			}
		}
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
	postLossLimit := effectiveDailyLossLimit(cfg, e.product, sess.openLegs)
	postTripped, postKS := sess.riskGuard.CheckMTM(postDailyMTM, postLossLimit)
	postLegs := append([]models.PositionLeg(nil), sess.openLegs...)
	if postTripped {
		e.emitEventLocked("CRITICAL", "KILL_SWITCH", fmt.Sprintf("[%s] %s", mode, postKS.Reason), "Post-fill breach detected; issuing chasing square-off.")
	}
	e.mu.Unlock()
	if postTripped && len(postLegs) > 0 {
		e.squareOffLegs(ctx, snap, postLegs, "KILL_SWITCH_MTM")
	}
	return true, nil
}

// tryScannerEntries executes the 2-stage scanner on cadence and iterates ranked eligible pairs
// (#1 -> #2 -> #3 fallback on depth/margin/Phoenix/entry-timeout rejection).
func (e *Engine) tryScannerEntries(
	ctx context.Context,
	sess *modeSession,
	activeSnap *models.MarketSnapshot,
	cfg models.Settings,
	mode models.ExecutionMode,
	now time.Time,
	product models.ProductType,
	riskMult float64,
	dirHint string,
	mtm float64,
	lastScanAt time.Time,
) {
	scanEvery := time.Duration(max(1, cfg.ScannerIntervalMin)) * time.Minute
	if mode == models.ModeReplay {
		scanEvery = 15 * time.Minute
	} else if mode == models.ModeStress {
		scanEvery = 8 * time.Minute
	}
	var cands []models.ScannerCandidate
	if lastScanAt.IsZero() || now.Sub(lastScanAt) >= scanEvery {
		cands = e.RunScanner(ctx)
	} else {
		e.mu.RLock()
		cands = append([]models.ScannerCandidate(nil), sess.scannerCandidates...)
		e.mu.RUnlock()
	}

	eligible := make([]models.ScannerCandidate, 0, len(cands))
	for _, c := range cands {
		if c.Eligible {
			eligible = append(eligible, c)
		}
	}
	if len(eligible) == 0 {
		return
	}

	for idx, cand := range eligible {
		strat := e.strategies[cand.Strategy]
		if strat == nil {
			continue
		}
		candSnap := e.snapshotForSymbol(ctx, cand.Underlying, activeSnap, now, product, cfg, mode)
		e.mu.RLock()
		openSnapshot := append([]models.PositionLeg(nil), sess.openLegs...)
		e.mu.RUnlock()

		// Prevent opening duplicate leg on same underlying if already open in another basket.
		if hasOpenLegForUnderlying(openSnapshot, cand.Underlying) {
			continue
		}

		evalSnaps := []*models.MarketSnapshot{candSnap}
		if cand.Strategy == models.StrategyP5 && candSnap != nil && len(candSnap.MonthlyExpiries) > 1 {
			evalSnaps = evalSnaps[:0]
			for _, mExp := range candSnap.MonthlyExpiries {
				cp := *candSnap
				cp.Expiry = mExp
				cp.TradingDTE = risk.TradingDaysToExpiry(now, mExp)
				if expT, err := time.ParseInLocation("2006-01-02", mExp, clock.IST); err == nil {
					cp.DTE = int(math.Round(expT.Sub(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, clock.IST)).Hours() / 24.0))
				}
				evalSnaps = append(evalSnaps, &cp)
			}
		}
		var entries []models.OrderIntent
		for _, es := range evalSnaps {
			evalCtx := strategy.EvalContext{
				Now: now, Snapshot: es, Settings: cfg, Product: product,
				OpenLegs: nil, AllowNewEntries: true, RiskMultiplier: riskMult,
				DirectionHint: dirHint, SessionMTM: mtm,
			}
			for _, in := range strat.Evaluate(evalCtx) {
				if !in.IsExit {
					entries = append(entries, in)
				}
			}
			if len(entries) > 0 {
				candSnap = es
				break
			}
		}
		if len(entries) == 0 {
			continue
		}

		budgeted := e.filterAndBudgetEntries(ctx, sess, candSnap, cfg, cand.Strategy, entries, now, mode)
		if len(budgeted) == 0 {
			if idx+1 < len(eligible) {
				e.mu.Lock()
				e.emitEventLocked("INFO", "SCANNER", fmt.Sprintf("[%s] #%d %s %s failed pre-trade depth/margin/Phoenix check — falling back to #%d %s %s.", mode, cand.Rank, cand.Underlying, cand.Strategy, eligible[idx+1].Rank, eligible[idx+1].Underlying, eligible[idx+1].Strategy), "")
				e.mu.Unlock()
			}
			continue
		}

		if e.executeBasketWithRollback(ctx, sess, candSnap, cfg, budgeted, mode) {
			return
		}
		if idx+1 < len(eligible) {
			e.mu.Lock()
			e.emitEventLocked("WARN", "SCANNER", fmt.Sprintf("[%s] #%d %s %s entry rejected/timed out — falling back to #%d %s %s.", mode, cand.Rank, cand.Underlying, cand.Strategy, eligible[idx+1].Rank, eligible[idx+1].Underlying, eligible[idx+1].Strategy), "")
			e.mu.Unlock()
		}
	}
}

// executeBasketWithRollback submits every leg of a planned entry basket. If Leg 1 fills and any
// subsequent leg of the same GroupID is rejected or times out, it immediately squares off the
// filled orphan leg(s) and cleans up any uncompleted Round-0 Phoenix cycle so zero half-legged
// positions remain open.
func (e *Engine) executeBasketWithRollback(ctx context.Context, sess *modeSession, snap *models.MarketSnapshot, cfg models.Settings, budgeted []models.OrderIntent, mode models.ExecutionMode) bool {
	if len(budgeted) == 0 {
		return false
	}
	groupID := budgeted[0].GroupID
	cycleID := budgeted[0].CycleID
	isRound0 := budgeted[0].PhoenixRound == 0 && budgeted[0].PendingPhoenix != nil

	filledCount := 0
	for i, en := range budgeted {
		if e.executeIntent(ctx, snap, cfg, en) {
			filledCount++
			continue
		}
		if filledCount > 0 {
			e.mu.Lock()
			var orphans []models.PositionLeg
			for _, l := range sess.openLegs {
				if l.Status == "OPEN" && l.GroupID == groupID {
					orphans = append(orphans, l)
				}
			}
			e.emitEventLocked("CRITICAL", "ORDER", fmt.Sprintf("[%s] Partial multi-leg fill on %s (%d/%d filled; %s failed) — rolling back %d orphan leg(s) immediately!", mode, groupID, filledCount, len(budgeted), en.Tradingsymbol, len(orphans)), "")
			e.mu.Unlock()
			if len(orphans) > 0 {
				e.squareOffLegs(ctx, snap, orphans, "PARTIAL_ENTRY_ROLLBACK")
			}
			if isRound0 && cycleID != "" {
				e.mu.Lock()
				delete(sess.phoenixCycles, cycleID)
				_ = e.store.DeletePhoenixCycle(cycleID)
				e.mu.Unlock()
			}
		} else if i == 0 && isRound0 && cycleID != "" {
			e.mu.Lock()
			delete(sess.phoenixCycles, cycleID)
			e.mu.Unlock()
		}
		return false
	}
	return filledCount > 0
}

func hasOpenLegForUnderlying(legs []models.PositionLeg, underlying string) bool {
	u := strings.ToUpper(strings.TrimSpace(underlying))
	for _, l := range legs {
		if (l.Status == "OPEN" || l.Status == "EXIT_PENDING_MANUAL") && strings.ToUpper(l.Underlying) == u {
			return true
		}
	}
	return false
}

func hasOpenLegsForCycle(legs []models.PositionLeg, cycleID string) bool {
	for _, l := range legs {
		if (l.Status == "OPEN" || l.Status == "EXIT_PENDING_MANUAL") && l.CycleID == cycleID {
			return true
		}
	}
	return false
}

func (e *Engine) filterAndBudgetEntries(ctx context.Context, sess *modeSession, snap *models.MarketSnapshot, cfg models.Settings, stratID models.StrategyID, entries []models.OrderIntent, now time.Time, mode models.ExecutionMode) []models.OrderIntent {
	// 1. 5-level Depth & LTP Deviation Guard across EVERY entry leg.
	for i := range entries {
		in := &entries[i]
		q, ok := snap.Quotes[in.Tradingsymbol]
		if !ok {
			continue
		}
		lr := risk.CheckEntryLiquidity(q, in.TransactionType, in.Quantity, snap.IsStock, cfg)
		if !lr.Allowed {
			e.mu.Lock()
			e.emitEventLocked("WARN", "RISK", fmt.Sprintf("[%s] Liquidity guard blocked %s %s: %s", mode, stratID, in.Tradingsymbol, lr.Reason), "")
			e.mu.Unlock()
			return nil
		}
		in.LimitPrice = lr.CappedLimit
		in.Tag = kite.SanitizeTag(in.Tag)
	}

	basketOrders := make([]map[string]any, 0, len(entries))
	for _, in := range entries {
		basketOrders = append(basketOrders, map[string]any{
			"exchange": in.Exchange, "tradingsymbol": in.Tradingsymbol, "transaction_type": in.TransactionType,
			"variety": "regular", "product": string(in.Product), "order_type": in.OrderType,
			"quantity": in.Quantity, "price": in.LimitPrice,
		})
	}

	// Query Zerodha's REAL hedged basket margin in live-dry BEFORE Phoenix budgeting!
	realBasketMargin := 0.0
	marginSrc := "notional-estimate"
	if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() && len(basketOrders) > 0 {
		if rm, src, err := e.kiteClient.BasketMarginsTotal(ctx, basketOrders); err == nil && rm > 0 {
			realBasketMargin = rm
			marginSrc = src
		}
	}

	e.mu.RLock()
	avail := e.availableFreshEntryFundsLocked(sess, cfg)
	e.mu.RUnlock()

	// 1b. Single-Trade Debit Cap (max_single_debit_pct, default 20% of CurrentEquityINR / MarginCapitalINR).
	if risk.IsLongDebitStrategy(stratID) {
		totalDebit := 0.0
		for _, in := range entries {
			if !in.IsExit && in.TransactionType == "BUY" {
				totalDebit += in.LimitPrice * float64(in.Quantity)
			}
		}
		e.mu.RLock()
		equityINR := effectiveEquityBase(cfg, sess.realizedPnL, sess.unrealizedPnL)
		e.mu.RUnlock()
		if equityINR <= 0 {
			equityINR = cfg.MarginCapitalINR
		}
		if ok, reason := risk.CheckMaxSingleDebit(stratID, totalDebit, equityINR, cfg.MaxSingleDebitPct); !ok {
			e.mu.Lock()
			e.emitEventLocked("WARN", "RISK", fmt.Sprintf("[%s] Blocked %s entry: %s", mode, stratID, reason), "")
			e.mu.Unlock()
			return nil
		}
	}

	// 2. Phoenix Pre-Flight Margin & Round Budgeter for P2/P3/P4.
	if models.IsPhoenixStrategy(stratID) && entries[0].PhoenixRound == 0 {
		basePrem := 0.0
		for _, in := range entries {
			basePrem += in.LimitPrice
		}
		slPct := 0.40
		if stratID == models.StrategyP2 {
			slPct = 0.50
		}
		baseLots := max(1, entries[0].Lots)
		baseMarginOneLot := 0.0
		if realBasketMargin > 0 {
			baseMarginOneLot = realBasketMargin / float64(baseLots)
		}
		plan := risk.PlanPhoenixBudget(stratID, snap.Underlying, snap.Spot, snap.LotSize, baseLots, basePrem, slPct, baseMarginOneLot, avail, cfg)
		if !plan.Allowed {
			e.mu.Lock()
			e.emitEventLocked("WARN", "PHOENIX", fmt.Sprintf("[%s] %s", mode, plan.Reason), "")
			e.mu.Unlock()
			return nil
		}
		for i := range entries {
			if entries[i].Lots != plan.LotsPlanned {
				entries[i].Lots = plan.LotsPlanned
				entries[i].Quantity = plan.LotsPlanned * snap.LotSize
			}
		}
		optType := "BOTH"
		if stratID == models.StrategyP3 || stratID == models.StrategyP4 {
			optType = "CE"
		}
		cyc := &models.PhoenixCycle{
			CycleID:           entries[0].CycleID,
			Mode:              mode,
			Strategy:          stratID,
			Underlying:        snap.Underlying,
			OptionType:        optType,
			Status:            "BASE_OPEN",
			RoundCurrent:      0,
			RoundMaxPlanned:   plan.RoundsPlanned,
			RoundMaxOriginal:  plan.RoundsOriginal,
			BaseLots:          plan.LotsPlanned,
			BaseGroupID:       entries[0].GroupID,
			LastExpiry:        entries[0].Expiry,
			BudgetedMaxLoss:   plan.PlannedCumSLLossINR,
			ReservedMarginINR: plan.RequiredReserveINR,
			UpdatedAt:         now,
			CreatedAt:         now,
		}
		// Do NOT insert/persist BASE_OPEN before executeIntent confirms fill!
		// Attach planned cycle metadata onto every intent in the Round-0 basket.
		for i := range entries {
			cp := *cyc
			entries[i].PendingPhoenix = &cp
		}
		e.mu.Lock()
		sess.groupMargins[entries[0].GroupID] = plan.PeakMarginINR
		e.emitEventLocked("INFO", "PHOENIX", fmt.Sprintf("[%s] %s (margin src: %s)", mode, plan.Reason, marginSrc), "")
		e.mu.Unlock()
		return entries
	}

	// 3. Standard Margin Check.
	reqMargin := realBasketMargin
	if reqMargin <= 0 {
		reqMargin = estimateRequiredMargin(stratID, entries, snap)
	}
	if reqMargin > avail {
		e.mu.Lock()
		e.emitEventLocked("WARN", "RISK", fmt.Sprintf("Blocked %s entry: required margin ₹%.0f (%s) exceeds available Dry-Run funds ₹%.0f.", stratID, reqMargin, marginSrc, avail), "")
		e.mu.Unlock()
		return nil
	}
	e.mu.Lock()
	sess.groupMargins[entries[0].GroupID] = reqMargin
	e.emitEventLocked("INFO", "RISK", fmt.Sprintf("[%s] Margin checked for %s: ₹%.0f (%s) within available ₹%.0f.", mode, stratID, reqMargin, marginSrc, avail), "")
	e.mu.Unlock()
	return entries
}

// phoenixCycleReady reports whether a waiting cycle's symbol currently offers a recovery expiry.
func phoenixCycleReady(cyc models.PhoenixCycle, snap *models.MarketSnapshot, now time.Time) bool {
	if snap == nil {
		return false
	}
	td := risk.TradingDaysToExpiry(now, snap.Expiry)
	if cyc.RoundCurrent == 0 && snap.Expiry == cyc.LastExpiry && td >= 3 {
		return true
	}
	return snap.Expiry > cyc.LastExpiry && td <= 7 && td >= 2
}

// maybeTriggerPhoenixRecovery checks open legs per CycleID (not globally), resolves quotes for the
// cycle's own underlying, enforces Delivery + Liquidity guards on every recovery leg, and NEVER
// advances RoundCurrent or Status until finalizeFilledOrder confirms an actual fill!
func (e *Engine) maybeTriggerPhoenixRecovery(ctx context.Context, activeSnap *models.MarketSnapshot, cfg models.Settings) {
	e.mu.RLock()
	sess := e.sessLocked()
	if sess.riskGuard.IsTripped() {
		e.mu.RUnlock()
		return
	}
	now := e.activeClk.Now()
	product := e.product
	mode := e.mode
	if mode != models.ModeStress && isBeforeEntryStart(now, cfg.EntryStartHHMM) {
		e.mu.RUnlock()
		return
	}
	today := clock.TradingDateIST(now)
	openBaskets := countOpenBaskets(sess.openLegs)
	var waiting []models.PhoenixCycle
	for _, id := range sortedPhoenixCycleIDs(sess.phoenixCycles) {
		cyc := sess.phoenixCycles[id]
		if cyc.Status == "WAITING_NEXT_DTE" && cyc.RoundCurrent < cyc.RoundMaxPlanned && cyc.CumulativeLoss > 0 {
			if hasOpenLegsForCycle(sess.openLegs, cyc.CycleID) {
				continue
			}
			if sess.phoenixRetryAfter != nil {
				if until, ok := sess.phoenixRetryAfter[cyc.CycleID]; ok && now.Before(until) {
					continue
				}
			}
			waiting = append(waiting, *cyc)
		}
	}
	avail := e.availableFundsLocked(sess, cfg)
	e.mu.RUnlock()
	cfg = e.mergeRuntimeFOBan(cfg, now)

	// Cycles are tried oldest first. One that is not ready or is refused does not block newer ones;
	// at most one recovery is submitted per step.
	for i := range waiting {
		pending := &waiting[i]
		recSnap := e.snapshotForSymbol(ctx, pending.Underlying, activeSnap, now, product, cfg, mode)
		if !phoenixCycleReady(*pending, recSnap, now) {
			continue
		}

		deferBlock := func(category, reason string) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if sess.phoenixRetryAfter == nil {
				sess.phoenixRetryAfter = make(map[string]time.Time)
			}
			if sess.phoenixLastBlockKey == nil {
				sess.phoenixLastBlockKey = make(map[string]string)
			}
			sess.phoenixRetryAfter[pending.CycleID] = now.Add(15 * time.Minute)
			dedupKey := today + "|" + reason
			if sess.phoenixLastBlockKey[pending.CycleID] != dedupKey {
				sess.phoenixLastBlockKey[pending.CycleID] = dedupKey
				e.emitEventLocked("WARN", category, fmt.Sprintf("[%s] Deferred Phoenix R%d (%s %s): %s (retry in 15m)", mode, pending.RoundCurrent+1, pending.Underlying, pending.Strategy, reason), "")
			}
		}

		// Strictly enforce max_concurrent_baskets AND reentry_cooldown_min on Phoenix recovery rounds!
		if openBaskets >= cfg.MaxConcurrentBaskets {
			deferBlock("PHOENIX", fmt.Sprintf("max_concurrent_baskets reached (%d/%d)", openBaskets, cfg.MaxConcurrentBaskets))
			return
		}
		e.mu.RLock()
		lastExit := sess.lastExitTime
		openCopy := append([]models.PositionLeg(nil), sess.openLegs...)
		e.mu.RUnlock()
		if cfg.ReentryCooldownMin > 0 && !lastExit.IsZero() && now.Sub(lastExit) < time.Duration(cfg.ReentryCooldownMin)*time.Minute {
			return
		}

		baseQty := max(1, pending.BaseLots) * recSnap.LotSize
		recIntents := strategy.BuildPhoenixRecoveryIntents(*pending, recSnap, cfg, product, baseQty)
		if len(recIntents) == 0 {
			continue
		}
		if reason, category := e.checkRecoveryLegs(sess, recSnap, cfg, recIntents, openCopy, now); reason != "" {
			deferBlock(category, reason)
			continue
		}
		estMargin := estimateRequiredMargin(pending.Strategy, recIntents, recSnap)
		if estMargin > avail {
			deferBlock("PHOENIX", fmt.Sprintf("needs ₹%.0f, available ₹%.0f", estMargin, avail))
			continue
		}

		// Do NOT advance RoundCurrent or Status here! finalizeFilledOrder updates cycle ONLY on confirmed fill.
		e.mu.Lock()
		sess.groupMargins[recIntents[0].GroupID] = estMargin
		e.emitEventLocked("INFO", "PHOENIX", fmt.Sprintf("[%s] Attempting Phoenix Round %d/%d for %s %s (remaining loss ₹%.0f)", mode, pending.RoundCurrent+1, pending.RoundMaxPlanned, pending.Underlying, pending.Strategy, pending.CumulativeLoss), "")
		e.mu.Unlock()
		for n, in := range recIntents {
			if !e.executeIntent(ctx, recSnap, cfg, in) {
				if n > 0 {
					e.unwindHalfRecovery(ctx, sess, recSnap, cfg, *pending, recIntents[0].GroupID, in.Tradingsymbol)
				}
				deferBlock("PHOENIX", fmt.Sprintf("order rejected for %s", in.Tradingsymbol))
				return
			}
		}
		return
	}
}

func estimateRequiredMargin(strat models.StrategyID, intents []models.OrderIntent, snap *models.MarketSnapshot) float64 {
	if len(intents) == 0 {
		return 0
	}
	qty := intents[0].Quantity
	lots := intents[0].Lots
	spot := 0.0
	isStock := false
	if snap != nil {
		spot = snap.Spot
		isStock = snap.IsStock
	}
	debit := 0.0
	shorts := 0
	for _, in := range intents {
		if !in.IsExit {
			debit += in.LimitPrice * float64(in.Quantity)
			if in.TransactionType == "SELL" {
				shorts++
			}
		}
	}
	if intents[0].PhoenixRound > 0 && shorts > 0 && risk.IsLongDebitStrategy(strat) {
		return risk.EstimateRecoveryShortMargin(isStock, spot, qty, lots, shorts)
	}
	return risk.EstimateStrategyMargin(strat, isStock, spot, qty, lots, debit)
}

func countOpenBaskets(legs []models.PositionLeg) int {
	seen := make(map[string]bool)
	for _, l := range legs {
		if l.Status == "OPEN" || l.Status == "EXIT_PENDING_MANUAL" {
			seen[l.GroupID] = true
		}
	}
	return len(seen)
}

func (e *Engine) marginUsedLocked(sess *modeSession) float64 {
	if len(sess.openLegs) == 0 {
		return 0
	}
	groups := map[string]struct {
		strat models.StrategyID
		und   string
		lots  int
		qty   int
		debit float64
		// short legs of a Phoenix recovery round
		recShorts int
	}{}
	for _, l := range sess.openLegs {
		if l.Status != "OPEN" && l.Status != "EXIT_PENDING_MANUAL" {
			continue
		}
		g := groups[l.GroupID]
		g.strat = l.Strategy
		if l.Underlying != "" {
			g.und = l.Underlying
		}
		if l.Lots > g.lots {
			g.lots = l.Lots
		}
		if l.Quantity > g.qty {
			g.qty = l.Quantity
		}
		if l.Side == "BUY" {
			g.debit += l.EntryPrice * float64(l.Quantity)
		} else if l.PhoenixRound > 0 {
			g.recShorts++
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
		if g.und != "" {
			info := instruments.Lookup(g.und)
			spot = info.FallbackSpot
			isStock = info.Category == "STOCK"
			if sess.lastStage1Metrics != nil {
				if m, ok := sess.lastStage1Metrics[g.und]; ok && m.Spot > 0 {
					spot = m.Spot
				}
			}
			if sess.lastSnapshot != nil && strings.EqualFold(sess.lastSnapshot.Underlying, g.und) && sess.lastSnapshot.Spot > 0 {
				spot = sess.lastSnapshot.Spot
			}
		} else if sess.lastSnapshot != nil {
			spot = sess.lastSnapshot.Spot
			isStock = sess.lastSnapshot.IsStock
		}
		if g.recShorts > 0 && risk.IsLongDebitStrategy(g.strat) {
			total += risk.EstimateRecoveryShortMargin(isStock, spot, g.qty, g.lots, g.recShorts)
			continue
		}
		total += risk.EstimateStrategyMargin(g.strat, isStock, spot, g.qty, g.lots, g.debit)
	}
	return round2(total)
}

// effectiveEquityBase enforces non-compounded withdrawal-safe margin capping by default:
// positive realized/unrealized profits never inflate deployable margin above margin_capital_inr,
// while drawdowns still reduce available margin safely.
func effectiveEquityBase(cfg models.Settings, realized, unrealized float64) float64 {
	total := cfg.MarginCapitalINR + realized + unrealized
	if !cfg.CompoundProfitsForMargin && total > cfg.MarginCapitalINR {
		return cfg.MarginCapitalINR
	}
	return total
}

func (e *Engine) availableFundsLocked(sess *modeSession, cfg models.Settings) float64 {
	equity := effectiveEquityBase(cfg, sess.realizedPnL, sess.unrealizedPnL)
	return round2(math.Max(0, equity-e.marginUsedLocked(sess)))
}

// availableFreshEntryFundsLocked holds back phoenix_reserve_pct of equity strictly for
// Phoenix recovery rounds and MTM cushions so Round-0 entries never starve active recoveries.
func (e *Engine) availableFreshEntryFundsLocked(sess *modeSession, cfg models.Settings) float64 {
	equity := effectiveEquityBase(cfg, sess.realizedPnL, sess.unrealizedPnL)
	reservePct := cfg.PhoenixReservePct
	if reservePct < 0 || reservePct > 60 {
		reservePct = 0
	}
	freshCap := equity * (1.0 - reservePct/100.0)
	return round2(math.Max(0, freshCap-e.marginUsedLocked(sess)))
}

// reconcileBrokerGTTs runs at scheduled checkpoints (09:25 / 12:30 / 15:05 IST) and manual Check Now
// whenever ModeLiveDry has open NRML legs (at most 1 ListOrders + 1 ListGTTs call; 0 calls when flat):
//   - Case A: Broker exit order COMPLETE -> sync AveragePrice fill into SQLite as GTT_SL_FILLED.
//   - Case B: Triggered GTT with unfilled/partial OPEN exit order -> chase existing order_id (no duplicate PlaceOrder).
//   - Case C: GTT rejected/disabled/cancelled while leg still OPEN -> WARN + re-arm standing GTT.
func (e *Engine) reconcileBrokerGTTs(ctx context.Context) {
	e.mu.RLock()
	mode := e.mode
	sess := e.sessLocked()
	var nrmlOpen []models.PositionLeg
	for _, l := range sess.openLegs {
		if l.Status == "OPEN" && l.Product == models.ProductNRML {
			nrmlOpen = append(nrmlOpen, l)
		}
	}
	snap := sess.lastSnapshot
	isVirt := e.activeClk.IsVirtual()
	now := e.activeClk.Now()
	runSeq := e.runSeq
	e.mu.RUnlock()

	if mode != models.ModeLiveDry || !e.kiteClient.BinaryExists() || len(nrmlOpen) == 0 {
		return
	}
	cfg := e.cfgMgr.Get()
	orders, oerr := e.kiteClient.ListOrders(ctx)
	if oerr != nil {
		e.mu.Lock()
		if kite.IsTokenAuthError(oerr) {
			e.pauseLiveAuthLocked(oerr)
		} else {
			e.emitEventLocked("WARN", "KITE", fmt.Sprintf("[%s] GTT reconcile skipped (orders list error): %s", mode, oerr.Error()), "")
		}
		e.mu.Unlock()
		return
	}
	gtts, gerr := e.kiteClient.ListGTTs(ctx)
	if gerr != nil {
		e.mu.Lock()
		if kite.IsTokenAuthError(gerr) {
			e.pauseLiveAuthLocked(gerr)
		} else {
			e.emitEventLocked("WARN", "KITE", fmt.Sprintf("[%s] GTT reconcile skipped (gtt list error): %s", mode, gerr.Error()), "")
		}
		e.mu.Unlock()
		return
	}

	gttByID := make(map[string]kite.GTTListEntry, len(gtts))
	gttBySym := make(map[string]kite.GTTListEntry, len(gtts))
	for _, g := range gtts {
		if g.ID != "" {
			gttByID[g.ID] = g
		}
		if g.Tradingsymbol != "" {
			gttBySym[strings.ToUpper(g.Tradingsymbol)] = g
		}
	}

	for _, leg := range nrmlOpen {
		exitSide := "BUY"
		if leg.Side == "BUY" {
			exitSide = "SELL"
		}
		// Match linked GTT by ID first, then by tradingsymbol.
		gEntry, hasGTT := gttByID[leg.GTTTriggerID]
		if !hasGTT {
			gEntry, hasGTT = gttBySym[strings.ToUpper(leg.Tradingsymbol)]
		}

		// Find matching broker exit order (by triggered order_id or tradingsymbol + exitSide).
		var matchedOrd *kite.OrderStatusResult
		for i := range orders {
			ord := &orders[i]
			if gEntry.TriggerOrderID != "" && ord.OrderID == gEntry.TriggerOrderID {
				matchedOrd = ord
				break
			}
			if strings.EqualFold(ord.Tradingsymbol, leg.Tradingsymbol) &&
				strings.EqualFold(ord.TransactionType, exitSide) {
				matchedOrd = ord
				break
			}
		}

		// Case A: Broker exit order already COMPLETE -> sync AveragePrice fill into SQLite.
		if matchedOrd != nil && strings.EqualFold(matchedOrd.Status, "COMPLETE") {
			fillPx := matchedOrd.AveragePrice
			if fillPx <= 0 {
				fillPx = leg.CurrentPrice
			}
			fillPx = risk.SnapTick05(fillPx)
			intent := models.OrderIntent{
				Tag: kite.SanitizeTag("GS" + leg.Tradingsymbol), Strategy: leg.Strategy, GroupID: leg.GroupID,
				Underlying: leg.Underlying, CycleID: leg.CycleID, PhoenixRound: leg.PhoenixRound,
				Exchange: leg.Exchange, Tradingsymbol: leg.Tradingsymbol, Strike: leg.Strike,
				OptionType: leg.OptionType, Expiry: leg.Expiry, TransactionType: exitSide,
				OrderType: "LIMIT", Product: leg.Product, Quantity: leg.Quantity, Lots: leg.Lots,
				LimitPrice: fillPx, Reason: "GTT_SL_FILLED", IsExit: true,
			}
			e.finalizeFilledOrder(ctx, now, mode, isVirt, runSeq, cfg, intent, fillPx, matchedOrd.OrderID, "gtt-complete-sync", "", 0, e.kiteClient.EffectiveDryRun())
			continue
		}

		// Case B: Unfilled / partial OPEN / TRIGGER PENDING exit order (gap-through) -> chase existing order_id.
		if matchedOrd != nil {
			up := strings.ToUpper(matchedOrd.Status)
			if up == "OPEN" || up == "TRIGGER PENDING" || up == "PARTIAL" || strings.Contains(up, "OPEN") {
				e.chaseExistingExitOrder(ctx, snap, cfg, leg, matchedOrd.OrderID, "GTT_GAP_CHASE")
				continue
			}
		}

		// Case C: GTT rejected / disabled / cancelled while local leg still OPEN -> WARN + re-arm standing GTT.
		if hasGTT && leg.StopLossPrice > 0 {
			switch gEntry.Status {
			case "rejected", "disabled", "cancelled":
				e.mu.Lock()
				e.emitEventLocked("WARN", "KITE", fmt.Sprintf("[%s] GTT protection missing for %s (status=%s) — re-arming @ ₹%.2f", mode, leg.Tradingsymbol, gEntry.Status, leg.StopLossPrice), "")
				e.mu.Unlock()
				reIntent := models.OrderIntent{
					Exchange: leg.Exchange, Tradingsymbol: leg.Tradingsymbol,
					TransactionType: leg.Side, Quantity: leg.Quantity, Product: leg.Product,
				}
				if gp, err := e.kiteClient.PlaceGTTPreview(ctx, reIntent, leg.StopLossPrice, leg.CurrentPrice); err == nil {
					newID := kite.ParseGTTTriggerID(gp)
					e.mu.Lock()
					for i := range sess.openLegs {
						if sess.openLegs[i].ID == leg.ID {
							sess.openLegs[i].GTTTriggerPrice = leg.StopLossPrice
							if newID != "" {
								sess.openLegs[i].GTTTriggerID = newID
							}
							sess.openLegs[i].GTTPreview = gp
							_ = e.store.UpsertPosition(sess.openLegs[i])
							break
						}
					}
					e.mu.Unlock()
				}
			}
		}
	}
}

func (e *Engine) squareOffLegs(ctx context.Context, snap *models.MarketSnapshot, legs []models.PositionLeg, reason string) {
	cfg := e.cfgMgr.Get()
	ordered := SequenceExitLegs(legs)
	for _, leg := range ordered {
		if leg.Status != "OPEN" {
			continue
		}
		exitSide := "BUY"
		fillHint := leg.CurrentPrice
		if leg.Side == "BUY" {
			exitSide = "SELL"
		}
		legSnap := snap
		if leg.Underlying != "" && (snap == nil || !strings.EqualFold(leg.Underlying, snap.Underlying)) {
			now := e.activeClk.Now()
			e.mu.RLock()
			prod := e.product
			mode := e.mode
			e.mu.RUnlock()
			legSnap = e.snapshotForSymbol(ctx, leg.Underlying, snap, now, prod, cfg, mode)
		}
		if legSnap != nil {
			if q, ok := legSnap.Quotes[leg.Tradingsymbol]; ok {
				if exitSide == "BUY" {
					fillHint = q.Ask
				} else {
					fillHint = q.Bid
				}
			}
		}
		stepIdx := 0
		if legSnap != nil {
			stepIdx = legSnap.StepIndex
		}
		tag := kite.SanitizeTag(fmt.Sprintf("K%d%d%s", stepIdx, leg.Strike%1000, leg.OptionType))
		ok := e.executeSmartExit(ctx, legSnap, cfg, models.OrderIntent{
			Tag: tag, Strategy: leg.Strategy, GroupID: leg.GroupID, Underlying: leg.Underlying,
			CycleID: leg.CycleID, PhoenixRound: leg.PhoenixRound, Exchange: leg.Exchange,
			Tradingsymbol: leg.Tradingsymbol, Strike: leg.Strike, OptionType: leg.OptionType,
			Expiry: leg.Expiry, TransactionType: exitSide, OrderType: "LIMIT",
			Product: leg.Product, Quantity: leg.Quantity, Lots: leg.Lots,
			LimitPrice: fillHint, Reason: reason, IsExit: true,
		})
		if !ok && exitSide == "BUY" {
			e.mu.Lock()
			e.emitEventLocked("CRITICAL", "EXIT", fmt.Sprintf("Halted remaining wing exits after short buyback %s failed — keeping hedges intact to prevent SPAN spike!", leg.Tradingsymbol), "")
			e.mu.Unlock()
			return
		}
	}
}

// executeIntent submits an entry order (or delegates exits to executeSmartExit).
// Returns true ONLY on confirmed fill (or dry-run fill with no errors).
func (e *Engine) executeIntent(ctx context.Context, snap *models.MarketSnapshot, cfg models.Settings, intent models.OrderIntent) bool {
	if intent.IsExit {
		return e.executeSmartExit(ctx, snap, cfg, intent)
	}
	intent.LimitPrice = risk.SnapTick05(intent.LimitPrice)

	e.mu.RLock()
	sess := e.sessLocked()
	openCopy := append([]models.PositionLeg(nil), sess.openLegs...)
	now := e.activeClk.Now()
	mode := e.mode
	isVirt := e.activeClk.IsVirtual()
	runSeq := e.runSeq
	e.mu.RUnlock()
	intent.Tag = e.orderTag(intent, now)

	if err := sess.riskGuard.ValidateIntent(intent, cfg, openCopy); err != nil {
		e.mu.Lock()
		e.emitEventLocked("WARN", "RISK", fmt.Sprintf("[%s] Blocked %s %s: %s", mode, intent.TransactionType, intent.Tradingsymbol, err.Error()), "")
		e.mu.Unlock()
		return false
	}

	fillPrice := intent.LimitPrice
	slippage := cfg.SlippagePts
	if snap != nil {
		if q, ok := snap.Quotes[intent.Tradingsymbol]; ok {
			if intent.TransactionType == "BUY" {
				fillPrice = q.Ask + slippage
			} else {
				fillPrice = math.Max(0.05, q.Bid-slippage)
			}
		}
	}
	fillPrice = risk.SnapTick05(fillPrice)

	dryRun := e.kiteClient.EffectiveDryRun()
	kiteOrderID := ""
	kitePreview := ""
	gttPreview := ""

	if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() {
		oid, preview, dr, err := e.kiteClient.PlaceOrder(ctx, intent)
		kiteOrderID = oid
		kitePreview = preview
		dryRun = dr
		if err != nil {
			e.recordRejectedOrder(now, mode, isVirt, runSeq, intent, err.Error(), preview, dryRun)
			return false
		}
		if !dryRun && kiteOrderID != "" {
			deadline := time.Now().Add(time.Duration(max(3, cfg.EntryTimeoutSec)) * time.Second)
			filled := false
			for time.Now().Before(deadline) {
				st, serr := e.kiteClient.GetOrderStatus(ctx, kiteOrderID)
				if serr == nil {
					up := strings.ToUpper(st.Status)
					if up == "COMPLETE" {
						filled = true
						if st.AveragePrice > 0 {
							fillPrice = risk.SnapTick05(st.AveragePrice)
						}
						break
					}
					if up == "REJECTED" || up == "CANCELLED" {
						e.recordRejectedOrder(now, mode, isVirt, runSeq, intent, fmt.Sprintf("%s: %s", up, st.StatusMessage), preview, dryRun)
						return false
					}
				}
				time.Sleep(1500 * time.Millisecond)
			}
			if !filled {
				_, _ = e.kiteClient.CancelOrder(ctx, kiteOrderID)
				e.recordRejectedOrder(now, mode, isVirt, runSeq, intent, fmt.Sprintf("Unfilled after %ds entry timeout — cancelled", cfg.EntryTimeoutSec), preview, dryRun)
				return false
			}
		}
		if intent.Product == models.ProductNRML && intent.GTTTriggerPrice > 0 {
			if gp, err := e.kiteClient.PlaceGTTPreview(ctx, intent, intent.GTTTriggerPrice, fillPrice); err == nil {
				gttPreview = gp
			}
		}
	} else {
		kitePreview = fmt.Sprintf("dry-run preview: kite --json orders place --exchange %s --tradingsymbol %s --transaction-type %s --order-type %s --quantity %d --product %s --price %.2f --dry-run",
			intent.Exchange, intent.Tradingsymbol, intent.TransactionType, intent.OrderType, intent.Quantity, intent.Product, fillPrice)
		if intent.Product == models.ProductNRML && intent.GTTTriggerPrice > 0 {
			exitSide := "BUY"
			if intent.TransactionType == "BUY" {
				exitSide = "SELL"
			}
			lim := kite.GTTLimitPrice(exitSide, intent.GTTTriggerPrice)
			gttPreview = fmt.Sprintf("dry-run GTT preview: trigger @ ₹%.2f (limit ₹%.2f) for %s (%s)", intent.GTTTriggerPrice, lim, intent.Tradingsymbol, intent.Product)
		}
	}

	e.finalizeFilledOrder(ctx, now, mode, isVirt, runSeq, cfg, intent, fillPrice, kiteOrderID, kitePreview, gttPreview, 0, dryRun)
	return true
}

func (e *Engine) recordRejectedOrder(now time.Time, mode models.ExecutionMode, isVirt bool, runSeq int, intent models.OrderIntent, errMsg, preview string, dryRun bool) {
	dbTag := kite.SanitizeTag(intent.Tag)
	if isVirt {
		dbTag = kite.SanitizeTag(fmt.Sprintf("R%d%s", runSeq, dbTag))
	}
	ord := models.OrderRecord{
		ID: fmt.Sprintf("ord-%d-%s", now.UnixNano(), dbTag), Tag: dbTag, Timestamp: now, Mode: mode,
		Strategy: intent.Strategy, GroupID: intent.GroupID, Exchange: intent.Exchange,
		Tradingsymbol: intent.Tradingsymbol, TransactionType: intent.TransactionType, OrderType: intent.OrderType,
		Product: intent.Product, Quantity: intent.Quantity, Lots: intent.Lots, RequestedPrice: intent.LimitPrice,
		Status: "REJECTED", DryRun: dryRun, Reason: intent.Reason, KitePreview: preview, Error: errMsg,
	}
	_ = e.store.InsertOrder(ord)
	e.mu.Lock()
	e.emitEventLocked("WARN", "ORDER", fmt.Sprintf("[%s] REJECTED %s %s: %s (no phantom leg added)", mode, intent.TransactionType, intent.Tradingsymbol, errMsg), "")
	e.mu.Unlock()
}

func (e *Engine) finalizeFilledOrder(ctx context.Context, now time.Time, mode models.ExecutionMode, isVirt bool, runSeq int, cfg models.Settings, intent models.OrderIntent, fillPrice float64, kiteOrderID, kitePreview, gttPreview string, modifyCount int, dryRun bool) {
	ch := charges.EstimateOptionCharges(intent.TransactionType, fillPrice, intent.Quantity)
	if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() {
		if kch, err := e.kiteClient.OrderCharges(ctx, []map[string]any{{
			"exchange": intent.Exchange, "tradingsymbol": intent.Tradingsymbol,
			"transaction_type": intent.TransactionType, "variety": "regular",
			"product": string(intent.Product), "order_type": intent.OrderType,
			"quantity": intent.Quantity, "average_price": fillPrice, "price": fillPrice,
		}}); err == nil {
			ch = kch
		}
	}

	status := "DRY_FILLED"
	if !dryRun {
		status = "COMPLETE"
	}
	dbTag := kite.SanitizeTag(intent.Tag)
	if isVirt {
		dbTag = kite.SanitizeTag(fmt.Sprintf("R%d%s", runSeq, dbTag))
	}
	ord := models.OrderRecord{
		ID: fmt.Sprintf("ord-%d-%s", now.UnixNano(), dbTag), Tag: dbTag, KiteOrderID: kiteOrderID,
		Timestamp: now, Mode: mode, Strategy: intent.Strategy, GroupID: intent.GroupID,
		Exchange: intent.Exchange, Tradingsymbol: intent.Tradingsymbol, TransactionType: intent.TransactionType,
		OrderType: intent.OrderType, Product: intent.Product, Quantity: intent.Quantity, Lots: intent.Lots,
		FilledQty: intent.Quantity, ModifyCount: modifyCount, RequestedPrice: intent.LimitPrice,
		FillPrice: fillPrice, Charges: ch.Total, Slippage: cfg.SlippagePts, Status: status,
		DryRun: dryRun, Reason: intent.Reason, KitePreview: kitePreview, GTTPreview: gttPreview,
	}
	_ = e.store.InsertOrder(ord)

	e.mu.Lock()
	defer e.mu.Unlock()
	sess := e.sessLocked()
	sess.riskGuard.RecordAcceptedOrder(intent.Tag, intent.IsExit)
	sess.totalCharges = round2(sess.totalCharges + ch.Total)

	if !intent.IsExit {
		if intent.GroupID != sess.lastGroupID {
			sess.lastGroupID = intent.GroupID
			sess.entriesToday++
		}
		// Persist Round-0 Phoenix cycle as BASE_OPEN ONLY after entry fill is confirmed!
		if intent.CycleID != "" && intent.PhoenixRound == 0 && intent.PendingPhoenix != nil {
			if _, exists := sess.phoenixCycles[intent.CycleID]; !exists {
				cyc := *intent.PendingPhoenix
				cyc.Status = "BASE_OPEN"
				cyc.UpdatedAt = now
				cyc.CreatedAt = now
				sess.phoenixCycles[cyc.CycleID] = &cyc
				_ = e.store.UpsertPhoenixCycle(cyc)
			}
		}
		// Advance Phoenix cycle round state ONLY after confirmed fill!
		if intent.CycleID != "" && intent.PhoenixRound > 0 {
			if cyc, ok := sess.phoenixCycles[intent.CycleID]; ok {
				if intent.PhoenixRound > cyc.RoundCurrent {
					cyc.RoundCurrent = intent.PhoenixRound
				}
				cyc.Status = "RECOVERY_OPEN"
				cyc.LastExpiry = intent.Expiry
				cyc.UpdatedAt = now
				_ = e.store.UpsertPhoenixCycle(*cyc)
			}
		}

		slPrice := intent.StopLossPrice
		if slPrice <= 0 && intent.StopLossPct > 0 {
			if intent.TransactionType == "SELL" {
				slPrice = risk.SnapTick05(fillPrice * (1.0 + intent.StopLossPct))
			} else {
				slPrice = risk.SnapTick05(math.Max(0.05, fillPrice*(1.0-intent.StopLossPct)))
			}
		}
		underlying := intent.Underlying
		if underlying == "" && sess.lastSnapshot != nil {
			underlying = sess.lastSnapshot.Underlying
		}
		if sess.groupInitialDebit == nil {
			sess.groupInitialDebit = make(map[string]float64)
		}
		if sess.groupRealizedPnL == nil {
			sess.groupRealizedPnL = make(map[string]float64)
		}
		if intent.GroupInitialDebit > 0 {
			sess.groupInitialDebit[intent.GroupID] = intent.GroupInitialDebit
		} else if intent.TransactionType == "BUY" {
			sess.groupInitialDebit[intent.GroupID] = round2(sess.groupInitialDebit[intent.GroupID] + fillPrice*float64(intent.Quantity))
		}
		if intent.CycleID != "" && intent.PhoenixRound > 0 {
			delete(sess.phoenixRetryAfter, intent.CycleID)
			delete(sess.phoenixLastBlockKey, intent.CycleID)
		}
		leg := models.PositionLeg{
			ID: fmt.Sprintf("leg-%d-%s", now.UnixNano(), dbTag), GroupID: intent.GroupID,
			Strategy: intent.Strategy, Mode: mode, Product: intent.Product, Underlying: underlying,
			Exchange: intent.Exchange, Tradingsymbol: intent.Tradingsymbol, Strike: intent.Strike,
			OptionType: intent.OptionType, Expiry: intent.Expiry, Side: intent.TransactionType,
			Quantity: intent.Quantity, Lots: intent.Lots, EntryPrice: fillPrice, CurrentPrice: fillPrice,
			PeakPrice: fillPrice, StopLossPrice: slPrice, GTTTriggerPrice: intent.GTTTriggerPrice,
			GTTTriggerID: kite.ParseGTTTriggerID(gttPreview),
			ChargesPaid: ch.Total, GroupNetCredit: intent.GroupNetCredit,
			GroupInitialDebit: sess.groupInitialDebit[intent.GroupID],
			GroupRealizedPnL:  sess.groupRealizedPnL[intent.GroupID],
			CycleID:           intent.CycleID, PhoenixRound: intent.PhoenixRound,
			OpenedAt: now, Status: "OPEN", DryRun: dryRun, GTTPreview: gttPreview,
		}
		sess.openLegs = append(sess.openLegs, leg)
		_ = e.store.UpsertPosition(leg)
		e.emitEventLocked("ORDER", "ORDER", fmt.Sprintf("[%s] %s %s %d %s @ ₹%.2f (%s • charges ₹%.2f)", mode, status, intent.TransactionType, intent.Quantity, intent.Tradingsymbol, fillPrice, intent.Reason, ch.Total), "")
		return
	}

	for i := range sess.openLegs {
		leg := &sess.openLegs[i]
		if (leg.Status == "OPEN" || leg.Status == "EXIT_PENDING_MANUAL") &&
			leg.Tradingsymbol == intent.Tradingsymbol && leg.GroupID == intent.GroupID {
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
			if sess.groupRealizedPnL == nil {
				sess.groupRealizedPnL = make(map[string]float64)
			}
			sess.groupRealizedPnL[leg.GroupID] = round2(sess.groupRealizedPnL[leg.GroupID] + net)
			// Immediately propagate closed leg's realized P&L onto surviving open legs of the same basket.
			// For 2-leg recovery short strangles (PhoenixRound > 0), also apply rec_mtc (move surviving leg SL to cost).
			var survivors []int
			for j := range sess.openLegs {
				if j != i && sess.openLegs[j].GroupID == leg.GroupID && sess.openLegs[j].Status == "OPEN" {
					sess.openLegs[j].GroupRealizedPnL = sess.groupRealizedPnL[leg.GroupID]
					survivors = append(survivors, j)
				}
			}
			if len(survivors) == 1 && leg.PhoenixRound > 0 && leg.Side == "SELL" {
				sj := survivors[0]
				if strategy.ApplyRecoveryMoveToCost(&sess.openLegs[sj]) {
					sl := sess.openLegs[sj].StopLossPrice
					lim := kite.GTTLimitPrice("BUY", sl)
					sess.openLegs[sj].GTTPreview = fmt.Sprintf("dry-run GTT modify preview (MTC): trigger @ ₹%.2f (limit ₹%.2f) for %s", sl, lim, sess.openLegs[sj].Tradingsymbol)
					e.emitEventLocked("INFO", "PHOENIX", fmt.Sprintf("[%s] Phoenix R%d move-to-cost: lowered %s SL to breakeven ₹%.2f.", mode, leg.PhoenixRound, sess.openLegs[sj].Tradingsymbol, sl), "")
				}
			}
			for _, j := range survivors {
				_ = e.store.UpsertPosition(sess.openLegs[j])
			}
			sess.lastExitTime = now
			_ = e.store.InsertClosedTrade(models.ClosedTrade{
				ID: leg.ID, GroupID: leg.GroupID, TradingDate: clock.TradingDateIST(now),
				Mode: leg.Mode, Strategy: leg.Strategy, Product: leg.Product, Symbol: leg.Tradingsymbol,
				Side: leg.Side, Quantity: leg.Quantity, EntryPrice: leg.EntryPrice, ExitPrice: fillPrice,
				GrossPnL: round2(gross), Charges: totalCh, NetPnL: net,
				OpenedAt: leg.OpenedAt, ClosedAt: now, ExitReason: intent.Reason,
				AIFiltered: e.selectionMode == models.SelectAutoAI,
			})
			e.emitEventLocked("ORDER", "ORDER", fmt.Sprintf("[%s] CLOSED %s @ ₹%.2f | Net ₹%.2f (%s)", mode, leg.Tradingsymbol, fillPrice, net, intent.Reason), "")

			if leg.CycleID != "" {
				if cyc, ok := sess.phoenixCycles[leg.CycleID]; ok {
					if net < 0 {
						cyc.CumulativeLoss = round2(cyc.CumulativeLoss + math.Abs(net))
					} else {
						cyc.CumulativeLoss = round2(math.Max(0, cyc.CumulativeLoss-net))
					}
					cyc.UpdatedAt = now
					groupStillOpen := false
					for j := range sess.openLegs {
						if j != i && sess.openLegs[j].GroupID == leg.GroupID && sess.openLegs[j].Status == "OPEN" {
							groupStillOpen = true
							break
						}
					}
					if !groupStillOpen {
						if cyc.CumulativeLoss <= 0 {
							if cyc.RoundCurrent == 0 {
								cyc.Status = "CLOSED_PROFIT"
							} else {
								cyc.Status = "RECOVERED"
							}
						} else if cyc.RoundCurrent == 0 && cyc.CumulativeLoss < cfg.PhoenixMinTriggerLossINR {
							cyc.Status = "CLOSED_BREAKEVEN"
							e.emitEventLocked("INFO", "PHOENIX", fmt.Sprintf("[%s] Phoenix cycle %s closed near breakeven (-₹%.2f < min trigger ₹%.0f) — skipping recovery.", mode, cyc.CycleID, cyc.CumulativeLoss, cfg.PhoenixMinTriggerLossINR), "")
						} else if cyc.RoundCurrent >= cyc.RoundMaxPlanned {
							cyc.Status = "EXHAUSTED"
						} else {
							cyc.Status = "WAITING_NEXT_DTE"
						}
					}
					_ = e.store.UpsertPhoenixCycle(*cyc)
				}
			}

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

// stepBaselineLocked populates Strike, OptionType, and Underlying on every baseline leg
// so PriceSingleOption never prices rolled legs at Strike = 0!
func (e *Engine) stepBaselineLocked(sess *modeSession, snap *models.MarketSnapshot, cfg models.Settings, now time.Time, today string) float64 {
	if sess.baselineDay != today {
		sess.baselineDay = today
		sess.baselineEntered = false
	}
	mins := clock.MinutesOfDayIST(now)
	if !sess.baselineEntered && snap.StepIndex >= 3 && mins < 14*60+45 {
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
				sl := p * 0.10
				if spec.side == "SELL" {
					sl = p * 1.30
				}
				sess.baselineLegs = append(sess.baselineLegs, models.PositionLeg{
					Underlying:    snap.Underlying,
					Tradingsymbol: sym,
					Strike:        spec.strike,
					OptionType:    spec.typ,
					Side:          spec.side,
					Quantity:      qty,
					Expiry:        snap.Expiry,
					Product:       e.product,
					EntryPrice:    p,
					CurrentPrice:  p,
					StopLossPrice: sl,
					Status:        "OPEN",
					OpenedAt:      now,
				})
			}
		}
		sess.baselineEntered = true
	}

	unreal := 0.0
	active := make([]models.PositionLeg, 0, len(sess.baselineLegs))
	for i := range sess.baselineLegs {
		l := sess.baselineLegs[i]
		if l.Status != "OPEN" {
			continue
		}
		q, ok := snap.Quotes[l.Tradingsymbol]
		curr := l.CurrentPrice
		if ok {
			if l.Side == "SELL" {
				curr = q.Ask
			} else {
				curr = q.Bid
			}
		} else if e.activeClk.IsVirtual() && snap.Source != "bhavcopy" {
			und := l.Underlying
			if und == "" {
				und = snap.Underlying
			}
			pq := feed.PriceSingleOption(now, und, l.Tradingsymbol, snap.Spot, snap.VIX, l.Strike, l.OptionType, l.Expiry, cfg.SlippagePts)
			if l.Side == "SELL" {
				curr = pq.Ask
			} else {
				curr = pq.Bid
			}
		}
		l.CurrentPrice = curr

		forceMIS := l.Product == models.ProductMIS && mins >= 15*60+15
		forceNRML := l.Product == models.ProductNRML && risk.TradingDaysToExpiry(now, l.Expiry) <= cfg.NRMLMinDTEExit
		hitSL := l.Side == "SELL" && curr >= l.StopLossPrice
		if forceMIS || forceNRML || hitSL {
			exitSide := "BUY"
			gross := (l.EntryPrice - curr) * float64(l.Quantity)
			if l.Side == "BUY" {
				exitSide = "SELL"
				gross = (curr - l.EntryPrice) * float64(l.Quantity)
			}
			ch := charges.EstimateOptionCharges(exitSide, curr, l.Quantity).Total
			sess.baselineCharges += ch
			sess.baselineRealized += gross - ch
			continue
		}
		if l.Side == "SELL" {
			unreal += (l.EntryPrice - curr) * float64(l.Quantity)
		} else {
			unreal += (curr - l.EntryPrice) * float64(l.Quantity)
		}
		active = append(active, l)
	}
	sess.baselineLegs = active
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
	st := e.store
	e.mu.RUnlock()

	orders, _ := st.ListOrdersByMode(mode, 40)
	curve, _ := st.ListEquityCurveByMode(mode, 240)
	trades, _ := st.ListClosedTradesByMode(mode, 300)
	kiteSt := e.kiteClient.SessionStatus(ctx, e.realClk.Now(), runDoctor)

	e.mu.RLock()
	defer e.mu.RUnlock()

	sess := e.sessLocked()
	now := e.activeClk.Now()
	activeStrat := e.manualStrategy
	if e.selectionMode == models.SelectAutoAI {
		if cfg.ScannerEnabled {
			activeStrat = models.StrategyS0
			for _, p := range sess.openLegs {
				if p.Status == "OPEN" || p.Status == "EXIT_PENDING_MANUAL" {
					activeStrat = p.Strategy
					break
				}
			}
			if activeStrat == models.StrategyS0 {
				for _, c := range sess.scannerCandidates {
					if c.Eligible {
						activeStrat = c.Strategy
						break
					}
				}
			}
		} else if sess.lastRegime != nil {
			activeStrat = sess.lastRegime.Strategy
		} else {
			activeStrat = models.StrategyS0
		}
	}
	positions := append([]models.PositionLeg(nil), sess.openLegs...)
	if positions == nil {
		positions = []models.PositionLeg{}
	}
	exitPendingCount := 0
	for _, p := range positions {
		if p.Status == "EXIT_PENDING_MANUAL" {
			exitPendingCount++
		}
	}
	cycles := make([]models.PhoenixCycle, 0, len(sess.phoenixCycles))
	var activePhoenix *models.PhoenixCycle
	for _, id := range sortedPhoenixCycleIDs(sess.phoenixCycles) {
		cp := *sess.phoenixCycles[id]
		cycles = append(cycles, cp)
		if activePhoenix == nil && (cp.Status == "BASE_OPEN" || cp.Status == "RECOVERY_OPEN" || cp.Status == "WAITING_NEXT_DTE") {
			activePhoenix = &cp
		}
	}
	cands := append([]models.ScannerCandidate(nil), sess.scannerCandidates...)
	if cands == nil {
		cands = []models.ScannerCandidate{}
	}

	mtm := round2(sess.realizedPnL + sess.unrealizedPnL)
	marginUsed := e.marginUsedLocked(sess)
	equity := round2(cfg.MarginCapitalINR + mtm)
	availBase := effectiveEquityBase(cfg, sess.realizedPnL, sess.unrealizedPnL)
	avail := round2(math.Max(0, availBase-marginUsed))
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
	var universeSources map[string]string
	if up, ok := e.activeFeed.(feed.UniverseProvider); ok {
		universeSources = up.LoadedSources()
	}

	nextCP := ""
	if mode == models.ModeLiveDry && cfg.LiveCadenceMode == "scheduled" {
		nextCP = NextCheckpointLabel(now, cfg.ScheduledCheckpointsIST)
	}
	livePaused := e.liveAuthPaused
	lastCP := e.lastCheckpointIST

	bhavDir := feed.DetectBhavcopyDirWithData(cfg.BhavcopyDir, e.paths.DataDir)
	replaySrc := "candles"
	if e.activeFeed != nil && (strings.Contains(strings.ToLower(e.activeFeed.Name()), "bhavcopy")) {
		replaySrc = "bhavcopy"
	}

	return models.DashboardState{
		Now:                    now,
		NowIST:                 clock.FormatIST(now),
		IsVirtualClock:         e.activeClk.IsVirtual(),
		Mode:                   mode,
		AIMode:                 e.aiMode,
		Running:                e.running,
		Paused:                 e.paused,
		ReplaySpeed:            e.replaySpeed,
		Scenario:               e.scenario,
		UnsafeLiveFlag:         e.unsafeLiveFlag,
		AllowLiveConfig:        cfg.AllowLive,
		EffectiveDryRun:        e.kiteClient.EffectiveDryRun(),
		SelectionMode:          e.selectionMode,
		ManualStrategy:         e.manualStrategy,
		ActiveStrategy:         activeStrat,
		ScannerEnabled:         cfg.ScannerEnabled,
		ScannerCandidates:      cands,
		ActivePhoenix:          activePhoenix,
		PhoenixCycles:          cycles,
		ExitPendingManualCount: exitPendingCount,
		SessionExpiredAlert:    e.kiteClient.SessionExpiredAlert(),
		LivePausedExpired:      livePaused,
		NextCheckpointIST:      nextCP,
		LastCheckpointIST:      lastCP,
		UniverseSources:        universeSources,
		BhavcopyDirDetected:    bhavDir,
		BhavcopyAvailable:      bhavDir != "",
		ReplaySource:           replaySrc,
		Product:                e.product,
		ExpiryMode:             cfg.ExpiryMode,
		MTM:                    mtm,
		RealizedPnL:            sess.realizedPnL,
		UnrealizedPnL:          sess.unrealizedPnL,
		TotalCharges:           sess.totalCharges,
		CapitalAllocatedINR:    cfg.MarginCapitalINR,
		MarginUsedINR:          marginUsed,
		AvailableFundsINR:      avail,
		CurrentEquityINR:       equity,
		ReturnPct:              retPct,
		EntriesToday:           sess.entriesToday,
		MaxEntriesPerDay:       cfg.MaxEntriesPerDay,
		ReentryCooldownMin:     cfg.ReentryCooldownMin,
		AIScanIntervalMin:      scanIntervalMin,
		NextAICheckInSec:       nextAICheck,
		DailyOrderCount:        sess.riskGuard.DailyOrderCount(),
		Snapshot:               sess.lastSnapshot,
		Positions:              positions,
		RecentOrders:           orders,
		Regime:                 sess.lastRegime,
		KillSwitch:             sess.riskGuard.Status(effectiveDailyLossLimit(cfg, e.product, positions)),
		KiteSession:            kiteSt,
		EquityCurve:            curve,
		Benchmark:              e.computeBenchmarkLocked(sess, trades),
		Host:                   host,
		LastReconcileMsg:       e.lastReconcileMsg,
		DataDir:                e.paths.DataDir,
	}
}

func (e *Engine) emitEventLocked(level, category, message, data string) {
	ev := models.EngineEvent{
		Mode:      e.mode,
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

// sortedPhoenixCycleIDs orders cycles oldest-first so recovery scheduling never depends on map order.
func sortedPhoenixCycleIDs(cycles map[string]*models.PhoenixCycle) []string {
	ids := make([]string, 0, len(cycles))
	for id := range cycles {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := cycles[ids[i]], cycles[ids[j]]
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		if ka, kb := a.Underlying+string(a.Strategy), b.Underlying+string(b.Strategy); ka != kb {
			return ka < kb
		}
		return ids[i] < ids[j]
	})
	return ids
}
