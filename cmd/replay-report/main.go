package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"kite-edge/internal/clock"
	"kite-edge/internal/config"
	"kite-edge/internal/engine"
	"kite-edge/internal/feed"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
	"kite-edge/internal/store"
)

type monthRange struct {
	label string
	from  string
	to    string
}

var defaultMonths = []monthRange{
	{label: "2026-10", from: "2026-10-01", to: "2026-10-30"},
	{label: "2026-11", from: "2026-11-02", to: "2026-11-30"},
	{label: "2026-12", from: "2026-12-01", to: "2026-12-22"},
}

type posMeta struct {
	underlying   string
	expiry       string
	cycleID      string
	phoenixRound int
	status       string
	unrealized   float64
	openedAt     time.Time
	tradingsym   string
	strategy     string
	product      string
	groupID      string
	side         string
	qty          int
}

type basketSummary struct {
	month        string
	groupID      string
	strategy     string
	underlying   string
	product      string
	expiry       string
	entryTime    time.Time
	exitTime     time.Time
	dteEntry     int
	tdteEntry    int
	legs         int
	grossPnL     float64
	charges      float64
	netPnL       float64
	exitReasons  []string
	cycleID      string
	phoenixRound int
}

type eventRow struct {
	category string
	level    string
	message  string
}

type monthResult struct {
	mRange      monthRange
	duration    time.Duration
	sources     map[string]string
	baskets     []basketSummary
	openLegs    []posMeta
	events      []eventRow
	cycles      []models.PhoenixCycle
	equityCurve []float64
	grossTotal  float64
	chargeTotal float64
	netTotal    float64
	maxDD       float64
	finalMTM    float64
	realized    float64
	unrealized  float64
	killTripped bool
	killReason  string
}

var (
	reCurrency = regexp.MustCompile(`₹-?[0-9,]+(?:\.[0-9]+)?`)
	reDateTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}(?::\d{2})?`)
	reDate     = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	reGroupID  = regexp.MustCompile(`\b(?:[A-Z0-9]+-)+\d{4}-\d{2}-\d{2}-\d+\b`)
	reOptSym   = regexp.MustCompile(`\b[A-Z&]+2[0-9](?:JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC|[1-9OND]\d{2})\d+(?:CE|PE)\b`)
	rePct      = regexp.MustCompile(`-?\d+(?:\.\d+)?%`)
	reFloat    = regexp.MustCompile(`-?\d+\.\d+`)
	reInt      = regexp.MustCompile(`\b\d+\b`)
)

func normalizeEventPattern(cat, msg string) string {
	s := msg
	s = reGroupID.ReplaceAllString(s, "<GRP>")
	s = reOptSym.ReplaceAllString(s, "<OPT>")
	s = reCurrency.ReplaceAllString(s, "₹<N>")
	s = reDateTime.ReplaceAllString(s, "<DATETIME>")
	s = reDate.ReplaceAllString(s, "<DATE>")
	s = rePct.ReplaceAllString(s, "<N>%")
	s = reFloat.ReplaceAllString(s, "<N>")
	s = reInt.ReplaceAllString(s, "<N>")
	s = strings.TrimSpace(s)
	return fmt.Sprintf("[%s] %s", cat, s)
}

func main() {
	dataDirFlag := flag.String("data-dir", "./data", "Source data directory containing candles_cache/ and settings.json")
	outFlag := flag.String("out", "./replay_diagnostic_report.md", "Output Markdown report path")
	flag.Parse()

	srcDataDir, err := filepath.Abs(*dataDirFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve data-dir: %v\n", err)
		os.Exit(1)
	}
	srcCacheDir := filepath.Join(srcDataDir, "candles_cache")
	if info, err := os.Stat(srcCacheDir); err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "missing candles_cache directory at %s\n", srcCacheDir)
		os.Exit(1)
	}

	tmpDir, err := os.MkdirTemp("", "kite-edge-replay-report-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmpDir)

	paths, err := config.ResolvePaths(tmpDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve temp paths: %v\n", err)
		os.Exit(1)
	}
	// Symlink read-only candles_cache so we reuse real cached candles without touching source trader.db.
	_ = os.RemoveAll(paths.CandlesDir)
	if err := os.Symlink(srcCacheDir, paths.CandlesDir); err != nil {
		fmt.Fprintf(os.Stderr, "symlink candles_cache: %v\n", err)
		os.Exit(1)
	}

	// Load active settings from source data/settings.json if present (never log/copy API keys).
	srcSettingsPath := filepath.Join(srcDataDir, "settings.json")
	settingsSrc := "config.DefaultSettings()"
	if raw, err := os.ReadFile(srcSettingsPath); err == nil {
		_ = os.WriteFile(paths.SettingsPath, raw, 0o600)
		settingsSrc = srcSettingsPath
	}

	cfgMgr, err := config.NewManager(paths)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load settings: %v\n", err)
		os.Exit(1)
	}
	cfg := cfgMgr.Get()
	cfg.GeminiAPIKey = ""
	cfg.ClaudeAPIKey = ""
	cfg.AllowLive = false
	cfg.AIMode = models.AIModeMock
	cfg.DefaultProduct = models.ProductNRML
	cfg.ScannerEnabled = true
	cfg.SelectionMode = models.SelectAutoAI
	cfg.DefaultMode = models.ModeReplay
	cfg, err = cfgMgr.Update(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update temp settings: %v\n", err)
		os.Exit(1)
	}

	st, err := store.Open(paths.DBPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open temp sqlite: %v\n", err)
		os.Exit(1)
	}
	defer st.Close()

	// Empty binary path keeps diagnostic 100% offline using cached candles.
	kc := kite.NewClient("", paths.KiteConfig, false, func() bool { return false })
	eng := engine.New(paths, cfgMgr, st, kc, false)
	_ = eng.SetControl(models.SelectAutoAI, cfg.ManualStrategy, models.ProductNRML)

	ctx := context.Background()
	results := make([]monthResult, 0, len(defaultMonths))

	for _, mr := range defaultMonths {
		fmt.Printf("Running Universe Auto-Scan Replay for %s (%s → %s)...\n", mr.label, mr.from, mr.to)
		t0 := time.Now()
		_ = eng.SetControl(models.SelectAutoAI, cfg.ManualStrategy, models.ProductNRML)
		if err := eng.StartReplayWithScope(ctx, mr.from, mr.to, 0, models.AIModeMock, nil, true, "universe", feed.DefaultUniverseReplayBasket); err != nil {
			fmt.Fprintf(os.Stderr, "StartReplayWithScope(%s): %v\n", mr.label, err)
			os.Exit(1)
		}
		eng.StopLoop()
		if err := eng.RunToCompletion(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "RunToCompletion(%s): %v\n", mr.label, err)
			os.Exit(1)
		}
		dash := eng.State(ctx, false)
		res, err := collectMonthResult(paths.DBPath, mr, dash, time.Since(t0))
		if err != nil {
			fmt.Fprintf(os.Stderr, "collectMonthResult(%s): %v\n", mr.label, err)
			os.Exit(1)
		}
		results = append(results, res)
		fmt.Printf("  Done in %s — Baskets: %d | Open at end: %d | Net P&L: ₹%.2f | MTM (incl open): ₹%.2f | MaxDD: ₹%.2f | Events: %d | Phoenix: %d\n",
			res.duration.Round(time.Millisecond), len(res.baskets), len(res.openLegs), res.netTotal, res.finalMTM, res.maxDD, len(res.events), len(res.cycles))
	}

	md := renderMarkdown(settingsSrc, cfg, results)

	// Run quick comparison pass with max_concurrent_baskets=2 (same 3 months) for throughput vs. drawdown.
	cfg2 := cfg
	cfg2.MaxConcurrentBaskets = 2
	_, _ = cfgMgr.Update(cfg2)
	b2Baskets, b2Net, b2MaxDD, b2Events := 0, 0.0, 0.0, 0
	for _, mr := range defaultMonths {
		_ = eng.SetControl(models.SelectAutoAI, cfg2.ManualStrategy, models.ProductNRML)
		if err := eng.StartReplayWithScope(ctx, mr.from, mr.to, 0, models.AIModeMock, nil, true, "universe", feed.DefaultUniverseReplayBasket); err != nil {
			continue
		}
		eng.StopLoop()
		_ = eng.RunToCompletion(ctx)
		dash2 := eng.State(ctx, false)
		if r2, err := collectMonthResult(paths.DBPath, mr, dash2, 0); err == nil {
			b2Baskets += len(r2.baskets)
			b2Net += r2.netTotal
			if r2.maxDD > b2MaxDD {
				b2MaxDD = r2.maxDD
			}
			b2Events += len(r2.events)
		}
	}
	b1Baskets, b1Net, b1MaxDD, b1Events := 0, 0.0, 0.0, 0
	for _, r := range results {
		b1Baskets += len(r.baskets)
		b1Net += r.netTotal
		if r.maxDD > b1MaxDD {
			b1MaxDD = r.maxDD
		}
		b1Events += len(r.events)
	}
	cmpLine := fmt.Sprintf("Concurrency comparison (3-mo total): `max_concurrent_baskets=1` → %d baskets, Net %s, Worst-Mo MaxDD %s, %d events | `max_concurrent_baskets=2` → %d baskets, Net %s, Worst-Mo MaxDD %s, %d events",
		b1Baskets, fmtINR(b1Net), fmtINR(b1MaxDD), b1Events,
		b2Baskets, fmtINR(b2Net), fmtINR(b2MaxDD), b2Events)
	fmt.Println(cmpLine)
	md += "## 6. Throughput vs. Drawdown Comparison (`max_concurrent_baskets=1` vs `2`)\n\n" + cmpLine + "\n"

	if err := os.WriteFile(*outFlag, []byte(md), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write report: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Saved diagnostic report to %s\n", *outFlag)
}

func collectMonthResult(dbPath string, mr monthRange, dash models.DashboardState, dur time.Duration) (monthResult, error) {
	res := monthResult{
		mRange:      mr,
		duration:    dur,
		sources:     dash.UniverseSources,
		finalMTM:    dash.MTM,
		realized:    dash.RealizedPnL,
		unrealized:  dash.UnrealizedPnL,
		killTripped: dash.KillSwitch.Tripped,
		killReason:  dash.KillSwitch.Reason,
	}

	db, err := sql.Open("sqlite", dbPath+"?_pragma=query_only(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return res, err
	}
	defer db.Close()

	// 1. Read positions metadata (underlying, expiry, cycle_id, phoenix_round, open legs).
	posByGrpSym := make(map[string]posMeta)
	rows, err := db.Query(`
		SELECT group_id, strategy, product, COALESCE(underlying,''), tradingsymbol, expiry,
		       side, quantity, COALESCE(cycle_id,''), COALESCE(phoenix_round,0),
		       status, unrealized_pnl, opened_at
		FROM positions WHERE mode = 'replay'
	`)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var p posMeta
		var openedStr string
		if err := rows.Scan(&p.groupID, &p.strategy, &p.product, &p.underlying, &p.tradingsym, &p.expiry,
			&p.side, &p.qty, &p.cycleID, &p.phoenixRound, &p.status, &p.unrealized, &openedStr); err != nil {
			rows.Close()
			return res, err
		}
		p.openedAt, _ = time.Parse(time.RFC3339Nano, openedStr)
		posByGrpSym[p.groupID+"|"+p.tradingsym] = p
		if p.status == "OPEN" || p.status == "EXIT_PENDING_MANUAL" {
			res.openLegs = append(res.openLegs, p)
		}
	}
	rows.Close()

	// 2. Group closed_trades into baskets by group_id.
	bMap := make(map[string]*basketSummary)
	reasonSeen := make(map[string]map[string]bool)
	ctRows, err := db.Query(`
		SELECT group_id, strategy, product, symbol, gross_pnl, charges, net_pnl, opened_at, closed_at, exit_reason
		FROM closed_trades WHERE mode = 'replay' ORDER BY closed_at ASC, opened_at ASC
	`)
	if err != nil {
		return res, err
	}
	for ctRows.Next() {
		var grp, strat, prod, sym, openedStr, closedStr, reason string
		var gross, ch, net float64
		if err := ctRows.Scan(&grp, &strat, &prod, &sym, &gross, &ch, &net, &openedStr, &closedStr, &reason); err != nil {
			ctRows.Close()
			return res, err
		}
		openedAt, _ := time.Parse(time.RFC3339Nano, openedStr)
		closedAt, _ := time.Parse(time.RFC3339Nano, closedStr)
		pm := posByGrpSym[grp+"|"+sym]
		und := pm.underlying
		if und == "" {
			und = inferUnderlying(sym)
		}
		b, ok := bMap[grp]
		if !ok {
			dte, tdte := calcDTEs(openedAt, pm.expiry)
			b = &basketSummary{
				month:        mr.label,
				groupID:      grp,
				strategy:     strat,
				underlying:   und,
				product:      prod,
				expiry:       pm.expiry,
				entryTime:    openedAt,
				exitTime:     closedAt,
				dteEntry:     dte,
				tdteEntry:    tdte,
				cycleID:      pm.cycleID,
				phoenixRound: pm.phoenixRound,
			}
			bMap[grp] = b
			reasonSeen[grp] = make(map[string]bool)
		}
		if !openedAt.IsZero() && (b.entryTime.IsZero() || openedAt.Before(b.entryTime)) {
			b.entryTime = openedAt
			b.dteEntry, b.tdteEntry = calcDTEs(openedAt, b.expiry)
		}
		if closedAt.After(b.exitTime) {
			b.exitTime = closedAt
		}
		if b.expiry == "" && pm.expiry != "" {
			b.expiry = pm.expiry
			b.dteEntry, b.tdteEntry = calcDTEs(b.entryTime, b.expiry)
		}
		b.legs++
		b.grossPnL += gross
		b.charges += ch
		b.netPnL += net
		res.grossTotal += gross
		res.chargeTotal += ch
		res.netTotal += net
		if reason != "" && !reasonSeen[grp][reason] {
			reasonSeen[grp][reason] = true
			b.exitReasons = append(b.exitReasons, reason)
		}
	}
	ctRows.Close()

	for _, b := range bMap {
		sort.Strings(b.exitReasons)
		res.baskets = append(res.baskets, *b)
	}
	sort.Slice(res.baskets, func(i, j int) bool {
		if !res.baskets[i].entryTime.Equal(res.baskets[j].entryTime) {
			return res.baskets[i].entryTime.Before(res.baskets[j].entryTime)
		}
		return res.baskets[i].groupID < res.baskets[j].groupID
	})

	// 3. Read equity curve for exact month peak-to-trough Max Drawdown.
	eqRows, err := db.Query(`SELECT mtm FROM equity_curve WHERE mode = 'replay' ORDER BY id ASC`)
	if err != nil {
		return res, err
	}
	peak := 0.0
	hasPeak := false
	for eqRows.Next() {
		var mtm float64
		if err := eqRows.Scan(&mtm); err != nil {
			eqRows.Close()
			return res, err
		}
		res.equityCurve = append(res.equityCurve, mtm)
		if !hasPeak || mtm > peak {
			peak = mtm
			hasPeak = true
		}
		if dd := peak - mtm; dd > res.maxDD {
			res.maxDD = dd
		}
	}
	eqRows.Close()

	// 4. Read ALL events for noise deduplication.
	evRows, err := db.Query(`SELECT category, level, message FROM events WHERE mode = 'replay' ORDER BY id ASC`)
	if err != nil {
		return res, err
	}
	for evRows.Next() {
		var ev eventRow
		if err := evRows.Scan(&ev.category, &ev.level, &ev.message); err != nil {
			evRows.Close()
			return res, err
		}
		res.events = append(res.events, ev)
	}
	evRows.Close()

	// 5. Read ALL phoenix_cycles without pagination limit.
	phxRows, err := db.Query(`
		SELECT cycle_id, mode, strategy, underlying, option_type, status,
		       round_current, round_max_planned, round_max_original, base_lots,
		       COALESCE(base_group_id,''), COALESCE(last_expiry,''), cumulative_loss,
		       budgeted_max_loss, reserved_margin_inr, COALESCE(next_round_after,''),
		       updated_at, created_at
		FROM phoenix_cycles WHERE mode = 'replay' ORDER BY created_at ASC
	`)
	if err != nil {
		return res, err
	}
	for phxRows.Next() {
		var c models.PhoenixCycle
		var mStr, sStr, updStr, creStr string
		if err := phxRows.Scan(&c.CycleID, &mStr, &sStr, &c.Underlying, &c.OptionType, &c.Status,
			&c.RoundCurrent, &c.RoundMaxPlanned, &c.RoundMaxOriginal, &c.BaseLots,
			&c.BaseGroupID, &c.LastExpiry, &c.CumulativeLoss,
			&c.BudgetedMaxLoss, &c.ReservedMarginINR, &c.NextRoundAfter,
			&updStr, &creStr); err != nil {
			phxRows.Close()
			return res, err
		}
		c.Mode = models.ExecutionMode(mStr)
		c.Strategy = models.StrategyID(sStr)
		c.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updStr)
		c.CreatedAt, _ = time.Parse(time.RFC3339Nano, creStr)
		res.cycles = append(res.cycles, c)
	}
	phxRows.Close()

	return res, nil
}

func inferUnderlying(sym string) string {
	for i := 0; i < len(sym); i++ {
		if sym[i] >= '0' && sym[i] <= '9' {
			return sym[:i]
		}
	}
	return sym
}

func calcDTEs(openedAt time.Time, expiry string) (calDTE, tradingDTE int) {
	if openedAt.IsZero() || expiry == "" {
		return 0, 0
	}
	exp, err := time.ParseInLocation("2006-01-02", expiry, clock.IST)
	if err != nil {
		return 0, 0
	}
	ist := openedAt.In(clock.IST)
	openDay := time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, clock.IST)
	calDTE = int(math.Round(exp.Sub(openDay).Hours() / 24))
	if calDTE < 0 {
		calDTE = 0
	}
	tradingDTE = risk.TradingDaysToExpiry(openedAt, expiry)
	return calDTE, tradingDTE
}

func seriesMaxDD(vals []float64) float64 {
	cum := 0.0
	peak := 0.0
	maxDD := 0.0
	for _, v := range vals {
		cum += v
		if cum > peak {
			peak = cum
		}
		if dd := peak - cum; dd > maxDD {
			maxDD = dd
		}
	}
	return maxDD
}

func fmtINR(v float64) string {
	if v < 0 {
		return fmt.Sprintf("-₹%.2f", -v)
	}
	return fmt.Sprintf("₹%.2f", v)
}

func renderMarkdown(settingsSrc string, cfg models.Settings, results []monthResult) string {
	var b strings.Builder
	b.WriteString("# KiteEdge Universe Auto-Scan Replay Diagnostic Report\n\n")
	b.WriteString(fmt.Sprintf("Generated: `%s` • AI Mode: `mock` • Product: `NRML` • Scanner: `enabled` • Replay Scope: `universe` (cached candles in `data/candles_cache/`)\n\n", time.Now().In(clock.IST).Format("2006-01-02 15:04:05 IST")))

	// 1. Active Settings Used
	b.WriteString("## 1. Active Settings Used\n\n")
	b.WriteString(fmt.Sprintf("Source: `%s` (overrides applied only in temp sandbox: `ai_mode=mock`, `default_product=NRML`, `scanner_enabled=true`, `selection_mode=AUTO`, `allow_live=false`; API keys stripped).\n\n", settingsSrc))
	b.WriteString("| Setting | Value |\n| :--- | :--- |\n")
	b.WriteString(fmt.Sprintf("| `margin_capital_inr` | `%s` |\n", fmtINR(cfg.MarginCapitalINR)))
	b.WriteString(fmt.Sprintf("| `max_daily_loss_inr` (MIS) / `nrml_max_daily_loss_inr` (NRML) | `%s` / `%s` |\n", fmtINR(cfg.MaxDailyLossINR), fmtINR(cfg.NRMLMaxDailyLossINR)))
	b.WriteString(fmt.Sprintf("| `phoenix_max_cycle_loss_inr` | `%s` |\n", fmtINR(cfg.PhoenixMaxCycleLossINR)))
	b.WriteString(fmt.Sprintf("| `entry_start_hhmm` / `max_cheap_spread_pts` / `min_option_ltp` | `%s` / `₹%.2f` / `₹%.2f` |\n", cfg.EntryStartHHMM, cfg.MaxCheapSpreadPts, cfg.MinOptionLTP))
	b.WriteString(fmt.Sprintf("| `phoenix_min_trigger_loss_inr` / `p5_comb_sl_pct` / `max_single_debit_pct` | `%s` / `%.0f%%` / `%.0f%%` |\n", fmtINR(cfg.PhoenixMinTriggerLossINR), cfg.P5CombSLPct, cfg.MaxSingleDebitPct))
	b.WriteString(fmt.Sprintf("| `default_product` | `%s` |\n", cfg.DefaultProduct))
	stratKeys := make([]string, 0, len(cfg.EnabledStrategies))
	for k := range cfg.EnabledStrategies {
		stratKeys = append(stratKeys, k)
	}
	sort.Strings(stratKeys)
	enabledParts := make([]string, 0, len(stratKeys))
	for _, k := range stratKeys {
		enabledParts = append(enabledParts, fmt.Sprintf("%s=%v", k, cfg.EnabledStrategies[k]))
	}
	b.WriteString(fmt.Sprintf("| `enabled_strategies` | `%s` |\n", strings.Join(enabledParts, ", ")))
	b.WriteString(fmt.Sprintf("| `base_lots` / `max_lots` | `%d` / `%d` |\n", cfg.BaseLots, cfg.MaxLots))
	b.WriteString(fmt.Sprintf("| `max_concurrent_baskets` | `%d` |\n", cfg.MaxConcurrentBaskets))
	b.WriteString(fmt.Sprintf("| `min_scanner_score` | `%d` |\n", cfg.MinScannerScore))
	b.WriteString(fmt.Sprintf("| `max_entries_per_day` / `reentry_cooldown_min` | `%d` / `%dm` |\n", cfg.MaxEntriesPerDay, cfg.ReentryCooldownMin))
	b.WriteString(fmt.Sprintf("| `max_daily_orders` | `%d` |\n", cfg.MaxDailyOrders))
	b.WriteString(fmt.Sprintf("| `slippage_pts` | `%.2f` |\n", cfg.SlippagePts))
	b.WriteString(fmt.Sprintf("| `expiry_mode` / `nrml_min_dte_exit` | `%s` / `%d` |\n", cfg.ExpiryMode, cfg.NRMLMinDTEExit))
	b.WriteString(fmt.Sprintf("| `stock_long_exit_e_day` / `stock_short_exit_e_day` | `E-%d` / `E-%d` |\n", cfg.StockLongExitEDay, cfg.StockShortExitEDay))
	b.WriteString(fmt.Sprintf("| `replay_auto_unlock_next_day` | `%v` |\n", cfg.ReplayAutoUnlockNextDay))
	b.WriteString(fmt.Sprintf("| `fno_ban_list` | `%v` |\n\n", cfg.FnOBanList))

	// Data provenance per month
	b.WriteString("### Loaded Universe Candle Sources\n\n")
	for _, r := range results {
		syms := make([]string, 0, len(r.sources))
		for s := range r.sources {
			syms = append(syms, s)
		}
		sort.Strings(syms)
		parts := make([]string, 0, len(syms))
		for _, s := range syms {
			parts = append(parts, fmt.Sprintf("%s:%s", s, r.sources[s]))
		}
		b.WriteString(fmt.Sprintf("- **%s** (`%s → %s`, %s, %d equity points, KillSwitch=%v): `%s`\n",
			r.mRange.label, r.mRange.from, r.mRange.to, r.duration.Round(time.Millisecond), len(r.equityCurve), r.killTripped, strings.Join(parts, ", ")))
	}
	b.WriteString("\n")

	// 2. Monthly Summary Table
	b.WriteString("## 2. Monthly Summary Table\n\n")
	b.WriteString("Per `(Month, Strategy, Underlying)` rows compute Max Drawdown across that slice's closed-basket cumulative Net P&L curve; **MONTH TOTAL** rows use exact mark-to-market Max Drawdown from `equity_curve` (and show open unrealized MTM separately if any legs remained open at period end).\n\n")
	b.WriteString("| Month | Strategy | Underlying | Baskets | Win Rate % | Gross P&L | Charges | Net P&L | Max Drawdown |\n")
	b.WriteString("| :--- | :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: |\n")

	type grpKey struct {
		month, strat, und string
	}
	for _, r := range results {
		agg := make(map[grpKey][]basketSummary)
		for _, bk := range r.baskets {
			k := grpKey{month: bk.month, strat: bk.strategy, und: bk.underlying}
			agg[k] = append(agg[k], bk)
		}
		keys := make([]grpKey, 0, len(agg))
		for k := range agg {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].strat != keys[j].strat {
				return keys[i].strat < keys[j].strat
			}
			return keys[i].und < keys[j].und
		})
		monthWins := 0
		for _, k := range keys {
			list := agg[k]
			wins := 0
			gross, ch, net := 0.0, 0.0, 0.0
			pnlSeq := make([]float64, 0, len(list))
			for _, bk := range list {
				if bk.netPnL > 0 {
					wins++
					monthWins++
				}
				gross += bk.grossPnL
				ch += bk.charges
				net += bk.netPnL
				pnlSeq = append(pnlSeq, bk.netPnL)
			}
			wr := float64(wins) / float64(len(list)) * 100.0
			b.WriteString(fmt.Sprintf("| %s | %s | %s | %d | %.1f%% | %s | %s | %s | %s |\n",
				k.month, k.strat, k.und, len(list), wr, fmtINR(gross), fmtINR(ch), fmtINR(net), fmtINR(seriesMaxDD(pnlSeq))))
		}
		mWR := 0.0
		if len(r.baskets) > 0 {
			mWR = float64(monthWins) / float64(len(r.baskets)) * 100.0
		}
		openSuffix := ""
		if len(r.openLegs) > 0 {
			openSuffix = fmt.Sprintf(" (+%d open leg(s), unreal %s)", len(r.openLegs), fmtINR(r.unrealized))
		}
		b.WriteString(fmt.Sprintf("| **%s** | **TOTAL** | *All%s* | **%d** | **%.1f%%** | **%s** | **%s** | **%s** | **%s** |\n",
			r.mRange.label, openSuffix, len(r.baskets), mWR, fmtINR(r.grossTotal), fmtINR(r.chargeTotal), fmtINR(r.netTotal), fmtINR(r.maxDD)))
	}
	b.WriteString("\n")

	// 3. Basket-by-Basket Trade Log Table
	b.WriteString("## 3. Basket-by-Basket Trade Log\n\n")
	b.WriteString("| Entry Date/Time (IST) | Underlying | Expiry | DTE / TradingDTE | Strategy | Product | Exit Date/Time (IST) | Exit Reason | Net P&L |\n")
	b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | ---: |\n")
	totalBaskets := 0
	for _, r := range results {
		for _, bk := range r.baskets {
			totalBaskets++
			entryStr := "-"
			if !bk.entryTime.IsZero() {
				entryStr = bk.entryTime.In(clock.IST).Format("2006-01-02 15:04")
			}
			exitStr := "-"
			if !bk.exitTime.IsZero() {
				exitStr = bk.exitTime.In(clock.IST).Format("2006-01-02 15:04")
			}
			stratLabel := bk.strategy
			if bk.phoenixRound > 0 {
				stratLabel = fmt.Sprintf("%s (R%d)", bk.strategy, bk.phoenixRound)
			}
			expStr := bk.expiry
			if expStr == "" {
				expStr = "-"
			}
			b.WriteString(fmt.Sprintf("| %s | %s | %s | %dd / E-%d | %s | %s | %s | %s | %s |\n",
				entryStr, bk.underlying, expStr, bk.dteEntry, bk.tdteEntry, stratLabel, bk.product, exitStr,
				strings.Join(bk.exitReasons, ", "), fmtINR(bk.netPnL)))
		}
	}
	if totalBaskets == 0 {
		b.WriteString("| *(none)* | - | - | - | - | - | - | - | ₹0.00 |\n")
	}
	b.WriteString("\n")

	// Note any legs still open at period ends
	hasOpen := false
	for _, r := range results {
		if len(r.openLegs) > 0 {
			hasOpen = true
			break
		}
	}
	if hasOpen {
		b.WriteString("### Open Legs Remaining at Month-End\n\n")
		b.WriteString("| Month | Group | Strategy | Underlying | Symbol | Side | Qty | Expiry | Status | Unrealized P&L |\n")
		b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- | ---: | :--- | :--- | ---: |\n")
		for _, r := range results {
			for _, ol := range r.openLegs {
				b.WriteString(fmt.Sprintf("| %s | `%s` | %s | %s | `%s` | %s | %d | %s | %s | %s |\n",
					r.mRange.label, ol.groupID, ol.strategy, ol.underlying, ol.tradingsym, ol.side, ol.qty, ol.expiry, ol.status, fmtINR(ol.unrealized)))
			}
		}
		b.WriteString("\n")
	}

	// 4. Top 15 Most Frequent Event Log Message Patterns
	b.WriteString("## 4. Top 15 Most Frequent Event Log Message Patterns\n\n")
	type patStat struct {
		pattern string
		count   int
		sample  string
	}
	patMap := make(map[string]*patStat)
	totalEvents := 0
	for _, r := range results {
		totalEvents += len(r.events)
		for _, ev := range r.events {
			pat := normalizeEventPattern(ev.category, ev.message)
			st, ok := patMap[pat]
			if !ok {
				st = &patStat{pattern: pat, sample: ev.message}
				patMap[pat] = st
			}
			st.count++
		}
	}
	stats := make([]patStat, 0, len(patMap))
	for _, s := range patMap {
		stats = append(stats, *s)
	}
	sort.Slice(stats, func(i, j int) bool {
		if stats[i].count != stats[j].count {
			return stats[i].count > stats[j].count
		}
		return stats[i].pattern < stats[j].pattern
	})
	if len(stats) > 15 {
		stats = stats[:15]
	}
	b.WriteString(fmt.Sprintf("Total events across all 3 months: **%d** (`%d` unique normalized patterns).\n\n", totalEvents, len(patMap)))
	b.WriteString("| Rank | Count | Share % | Normalized Pattern | Sample Message |\n")
	b.WriteString("| ---: | ---: | ---: | :--- | :--- |\n")
	for i, s := range stats {
		share := 0.0
		if totalEvents > 0 {
			share = float64(s.count) / float64(totalEvents) * 100.0
		}
		sample := strings.ReplaceAll(s.sample, "|", "\\|")
		pat := strings.ReplaceAll(s.pattern, "|", "\\|")
		if len(sample) > 120 {
			sample = sample[:117] + "..."
		}
		b.WriteString(fmt.Sprintf("| %d | %d | %.1f%% | `%s` | %s |\n", i+1, s.count, share, pat, sample))
	}
	b.WriteString("\n")

	// 5. Phoenix Cycle Outcomes
	b.WriteString("## 5. Phoenix Cycle Outcomes\n\n")
	allCycles := 0
	roundsSum := 0
	statusCounts := make(map[string]int)
	for _, r := range results {
		allCycles += len(r.cycles)
		for _, c := range r.cycles {
			roundsSum += c.RoundCurrent
			statusCounts[c.Status]++
		}
	}
	b.WriteString(fmt.Sprintf("- **Cycles Opened:** `%d`\n", allCycles))
	b.WriteString(fmt.Sprintf("- **Total Recovery Rounds Triggered:** `%d`\n", roundsSum))
	b.WriteString(fmt.Sprintf("- **Recovered (`RECOVERED`):** `%d`\n", statusCounts["RECOVERED"]))
	b.WriteString(fmt.Sprintf("- **Closed Profit (`CLOSED_PROFIT`):** `%d`\n", statusCounts["CLOSED_PROFIT"]))
	b.WriteString(fmt.Sprintf("- **Exhausted (`EXHAUSTED`):** `%d`\n", statusCounts["EXHAUSTED"]))
	b.WriteString(fmt.Sprintf("- **Still Waiting / Open (`WAITING_NEXT_DTE` / `BASE_OPEN` / `RECOVERY_OPEN`):** `%d` / `%d` / `%d`\n\n",
		statusCounts["WAITING_NEXT_DTE"], statusCounts["BASE_OPEN"], statusCounts["RECOVERY_OPEN"]))

	if allCycles > 0 {
		b.WriteString("| Month | Cycle ID | Strategy | Underlying | Status | Round / Planned / Orig | Cum Loss | Budget Max | Last Expiry |\n")
		b.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- | ---: | ---: | :--- |\n")
		for _, r := range results {
			for _, c := range r.cycles {
				b.WriteString(fmt.Sprintf("| %s | `%s` | %s | %s | `%s` | %d / %d / %d | %s | %s | %s |\n",
					r.mRange.label, c.CycleID, c.Strategy, c.Underlying, c.Status,
					c.RoundCurrent, c.RoundMaxPlanned, c.RoundMaxOriginal,
					fmtINR(c.CumulativeLoss), fmtINR(c.BudgetedMaxLoss), c.LastExpiry))
			}
		}
	} else {
		b.WriteString("*No Phoenix cycles were opened in these 3 replay windows.*\n")
	}
	b.WriteString("\n")

	return b.String()
}
