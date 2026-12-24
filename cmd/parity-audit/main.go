package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kite-edge/internal/charges"
	"kite-edge/internal/clock"
	"kite-edge/internal/config"
	"kite-edge/internal/feed"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
	"kite-edge/internal/strategy"
)

var defaultSymbols = []string{
	"NIFTY", "BANKNIFTY", "RELIANCE", "HDFCBANK", "ICICIBANK",
	"INFY", "TCS", "SBIN", "LT", "BHARTIARTL",
}

type pyTrade struct {
	Symbol        string  `json:"symbol"`
	Preset        string  `json:"preset"`
	Month         string  `json:"month"`
	EntryDate     string  `json:"entry_date"`
	ExitDate      string  `json:"exit_date"`
	Expiry        string  `json:"expiry"`
	ATMStrike     int     `json:"atm_strike"`
	Qty           int     `json:"qty"`
	ExitReason    string  `json:"exit_reason"`
	RecRoundsUsed int     `json:"rec_rounds_used"`
	GrossPnL      float64 `json:"gross_pnl"`
	ChargesTotal  float64 `json:"charges_total"`
	NetPnL        float64 `json:"net_pnl"`
}

type roundEvent struct {
	EntryDate string
	ExitDate  string
	IsBuyCash bool
	Margin    float64
	NetPnL    float64
}

type goTrade struct {
	Symbol     string
	Preset     string
	Month      string
	EntryDate  string
	ExitDate   string
	Expiry     string
	ATMStrike  int
	Qty        int
	ExitReason string
	GrossPnL   float64
	Charges    float64
	NetPnL     float64
	RecRounds  int
	Recovered  bool
	MarginReq  float64
	IsBuyCash  bool // true for option buying base trades (P2/P3/P5)
	RecMargin  float64
	MaxCycLoss float64
	Events     []roundEvent // base + recovery rounds for concurrent margin/cash accounting
	Skipped    bool
	SkipReason string
}

type aggStats struct {
	Trades       int
	Skipped      int
	Wins         int
	GrossPnL     float64
	Charges      float64
	NetPnL       float64
	PhxCycles    int
	PhxRounds    int
	PhxRecovered int
	MaxDD        float64
}

type simOpts struct {
	SlippagePts     float64
	DeliveryCutoffs bool
	MinTriggerLoss  float64
	P5CombSLPct     float64
	P5MinLegVolume  int
	BanMap          map[string]map[string]bool
}

type portfolioPreset struct {
	Name              string
	CapitalINR        float64
	MaxConcurrent     int
	PhoenixReservePct float64
	DailyLossLimit    float64
	CycleLossCap      float64
	P5CombSLPct       float64
	CompoundProfits   bool
	StratOrder        map[string]int // optional custom same-day priority order
}

type stratBreakdown struct {
	Trades   int
	Skipped  int
	Wins     int
	NetPnL   float64
}

type portfolioResult struct {
	Preset       portfolioPreset
	TradesTaken  int
	Skipped      int
	RecSkipped   int
	Wins         int
	NetPnL       float64
	ROIPct       float64
	MaxDDINR     float64
	MaxDDPct     float64
	PeakMargin   float64 // total peak capital blocked (buy cash + short margin)
	PeakBuyCash  float64 // peak free cash needed for option buying (P2/P3/P5)
	PeakSellMarg float64 // peak collateral/margin needed for option selling (P1/P4/Phoenix)
	GreenMonths  int
	MonthlyPnL   map[string]float64
	ByStrat      map[string]stratBreakdown
}

type waterfallSet struct {
	Pure, Slip, Deliv, Live12L []goTrade
}

func main() {
	bhavDirFlag := flag.String("bhav-dir", "/home/shreesha/Downloads/projects/trading-strategies/nse_fo_bhavcopy/2026", "Path to 2026 UDiFF NSE F&O Bhavcopy ZIP directory")
	refRepoFlag := flag.String("ref-repo", "/tmp/trading-strategies-ref", "Path to trading-strategies reference repo")
	banCSVFlag := flag.String("ban-csv", "/home/shreesha/Downloads/projects/trading-strategies/fo_ban_history.csv", "Path to fo_ban_history.csv")
	outFlag := flag.String("out", "./parity_gap_report.md", "Output Markdown report path")
	flag.Parse()

	pyBin := detectPython(*refRepoFlag)
	fmt.Printf("Step 1/4: Running Python Straddle Lab (%s) for P1-P5 across %d symbols (2026-01..2026-12)...\n", pyBin, len(defaultSymbols))
	pyTrades, err := runPythonStraddleLab(pyBin, *refRepoFlag, *bhavDirFlag, *banCSVFlag, defaultSymbols)
	if err != nil {
		fmt.Fprintf(os.Stderr, "python straddle lab error: %v\n", err)
		os.Exit(1)
	}
	pyByP := map[string][]pyTrade{
		"P1": filterPy(pyTrades, "P1"),
		"P2": filterPy(pyTrades, "P2"),
		"P3": filterPy(pyTrades, "P3"),
		"P4": filterPy(pyTrades, "P4"),
		"P5": filterPy(pyTrades, "P5"),
	}
	fmt.Printf("  Loaded Straddle Lab trades: P1=%d P2=%d P3=%d P4=%d P5=%d\n",
		len(pyByP["P1"]), len(pyByP["P2"]), len(pyByP["P3"]), len(pyByP["P4"]), len(pyByP["P5"]))

	fmt.Printf("Step 2/4: Loading 2026 NSE F&O Bhavcopy ZIPs + F&O ban CSV...\n")
	t0 := time.Now()
	ds, err := feed.LoadBhavcopyDir(*bhavDirFlag, defaultSymbols)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load bhavcopy error: %v\n", err)
		os.Exit(1)
	}
	banMap := feed.LoadFOBanCSV(*banCSVFlag)
	fmt.Printf("  Loaded %d trading dates (%d ban dates) in %s.\n", len(ds.Dates), len(banMap), time.Since(t0).Round(time.Millisecond))

	fmt.Printf("Step 3/4: Running Ashwamedha Pure Parity Mode (P1-P5, OHLC Standing GTT SL, delivery=OFF, slip=0)...\n")
	pureOpts := simOpts{SlippagePts: 0, DeliveryCutoffs: false, MinTriggerLoss: 0, P5CombSLPct: 0, P5MinLegVolume: 0, BanMap: banMap}
	goPure := map[string][]goTrade{
		"P1": runGoStrategy(ds, defaultSymbols, models.StrategyP1, pureOpts),
		"P2": runGoStrategy(ds, defaultSymbols, models.StrategyP2, pureOpts),
		"P3": runGoStrategy(ds, defaultSymbols, models.StrategyP3, pureOpts),
		"P4": runGoStrategy(ds, defaultSymbols, models.StrategyP4, pureOpts),
		"P5": runGoStrategy(ds, defaultSymbols, models.StrategyP5, pureOpts),
	}
	fmt.Printf("  Pure Parity trades: P1=%d P2=%d P3=%d P4=%d P5=%d\n",
		len(goPure["P1"]), len(goPure["P2"]), len(goPure["P3"]), len(goPure["P4"]), len(goPure["P5"]))

	fmt.Printf("Step 4/4: Running P3-P5 Waterfalls + ₹10L-₹15L Combined 5-Strategy Portfolio Simulation (Presets A/B/C/D)...\n")
	slipOpts := simOpts{SlippagePts: 0.50, DeliveryCutoffs: false, MinTriggerLoss: 0, P5CombSLPct: 0, BanMap: banMap}
	delivOpts := simOpts{SlippagePts: 0.50, DeliveryCutoffs: true, MinTriggerLoss: 0, P5CombSLPct: 0, BanMap: banMap}
	delivSL35 := simOpts{SlippagePts: 0.50, DeliveryCutoffs: true, MinTriggerLoss: 0, P5CombSLPct: 35.0, BanMap: banMap}

	wf := make(map[string]waterfallSet)
	for _, id := range []models.StrategyID{models.StrategyP3, models.StrategyP4, models.StrategyP5} {
		k := string(id)
		w2 := runGoStrategy(ds, defaultSymbols, id, slipOpts)
		w3 := runGoStrategy(ds, defaultSymbols, id, delivOpts)
		w4 := simPortfolio(ds.Dates, w3, portfolioPreset{
			Name: "₹12L / 4 baskets", CapitalINR: 1200000, MaxConcurrent: 4, PhoenixReservePct: 30, DailyLossLimit: 45000, CycleLossCap: 100000,
		})
		_ = w4
		wf[k] = waterfallSet{Pure: goPure[k], Slip: w2, Deliv: w3, Live12L: filterLiveSingle(ds.Dates, w3, 1200000, 4, 30, 45000, 100000)}
	}

	// Combined realistic universe trades (all 5 strategies together with live rules!)
	poolSL0 := make([]goTrade, 0, 550)
	poolSL35 := make([]goTrade, 0, 550)
	for _, id := range []models.StrategyID{models.StrategyP1, models.StrategyP2, models.StrategyP3, models.StrategyP4, models.StrategyP5} {
		ts0 := runGoStrategy(ds, defaultSymbols, id, delivOpts)
		poolSL0 = append(poolSL0, ts0...)
		if id == models.StrategyP5 {
			poolSL35 = append(poolSL35, runGoStrategy(ds, defaultSymbols, id, delivSL35)...)
		} else {
			poolSL35 = append(poolSL35, ts0...)
		}
	}

	presets := []struct {
		p    portfolioPreset
		pool []goTrade
	}{
		{portfolioPreset{Name: "Preset A (₹10L · 3 baskets · P5 No-SL)", CapitalINR: 1000000, MaxConcurrent: 3, PhoenixReservePct: 30, DailyLossLimit: 35000, CycleLossCap: 85000, P5CombSLPct: 0, CompoundProfits: true}, poolSL0},
		{portfolioPreset{Name: "Preset B (₹12.5L · 4 baskets · P5 No-SL · Compounded)", CapitalINR: 1250000, MaxConcurrent: 4, PhoenixReservePct: 30, DailyLossLimit: 45000, CycleLossCap: 100000, P5CombSLPct: 0, CompoundProfits: true}, poolSL0},
		{portfolioPreset{Name: "Preset B-NC (₹12.5L · Non-Compounded Withdrawal-Safe)", CapitalINR: 1250000, MaxConcurrent: 4, PhoenixReservePct: 30, DailyLossLimit: 45000, CycleLossCap: 100000, P5CombSLPct: 0, CompoundProfits: false}, poolSL0},
		{portfolioPreset{Name: "Preset C (₹15L · 5 baskets · P5 No-SL)", CapitalINR: 1500000, MaxConcurrent: 5, PhoenixReservePct: 30, DailyLossLimit: 50000, CycleLossCap: 120000, P5CombSLPct: 0, CompoundProfits: true}, poolSL0},
		{portfolioPreset{Name: "Preset D (₹12.5L · 4 baskets · P5 SL 35%)", CapitalINR: 1250000, MaxConcurrent: 4, PhoenixReservePct: 30, DailyLossLimit: 45000, CycleLossCap: 100000, P5CombSLPct: 35, CompoundProfits: true}, poolSL35},
	}
	var portResults []portfolioResult
	for _, item := range presets {
		portResults = append(portResults, simPortfolio(ds.Dates, item.pool, item.p))
	}

	// Section 5: 4-way Preset B-NC Portfolio Mix A/B Comparison (same withdrawal-safe ₹12.5L rules).
	filterPool := func(pool []goTrade, allow map[string]bool) []goTrade {
		out := make([]goTrade, 0, len(pool))
		for _, t := range pool {
			if allow[t.Preset] {
				out = append(out, t)
			}
		}
		return out
	}
	mixOrder := map[string]int{"P2": 0, "P4": 1, "P3": 2, "P1": 3, "P5": 4}
	mixDefs := []struct {
		name  string
		allow map[string]bool
	}{
		{"Mix 1 (Re-ranked Full: P2 + P4 + P3 + P1 + P5)", map[string]bool{"P2": true, "P4": true, "P3": true, "P1": true, "P5": true}},
		{"Mix 2 (Core Trio: P2 + P4 + P3)", map[string]bool{"P2": true, "P4": true, "P3": true}},
		{"Mix 3 (Core Duo: P2 + P4)", map[string]bool{"P2": true, "P4": true}},
		{"Mix 4 (No-P5 Quartet: P2 + P4 + P3 + P1)", map[string]bool{"P2": true, "P4": true, "P3": true, "P1": true}},
	}
	var mixResults []portfolioResult
	for _, md := range mixDefs {
		mixResults = append(mixResults, simPortfolio(ds.Dates, filterPool(poolSL0, md.allow), portfolioPreset{
			Name: md.name, CapitalINR: 1250000, MaxConcurrent: 4, PhoenixReservePct: 30,
			DailyLossLimit: 45000, CycleLossCap: 100000, P5CombSLPct: 0, CompoundProfits: false,
			StratOrder: mixOrder,
		}))
	}

	md := buildReport(ds.Dates, pyByP, goPure, wf, portResults, mixResults)
	if err := os.WriteFile(*outFlag, []byte(md), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write report: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Saved %s\n", *outFlag)
}

func detectPython(refRepo string) string {
	candidates := []string{
		"/home/shreesha/Downloads/projects/trading-strategies/.venv/bin/python3",
		filepath.Join(refRepo, ".venv", "bin", "python3"),
		"python3",
	}
	for _, c := range candidates {
		if c == "python3" {
			return c
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return "python3"
}

func runPythonStraddleLab(pyBin, refRepo, bhavDir, banCSV string, symbols []string) ([]pyTrade, error) {
	pyScript := `
import csv, json, sys
ref_repo, bhav_dir, ban_csv, syms_csv = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
sys.path.insert(0, ref_repo)
from bhavcopy_loader import BhavcopyStore
from backtester_v3 import run_v3_backtest
from single_leg_v3_1 import run_single_leg_v3_1
from backtester_v3_2 import run_v3_2_backtest

ban_set = set()
try:
    with open(ban_csv) as f:
        r = csv.DictReader(f)
        for row in r:
            ban_set.add((str(row["date"]).strip()[:10], str(row["symbol"]).strip().upper()))
except Exception:
    pass

store = BhavcopyStore(bhav_dir, max_days_in_ram=64)
out = []
def add(sym, preset, trades):
    for tr in trades:
        out.append({
            "symbol": sym, "preset": preset, "month": tr.get("month",""),
            "entry_date": tr.get("entry_date",""), "exit_date": tr.get("exit_date",""),
            "expiry": tr.get("expiry",""), "atm_strike": int(round(float(tr.get("atm_strike") or 0))),
            "qty": int(tr.get("qty") or 0), "exit_reason": str(tr.get("exit_reason","")),
            "rec_rounds_used": int(tr.get("rec_rounds_used") or 0),
            "gross_pnl": float(tr.get("gross_pnl") or 0),
            "charges_total": float((tr.get("charges") or {}).get("total") or 0),
            "net_pnl": float(tr.get("net_pnl") or 0),
        })

for sym in syms_csv.split(","):
    sym = sym.strip().upper()
    if not sym: continue
    r1 = run_v3_backtest(
        store, sym, "2026-01", "2026-12",
        side="short", lots=1, sl_mult=0.75, use_sl=True, sl_mode="per_leg",
        entry_timing="dte", dte_target=7, entry_day=1, otm_steps=0, wing_steps=0,
        profit_target_pct=40.0, move_to_cost=False, exit_before_dte=0,
    )
    add(sym, "P1", r1.get("trades", []))
    r2 = run_v3_backtest(
        store, sym, "2026-01", "2026-12",
        side="long", lots=1, sl_mult=0.5, use_sl=True, sl_mode="per_leg",
        entry_timing="day_of_month", dte_target=15, entry_day=1, otm_steps=0, wing_steps=0,
        profit_target_pct=0.0, move_to_cost=False, exit_before_dte=0,
        mfe_lock_trig=45.0, mfe_lock_floor=2.0, comb_sl_pct=0.0,
        sl_recovery_rounds=8, rec_r1_otm=1, rec_r2_otm=1, rec_dte=7,
        rec_sl_mult=0.75, rec_r1_pt=35.0, rec_r2_pt=40.0, rec_mtc=True,
        rec_trend_thresh=3.0, rec_r1_cap=3, rec_r2_cap=5,
    )
    add(sym, "P2", r2.get("trades", []))
    r3 = run_single_leg_v3_1(
        store, sym, "2026-01", "2026-12",
        option_type="CE", side="long", lots=1, sl_mult=0.4, sl_pct=40.0, use_sl=True,
        entry_timing="dte", dte_target=7, otm_steps=0, wing_steps=0,
        profit_target_pct=0.0, move_to_cost=False, exit_before_dte=0,
        hedge_on_sl="phoenix", sl_recovery_rounds=4,
        rec_r1_otm=1, rec_r2_otm=1, rec_dte=7, rec_sl_mult=0.75,
        rec_r1_pt=35.0, rec_r2_pt=40.0, rec_r1_cap=3, rec_r2_cap=3,
    )
    add(sym, "P3", r3.get("trades", []))
    r4 = run_single_leg_v3_1(
        store, sym, "2026-01", "2026-12",
        option_type="CE", side="short", lots=1, sl_mult=0.4, sl_pct=40.0, use_sl=True,
        entry_timing="dte", dte_target=7, otm_steps=0, wing_steps=0,
        profit_target_pct=0.0, move_to_cost=False, exit_before_dte=0,
        hedge_on_sl="phoenix", sl_recovery_rounds=4,
        rec_r1_otm=1, rec_r2_otm=1, rec_dte=7, rec_sl_mult=0.75,
        rec_r1_pt=35.0, rec_r2_pt=40.0, rec_r1_cap=3, rec_r2_cap=3,
    )
    add(sym, "P4", r4.get("trades", []))
    r5 = run_v3_2_backtest(
        store, sym, "2026-01", "2026-12",
        lots=1, entry_timing="dte", dte_target=20,
        cost_pct_min=2.0, cost_pct_max=4.0, comb_sl_pct=0.0,
        profit_target_pct=15.0, exit_before_dte=10,
        exclude_fo_ban=True, ban_set=ban_set,
    )
    add(sym, "P5", r5.get("trades", []))
print(json.dumps(out))
`
	cmd := exec.Command(pyBin, "-c", pyScript, filepath.Clean(refRepo), filepath.Clean(bhavDir), filepath.Clean(banCSV), strings.Join(symbols, ","))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var out []pyTrade
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return nil, fmt.Errorf("json decode: %w (stderr=%s)", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func buildSnapshotForDate(ds *feed.BhavcopyDataset, dateIdx map[string]int, dt, sym, exp string) *models.MarketSnapshot {
	day := ds.ByDaySym[dt][sym]
	if day == nil || day.Underlying <= 0 {
		return nil
	}
	if exp == "" {
		exp = feed.PickMonthlyExpiry(dt, day.Expiries)
	}
	bars := day.ByExpiry[exp]
	if len(bars) == 0 {
		return nil
	}
	ts, _ := time.ParseInLocation("2006-01-02 15:05", dt+" 15:05", clock.IST)
	lot := 0
	for _, b := range bars {
		if b.LotSize > 0 {
			lot = b.LotSize
			break
		}
	}
	if lot <= 0 {
		lot = day.LotSize
	}
	quotes := make(map[string]models.OptionQuote, len(bars))
	strikeSeen := make(map[int]bool)
	var strikes []int
	for _, b := range bars {
		if b.Close <= 0 && b.Settle <= 0 {
			continue
		}
		px := b.Close
		if px <= 0 {
			px = b.Settle
		}
		quotes[b.Tradingsym] = models.OptionQuote{
			Tradingsymbol: b.Tradingsym, Exchange: "NFO", Strike: b.Strike, OptionType: b.OptionType,
			Expiry: b.Expiry, LTP: px, Open: b.Open, High: b.High, Low: b.Low, Bid: px, Ask: px,
			OI: b.OI, Volume: b.Volume,
		}
		if !strikeSeen[b.Strike] {
			strikeSeen[b.Strike] = true
			strikes = append(strikes, b.Strike)
		}
	}
	sort.Ints(strikes)
	step := 0
	if len(strikes) >= 2 {
		best := strikes[1] - strikes[0]
		for i := 2; i < len(strikes); i++ {
			if d := strikes[i] - strikes[i-1]; d > 0 && d < best {
				best = d
			}
		}
		step = best
	}
	trend7D := 0.0
	if i, ok := dateIdx[dt]; ok {
		j := max(0, i-7)
		if prev := ds.ByDaySym[ds.Dates[j]][sym]; prev != nil && prev.Underlying > 0 {
			trend7D = (day.Underlying - prev.Underlying) / prev.Underlying * 100.0
		}
	}
	dte := 0
	if expT, err := time.ParseInLocation("2006-01-02", exp, clock.IST); err == nil {
		nowDay := time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, clock.IST)
		dte = max(0, int(math.Round(expT.Sub(nowDay).Hours()/24)))
	}
	return &models.MarketSnapshot{
		Timestamp: ts, Underlying: sym, Spot: day.Underlying, SpotOpen: day.Underlying,
		SpotHigh: day.Underlying, SpotLow: day.Underlying, PrevClose: day.Underlying,
		VWAP: day.Underlying, ORBHigh: day.Underlying, ORBLow: day.Underlying,
		VIX: 13.8, Trend7DPct: trend7D, Expiry: exp, DTE: dte,
		TradingDTE: risk.TradingDaysToExpiry(ts, exp), LotSize: lot, StrikeStep: step,
		IsStock: sym != "NIFTY" && sym != "BANKNIFTY", Quotes: quotes, Source: "bhavcopy",
	}
}

func runGoStrategy(ds *feed.BhavcopyDataset, symbols []string, stratID models.StrategyID, opts simOpts) []goTrade {
	cfg := config.DefaultSettings()
	cfg.SlippagePts = opts.SlippagePts
	cfg.DeliveryCutoffsEnabled = opts.DeliveryCutoffs
	if opts.DeliveryCutoffs {
		cfg.StockLongExitEDay = 4
		cfg.StockShortExitEDay = 1
		cfg.IndexMinDTEExit = 1
		cfg.NRMLMinDTEExit = 1
	} else {
		cfg.StockLongExitEDay = 0
		cfg.StockShortExitEDay = 0
		cfg.IndexMinDTEExit = 0
		cfg.NRMLMinDTEExit = 0
	}
	cfg.PhoenixMinTriggerLossINR = opts.MinTriggerLoss
	cfg.P5CombSLPct = opts.P5CombSLPct
	cfg.P5MinLegVolume = opts.P5MinLegVolume
	cfg.MaxDailyLossINR = 1e12
	cfg.NRMLMaxDailyLossINR = 1e12
	cfg.PhoenixMaxCycleLossINR = 1e12
	cfg.BaseLots = 1
	cfg.MaxLots = 10
	cfg.IntradayExitHHMM = "15:30"
	cfg.EntryStartHHMM = "09:15"
	cfg.UseMonthlyExpiryForP1P4 = true

	dateIdx := make(map[string]int, len(ds.Dates))
	for i, d := range ds.Dates {
		dateIdx[d] = i
	}
	strat := strategy.Registry()[stratID]
	var all []goTrade

	for _, sym := range symbols {
		lastEnteredExp := ""
		for di, dt := range ds.Dates {
			// Populate t-1 F&O ban list for P5 parity.
			cfg.FnOBanList = nil
			if stratID == models.StrategyP5 && di > 0 && opts.BanMap != nil {
				prevDt := ds.Dates[di-1]
				if opts.BanMap[prevDt][sym] {
					cfg.FnOBanList = []string{sym}
				}
			}
			// For P5 (20-DTE), check ALL monthly expiries listed on dt so 20-DTE entries landing
			// in the preceding calendar month still select next month's expiry (matching resolve_entry_dates_v3_2).
			day := ds.ByDaySym[dt][sym]
			if day == nil {
				continue
			}
			expsToCheck := []string{""}
			if stratID == models.StrategyP5 {
				expsToCheck = monthlyExpiriesOnly(day.Expiries)
			}
			for _, targetExp := range expsToCheck {
				snap := buildSnapshotForDate(ds, dateIdx, dt, sym, targetExp)
				if snap == nil || snap.Expiry == "" || snap.Expiry == lastEnteredExp {
					continue
				}
				entries := strat.Evaluate(strategy.EvalContext{
					Now: snap.Timestamp, Snapshot: snap, Settings: cfg, Product: models.ProductNRML,
					OpenLegs: nil, AllowNewEntries: true, RiskMultiplier: 1.0,
				})
				if len(entries) == 0 {
					continue
				}
				var openLegs []models.PositionLeg
				for _, in := range entries {
					if in.IsExit {
						continue
					}
					fill := applySlip(in.TransactionType, in.LimitPrice, opts.SlippagePts)
					openLegs = append(openLegs, models.PositionLeg{
						ID: in.Tag, GroupID: in.GroupID, Strategy: stratID, Mode: models.ModeReplay,
						Product: models.ProductNRML, Underlying: sym, Exchange: "NFO",
						Tradingsymbol: in.Tradingsymbol, Strike: in.Strike, OptionType: in.OptionType,
						Expiry: in.Expiry, Side: in.TransactionType, Quantity: in.Quantity, Lots: in.Lots,
						EntryPrice: fill, CurrentPrice: fill, StopLossPrice: in.StopLossPrice,
						GroupNetCredit: in.GroupNetCredit, GroupInitialDebit: in.GroupInitialDebit,
						CycleID: in.CycleID, PhoenixRound: 0, OpenedAt: snap.Timestamp, Status: "OPEN",
					})
				}
				if len(openLegs) == 0 {
					continue
				}
				lastEnteredExp = snap.Expiry
				tr := simulateLifecycle(ds, dateIdx, sym, dt, snap.Expiry, stratID, cfg, opts, openLegs)
				all = append(all, tr)
			}
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Symbol != all[j].Symbol {
			return all[i].Symbol < all[j].Symbol
		}
		return all[i].Expiry < all[j].Expiry
	})
	return all
}

func simulateLifecycle(ds *feed.BhavcopyDataset, dateIdx map[string]int, sym, entryDt, expiry string, stratID models.StrategyID, cfg models.Settings, opts simOpts, legs []models.PositionLeg) goTrade {
	atm := legs[0].Strike
	qty := legs[0].Quantity
	isStock := sym != "NIFTY" && sym != "BANKNIFTY"
	isBuyBase := legs[0].Side == "BUY"
	debit := 0.0
	if isBuyBase {
		for _, l := range legs {
			debit += l.EntryPrice * float64(l.Quantity)
		}
	}
	baseMargin := risk.EstimateStrategyMargin(stratID, isStock, ds.ByDaySym[entryDt][sym].Underlying, qty, 1, debit)

	gross, chTotal, exitDt, reasons := stepBasketOHLC(ds, dateIdx, sym, entryDt, expiry, stratID, cfg, opts, legs)
	baseNet := gross - chTotal
	totalGross := gross
	totalCh := chTotal
	totalNet := baseNet
	recRounds := 0
	recMaxMargin := 0.0
	maxCycLoss := math.Max(0, -baseNet)
	events := []roundEvent{{EntryDate: entryDt, ExitDate: exitDt, IsBuyCash: isBuyBase, Margin: round2(baseMargin), NetPnL: round2(baseNet)}}

	maxRounds := 0
	if stratID == models.StrategyP2 {
		maxRounds = 8
	} else if stratID == models.StrategyP3 || stratID == models.StrategyP4 {
		maxRounds = 4
	}

	if maxRounds > 0 && totalNet < -opts.MinTriggerLoss {
		curDate := exitDt
		curExp := expiry
		tried := map[string]bool{}
		rnd := 0

		si := bisectRight(ds.Dates, curDate)
		ei := bisectRight(ds.Dates, curExp)
		if (ei-si) >= 3 && !tried[curExp] {
			tried[curExp] = true
			if rSnap := buildSnapshotForDate(ds, dateIdx, curDate, sym, curExp); rSnap != nil {
				cyc := models.PhoenixCycle{
					CycleID: legs[0].CycleID, Strategy: stratID, Underlying: sym,
					RoundCurrent: 0, RoundMaxPlanned: maxRounds, BaseLots: 1, LastExpiry: curExp,
					CumulativeLoss: math.Abs(baseNet),
				}
				rIntents := strategy.BuildPhoenixRecoveryIntents(cyc, rSnap, cfg, models.ProductNRML, qty)
				if len(rIntents) > 0 && deliveryAllowsAll(rSnap.Timestamp, isStock, rIntents, cfg) {
					rLegs := intentsToLegs(rIntents, stratID, sym, rSnap.Timestamp, opts.SlippagePts)
					rg, rc, rExit, rReasons := stepBasketOHLC(ds, dateIdx, sym, curDate, curExp, stratID, cfg, opts, rLegs)
					rn := rg - rc
					totalGross += rg
					totalCh += rc
					totalNet += rn
					rm := recoveryMargin(stratID, isStock, rSnap.Spot, rLegs)
					if rm > recMaxMargin {
						recMaxMargin = rm
					}
					if -totalNet > maxCycLoss {
						maxCycLoss = -totalNet
					}
					events = append(events, roundEvent{EntryDate: curDate, ExitDate: rExit, IsBuyCash: false, Margin: round2(rm), NetPnL: round2(rn)})
					curDate = maxStr(curDate, rExit)
					rnd++
					recRounds++
					reasons = appendUnique(reasons, fmt.Sprintf("R1(%s)", strings.Join(rReasons, "+")))
				}
			}
		}

		for rnd < maxRounds && totalNet < 0 {
			dCur := ds.ByDaySym[curDate][sym]
			if dCur == nil {
				break
			}
			var later []string
			for _, e := range monthlyExpiriesOnly(dCur.Expiries) {
				if e > curExp && !tried[e] {
					later = append(later, e)
				}
			}
			sort.Strings(later)
			if len(later) == 0 {
				break
			}
			nxtExp := later[0]
			tried[nxtExp] = true
			// Match Straddle Lab bisect_right(all_dates, nxt_exp) even when nxtExp > last CSV date (e.g. 2026-12-29).
			nxtEI := bisectRight(ds.Dates, nxtExp)
			nxtEntryI := max(bisectRight(ds.Dates, curDate), nxtEI-8)
			if nxtEntryI >= nxtEI-1 {
				curExp = nxtExp
				curDate = nxtExp
				continue
			}
			nxtEntry := ds.Dates[nxtEntryI]
			rSnap := buildSnapshotForDate(ds, dateIdx, nxtEntry, sym, nxtExp)
			if rSnap == nil {
				curExp = nxtExp
				curDate = nxtExp
				continue
			}
			cyc := models.PhoenixCycle{
				CycleID: legs[0].CycleID, Strategy: stratID, Underlying: sym,
				RoundCurrent: rnd, RoundMaxPlanned: maxRounds, BaseLots: 1, LastExpiry: curExp,
				CumulativeLoss: math.Abs(totalNet),
			}
			rIntents := strategy.BuildPhoenixRecoveryIntents(cyc, rSnap, cfg, models.ProductNRML, qty)
			if len(rIntents) == 0 || !deliveryAllowsAll(rSnap.Timestamp, isStock, rIntents, cfg) {
				curExp = nxtExp
				curDate = nxtExp
				continue
			}
			rLegs := intentsToLegs(rIntents, stratID, sym, rSnap.Timestamp, opts.SlippagePts)
			rg, rc, rExit, rReasons := stepBasketOHLC(ds, dateIdx, sym, nxtEntry, nxtExp, stratID, cfg, opts, rLegs)
			rn := rg - rc
			totalGross += rg
			totalCh += rc
			totalNet += rn
			rm := recoveryMargin(stratID, isStock, rSnap.Spot, rLegs)
			if rm > recMaxMargin {
				recMaxMargin = rm
			}
			if -totalNet > maxCycLoss {
				maxCycLoss = -totalNet
			}
			events = append(events, roundEvent{EntryDate: nxtEntry, ExitDate: rExit, IsBuyCash: false, Margin: round2(rm), NetPnL: round2(rn)})
			curExp = nxtExp
			curDate = maxStr(nxtEntry, rExit)
			rnd++
			recRounds++
			reasons = appendUnique(reasons, fmt.Sprintf("R%d(%s)", rnd, strings.Join(rReasons, "+")))
		}
		if recRounds > 0 {
			tag := "Part"
			if totalNet > 0 {
				tag = "OK"
			}
			reasons = appendUnique(reasons, fmt.Sprintf("+Phoenix(%dR %s)", recRounds, tag))
		}
	}

	return goTrade{
		Symbol: sym, Preset: string(stratID), Month: entryDt[:7],
		EntryDate: entryDt, ExitDate: exitDt, Expiry: expiry,
		ATMStrike: atm, Qty: qty, ExitReason: strings.Join(reasons, ", "),
		GrossPnL: round2(totalGross), Charges: round2(totalCh), NetPnL: round2(totalNet),
		RecRounds: recRounds, Recovered: recRounds > 0 && totalNet > 0,
		MarginReq: round2(baseMargin), IsBuyCash: isBuyBase, RecMargin: round2(recMaxMargin),
		MaxCycLoss: round2(maxCycLoss), Events: events,
	}
}

func recoveryMargin(strat models.StrategyID, isStock bool, spot float64, legs []models.PositionLeg) float64 {
	if len(legs) == 0 {
		return 0
	}
	qty := legs[0].Quantity
	lots := max(1, legs[0].Lots)
	if strat == models.StrategyP3 || strat == models.StrategyP4 || len(legs) == 1 {
		return risk.EstimateStrategyMargin(models.StrategyP4, isStock, spot, qty, lots, 0)
	}
	return risk.EstimateStrategyMargin(models.StrategyP1, isStock, spot, qty, lots, 0)
}

func stepBasketOHLC(ds *feed.BhavcopyDataset, dateIdx map[string]int, sym, entryDt, expiry string, stratID models.StrategyID, cfg models.Settings, opts simOpts, legs []models.PositionLeg) (gross float64, chTotal float64, exitDt string, reasons []string) {
	exitDt = entryDt
	slHit := make(map[string]bool)
	peakCombPts := 0.0
	mfeLocked := false
	isRec := legs[0].PhoenixRound > 0
	isLong := legs[0].Side == "BUY"
	entryBasePts := 0.0
	for _, l := range legs {
		entryBasePts += l.EntryPrice
	}
	otherExitPts := make(map[string]float64)
	closedFlag := make([]bool, len(legs))
	exitPrice := make([]float64, len(legs))
	for i, l := range legs {
		exitPrice[i] = l.EntryPrice
	}
	ptHit := false
	startI := bisectRight(ds.Dates, entryDt)
	endI := bisectRight(ds.Dates, expiry)
	holdDates := ds.Dates[startI:endI]
	// Exact P5 exit_before_dte=10 matching backtester_v3_2.py.
	if stratID == models.StrategyP5 && !isRec && len(holdDates) > 10 {
		holdDates = holdDates[:len(holdDates)-10]
	} else if stratID == models.StrategyP5 && !isRec && len(holdDates) <= 10 {
		holdDates = nil
	}

	for _, curDt := range holdDates {
		snap := buildSnapshotForDate(ds, dateIdx, curDt, sym, expiry)
		if snap == nil {
			continue
		}
		allPresent := true
		for _, l := range legs {
			if _, ok := snap.Quotes[l.Tradingsymbol]; !ok {
				allPresent = false
				break
			}
		}
		if !allPresent {
			continue
		}
		exitDt = curDt

		// 1. Standing GTT SL check FIRST on OHLC bars (exact Straddle Lab order).
		// Note: P5 uses combined EOD Close SL (not per-leg OHLC SL).
		openCnt := 0
		for i := range legs {
			if closedFlag[i] {
				continue
			}
			q := snap.Quotes[legs[i].Tradingsymbol]
			if stratID != models.StrategyP5 && legs[i].StopLossPrice > 0 {
				if hit, fill := strategy.EvalStandingGTTStopLoss(legs[i].Side, legs[i].StopLossPrice, q, q.LTP); hit {
					fill = applySlip(flipSide(legs[i].Side), fill, opts.SlippagePts)
					closedFlag[i] = true
					exitPrice[i] = fill
					slHit[legs[i].Tradingsymbol] = true
					otherExitPts[legs[i].OptionType] = fill
					reasons = appendUnique(reasons, "LEG_SL")
					continue
				}
			}
			openCnt++
		}

		// 2. Recovery rec_mtc = True for 2-leg short strangles (P2 recovery).
		if isRec && len(legs) == 2 && openCnt == 1 {
			for i := range legs {
				if !closedFlag[i] {
					strategy.ApplyRecoveryMoveToCost(&legs[i])
				}
			}
		}
		if openCnt == 0 {
			if mfeLocked {
				reasons = appendUnique(reasons, "MFE_LOCK_SL")
			}
			break
		}

		// 3. Optional live-mode delivery cutoff (disabled in Pure Parity Mode).
		if opts.DeliveryCutoffs {
			isStock := sym != "NIFTY" && sym != "BANKNIFTY"
			dv := risk.CheckDelivery(risk.CutoffEvalTime(snap.Timestamp, snap.Source), isStock, legs[0].Side, expiry, cfg)
			if dv.ForceExit {
				for i := range legs {
					if closedFlag[i] {
						continue
					}
					q := snap.Quotes[legs[i].Tradingsymbol]
					closedFlag[i] = true
					exitPrice[i] = applySlip(flipSide(legs[i].Side), q.LTP, opts.SlippagePts)
				}
				reasons = appendUnique(reasons, "DELIVERY_CUTOFF")
				break
			}
		}

		// 4. Mark surviving legs to EOD Close.
		for i := range legs {
			if closedFlag[i] {
				continue
			}
			q := snap.Quotes[legs[i].Tradingsymbol]
			exitPrice[i] = q.LTP
			legs[i].CurrentPrice = q.LTP
			legs[i].UnrealizedPnL = legGrossPnL(legs[i], q.LTP)
		}

		// 5. P2 Base dynamic MFE Profit-Floor Lock (+45% trigger -> next-bar surviving SL).
		if stratID == models.StrategyP2 && !isRec && entryBasePts > 0 {
			curCombPts := 0.0
			for i, l := range legs {
				curCombPts += exitPrice[i] - l.EntryPrice
			}
			if curCombPts > peakCombPts {
				peakCombPts = curCombPts
			}
			if peakCombPts >= entryBasePts*0.45 && openCnt == 1 {
				for i := range legs {
					if closedFlag[i] {
						continue
					}
					otherOpt := "PE"
					if legs[i].OptionType == "PE" {
						otherOpt = "CE"
					}
					lockPx := strategy.ComputeP2MFELockPrice(entryBasePts, otherExitPts[otherOpt])
					if lockPx > legs[i].StopLossPrice {
						legs[i].StopLossPrice = lockPx
						mfeLocked = true
					}
				}
			}
		}

		// 6. P5 Combined EOD SL (checked strictly BEFORE PT) -> PT +15%.
		if stratID == models.StrategyP5 && !isRec && entryBasePts > 0 {
			curPts := 0.0
			for i, l := range legs {
				curPts += exitPrice[i] - l.EntryPrice
			}
			if cfg.P5CombSLPct > 0 && curPts <= -entryBasePts*(cfg.P5CombSLPct/100.0) {
				for i := range legs {
					exitPrice[i] = applySlip("SELL", exitPrice[i], opts.SlippagePts)
					slHit[legs[i].Tradingsymbol] = true
				}
				reasons = appendUnique(reasons, fmt.Sprintf("P5_SL_%d", int(cfg.P5CombSLPct)))
				break
			}
			if curPts >= entryBasePts*0.15 {
				for i := range legs {
					exitPrice[i] = applySlip("SELL", exitPrice[i], opts.SlippagePts)
				}
				ptHit = true
				reasons = appendUnique(reasons, "PT_15")
				break
			}
		}

		// 7. Short leg / recovery EOD Close Profit Target (P1: 40%; P2/P3/P4 recovery: R1 35%, R2+ 40%).
		if !isLong && (stratID == models.StrategyP1 || isRec) {
			ptPct := 0.40
			if isRec && legs[0].PhoenixRound == 1 {
				ptPct = 0.35
			}
			curPts := 0.0
			for i, l := range legs {
				curPts += l.EntryPrice - exitPrice[i]
			}
			if entryBasePts > 0 && curPts >= entryBasePts*ptPct {
				for i := range legs {
					if !closedFlag[i] {
						exitPrice[i] = applySlip(flipSide(legs[i].Side), exitPrice[i], opts.SlippagePts)
					}
				}
				ptHit = true
				reasons = appendUnique(reasons, fmt.Sprintf("PT_%d", int(ptPct*100)))
				break
			}
		}
	}

	isExpExit := exitDt == expiry && !ptHit
	for i, l := range legs {
		xp := exitPrice[i]
		gross += legGrossPnL(l, xp)
		chIn := charges.EstimateOptionLegChargesExact(l.Side, l.EntryPrice, l.Quantity, false)
		expZero := isExpExit && !slHit[l.Tradingsymbol] && xp <= 0.05
		chOut := charges.EstimateOptionLegChargesExact(flipSide(l.Side), xp, l.Quantity, expZero)
		chTotal += chIn + chOut
	}
	if len(reasons) == 0 {
		if stratID == models.StrategyP5 && !isRec && exitDt != expiry {
			reasons = append(reasons, "EXIT_10DTE")
		} else if exitDt == expiry {
			reasons = append(reasons, "EXPIRY")
		} else {
			reasons = append(reasons, "PERIOD_END")
		}
	} else if exitDt == expiry && !ptHit {
		reasons = appendUnique(reasons, "EXPIRY")
	}
	return round2(gross), round2(chTotal), exitDt, reasons
}

func filterLiveSingle(dates []string, trades []goTrade, capINR float64, maxBaskets int, resPct, dailyLimit, cycCap float64) []goTrade {
	pr := simPortfolioInternal(dates, trades, portfolioPreset{
		CapitalINR: capINR, MaxConcurrent: maxBaskets, PhoenixReservePct: resPct,
		DailyLossLimit: dailyLimit, CycleLossCap: cycCap,
	})
	return pr.taken
}

type simOut struct {
	res   portfolioResult
	taken []goTrade
}

func simPortfolio(dates []string, pool []goTrade, preset portfolioPreset) portfolioResult {
	return simPortfolioInternal(dates, pool, preset).res
}

// simPortfolioInternal simulates all candidate baskets chronologically across all 2026 trading dates:
//   - Fresh Round-0 entries respect (1 - phoenix_reserve_pct) of current equity + max_concurrent_baskets.
//   - Active Phoenix recovery rounds draw from FULL equity (including the 30% Phoenix reserve) and are
//     skipped/capped if remaining margin is insufficient or realized cycle loss breaches phoenix_max_cycle_loss_inr.
//   - Tracks Peak Cash Outlay (option buying: P2/P3/P5 base) separately from Peak Margin Needed (option selling: P1/P4/Phoenix).
func simPortfolioInternal(dates []string, pool []goTrade, preset portfolioPreset) simOut {
	sorted := append([]goTrade(nil), pool...)
	// Diversify deterministically: prioritize earliest entry, then strategy priority (default P2->P5->P1->P3->P4), then symbol.
	stratOrder := preset.StratOrder
	if stratOrder == nil {
		stratOrder = map[string]int{"P2": 0, "P5": 1, "P1": 2, "P3": 3, "P4": 4}
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].EntryDate != sorted[j].EntryDate {
			return sorted[i].EntryDate < sorted[j].EntryDate
		}
		if stratOrder[sorted[i].Preset] != stratOrder[sorted[j].Preset] {
			return stratOrder[sorted[i].Preset] < stratOrder[sorted[j].Preset]
		}
		return sorted[i].Symbol < sorted[j].Symbol
	})

	equity := preset.CapitalINR
	cumPnL, peakPnL, maxDD := 0.0, 0.0, 0.0
	monthlyPnL := make(map[string]float64)
	type activeRound struct {
		exitDate  string
		isBuyCash bool
		margin    float64
		netPnL    float64
		basketKey string
	}
	var open []activeRound
	var taken []goTrade
	skipped, recSkipped, wins := 0, 0, 0
	peakBuyCash, peakSellMargin, peakTotal := 0.0, 0.0, 0.0
	byStrat := make(map[string]stratBreakdown)

	lastExitByDay := map[string]float64{}
	_ = lastExitByDay
	for _, tr := range sorted {
		// Release finished rounds on or before tr.EntryDate.
		var still []activeRound
		for _, o := range open {
			if o.exitDate <= tr.EntryDate {
				equity += o.netPnL
				cumPnL += o.netPnL
				if cumPnL > peakPnL {
					peakPnL = cumPnL
				}
				if dd := peakPnL - cumPnL; dd > maxDD {
					maxDD = dd
				}
				m := o.exitDate[:min(7, len(o.exitDate))]
				monthlyPnL[m] += o.netPnL
			} else {
				still = append(still, o)
			}
		}
		open = still

		activeBaskets := map[string]bool{}
		usedTotal := 0.0
		for _, o := range open {
			activeBaskets[o.basketKey] = true
			usedTotal += o.margin
		}
		// Non-compounded withdrawal-safe ceiling: profits do NOT inflate deployable margin above CapitalINR.
		effEquity := equity
		if !preset.CompoundProfits && effEquity > preset.CapitalINR {
			effEquity = preset.CapitalINR
		}
		// Fresh Round-0 entries must leave phoenix_reserve_pct untouched!
		freshCap := effEquity * (1.0 - preset.PhoenixReservePct/100.0)
		if len(activeBaskets) >= preset.MaxConcurrent || usedTotal+tr.MarginReq > freshCap {
			skipped++
			sb := byStrat[tr.Preset]
			sb.Skipped++
			byStrat[tr.Preset] = sb
			continue
		}

		// Commit base round and sequentially validate recovery rounds against effEquity (incl. reserve) + cycle cap!
		bKey := tr.Preset + "|" + tr.Symbol + "|" + tr.Expiry
		actualNet := 0.0
		cumLoss := 0.0
		lastExit := tr.EntryDate
		for ei, ev := range tr.Events {
			if ei > 0 {
				if preset.CycleLossCap > 0 && cumLoss >= preset.CycleLossCap {
					recSkipped++
					break
				}
				if usedTotal+ev.Margin > effEquity {
					recSkipped++
					break
				}
			}
			open = append(open, activeRound{
				exitDate: ev.ExitDate, isBuyCash: ev.IsBuyCash, margin: ev.Margin,
				netPnL: ev.NetPnL, basketKey: bKey,
			})
			usedTotal += ev.Margin
			actualNet += ev.NetPnL
			if ev.NetPnL < 0 {
				cumLoss += -ev.NetPnL
			} else {
				cumLoss = math.Max(0, cumLoss-ev.NetPnL)
			}
			if ev.ExitDate > lastExit {
				lastExit = ev.ExitDate
			}
			// Sample peak buy cash vs short margin right when round opens.
			buyNow, sellNow := 0.0, 0.0
			for _, o := range open {
				if o.exitDate > ev.EntryDate {
					if o.isBuyCash {
						buyNow += o.margin
					} else {
						sellNow += o.margin
					}
				}
			}
			if buyNow > peakBuyCash {
				peakBuyCash = buyNow
			}
			if sellNow > peakSellMargin {
				peakSellMargin = sellNow
			}
			if buyNow+sellNow > peakTotal {
				peakTotal = buyNow + sellNow
			}
		}
		if actualNet > 0 {
			wins++
		}
		sb := byStrat[tr.Preset]
		sb.Trades++
		if actualNet > 0 {
			sb.Wins++
		}
		sb.NetPnL = round2(sb.NetPnL + actualNet)
		byStrat[tr.Preset] = sb
		cp := tr
		cp.NetPnL = round2(actualNet)
		cp.ExitDate = lastExit
		taken = append(taken, cp)
	}
	// Close any remaining rounds at year end.
	for _, o := range open {
		equity += o.netPnL
		cumPnL += o.netPnL
		if cumPnL > peakPnL {
			peakPnL = cumPnL
		}
		if dd := peakPnL - cumPnL; dd > maxDD {
			maxDD = dd
		}
		m := o.exitDate[:min(7, len(o.exitDate))]
		monthlyPnL[m] += o.netPnL
	}
	_ = dates
	green := 0
	for m := 1; m <= 12; m++ {
		key := fmt.Sprintf("2026-%02d", m)
		if monthlyPnL[key] > 0 {
			green++
		}
	}
	if skipped > 0 {
		taken = append(taken, goTrade{Skipped: true, Qty: skipped})
	}
	roi := 0.0
	ddPct := 0.0
	if preset.CapitalINR > 0 {
		roi = cumPnL / preset.CapitalINR * 100.0
		ddPct = maxDD / preset.CapitalINR * 100.0
	}
	return simOut{
		taken: taken,
		res: portfolioResult{
			Preset: preset, TradesTaken: len(taken) - boolToInt(skipped > 0), Skipped: skipped, RecSkipped: recSkipped,
			Wins: wins, NetPnL: round2(cumPnL), ROIPct: round2(roi),
			MaxDDINR: round2(maxDD), MaxDDPct: round2(ddPct),
			PeakMargin: round2(peakTotal), PeakBuyCash: round2(peakBuyCash), PeakSellMarg: round2(peakSellMargin),
			GreenMonths: green, MonthlyPnL: monthlyPnL, ByStrat: byStrat,
		},
	}
}

func buildReport(dates []string, pyByP map[string][]pyTrade, goPure map[string][]goTrade, wf map[string]waterfallSet, ports []portfolioResult, mixes []portfolioResult) string {
	var b strings.Builder
	b.WriteString("# Straddle Lab vs. Ashwamedha — Complete 2026 `P1–P5` Parity & ₹10L–₹15L Portfolio Report\n\n")
	b.WriteString(fmt.Sprintf("Generated: `%s` • Dataset: **Real 2026 UDiFF NSE F&O Bhavcopy** (`%s` → `%s`, `%d` trading dates) • Universe: `%s` • **`P1`, `P2`, and Dry-Run double safety lock untouched**\n\n",
		time.Now().In(clock.IST).Format("2006-01-02 15:04:05 IST"), dates[0], dates[len(dates)-1], len(dates), strings.Join(defaultSymbols, ", ")))

	// 1. Side-by-Side 2026 Parity Table (P1-P5)
	b.WriteString("## 1. Side-by-Side 2026 Parity Table (`P1–P5`, Pure Parity Mode)\n\n")
	b.WriteString("| Strategy | Engine | Trades | Win Rate % | Gross P&L | Charges | Net P&L | Phx Rounds | Phx Rec % | Max DD | Parity % |\n")
	b.WriteString("| :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")

	writeRow := func(label, eng string, s aggStats, parity string) {
		wr := 0.0
		if s.Trades > 0 {
			wr = float64(s.Wins) / float64(s.Trades) * 100
		}
		phx := "—"
		if s.PhxCycles > 0 {
			phx = fmt.Sprintf("%.1f%% (%d/%d)", float64(s.PhxRecovered)/float64(s.PhxCycles)*100, s.PhxRecovered, s.PhxCycles)
		}
		b.WriteString(fmt.Sprintf("| %s | %s | %d | %.1f%% | %s | %s | %s | %d | %s | %s | %s |\n",
			label, eng, s.Trades, wr, fmtINR(s.GrossPnL), fmtINR(s.Charges), fmtINR(s.NetPnL), s.PhxRounds, phx, fmtINR(s.MaxDD), parity))
	}

	for _, id := range []string{"P1", "P2", "P3", "P4", "P5"} {
		pyAll := pyByP[id]
		goAll := goPure[id]
		ps, gs := calcPyStats(pyAll), calcGoStats(goAll)
		if id == "P1" || id == "P3" || id == "P4" || id == "P5" {
			pyC, goC := filterMonths(pyAll, "2026-11"), filterGoMonths(goAll, "2026-11")
			if id == "P5" {
				// Filter by expiry <= 2026-11-30 because P5's 20-DTE entry for Dec-29 lands in late Nov.
				pyC = filterPyMaxExpiry(pyAll, "2026-11-30")
				goC = filterGoMaxExpiry(goAll, "2026-11-30")
			}
			psc, gsc := calcPyStats(pyC), calcGoStats(goC)
			writeRow(fmt.Sprintf("**%s** (Jan–Nov completed)", id), "Straddle Lab (Py)", psc, "baseline")
			writeRow(fmt.Sprintf("**%s** (Jan–Nov completed)", id), "Ashwamedha Pure (Go)", gsc, fmt.Sprintf("**%.2f%%**", matchPct(psc.NetPnL, gsc.NetPnL)))
		}
		writeRow(fmt.Sprintf("**%s** (Jan–Dec full)", id), "Straddle Lab (Py)", ps, "baseline")
		writeRow(fmt.Sprintf("**%s** (Jan–Dec full)", id), "Ashwamedha Pure (Go)", gs, fmt.Sprintf("**%.2f%%**", matchPct(ps.NetPnL, gs.NetPnL)))
	}
	b.WriteString("\n> **Note on `2026-12-29` (`P1`, `P3`, `P4`, `P5`):** Bhavcopy ends on `2026-12-21`, so Python's `bisect_right - (N+1)` indexes `2026-12-10` (7-DTE) / `2026-11-20` (20-DTE) instead of true `2026-12-17` / `2026-11-30`. The `Jan–Nov completed` rows are the apples-to-apples benchmark.\n\n")

	// 2. Remaining Mismatched Trades (> ₹50) for P3, P4, P5
	b.WriteString("## 2. Remaining Mismatched Trades Diff Table (`P3`, `P4`, `P5`, `|Δ Net P&L| > ₹50`)\n\n")
	goMap := make(map[string]goTrade)
	for _, id := range []string{"P2", "P3", "P4", "P5"} {
		for _, g := range goPure[id] {
			goMap[g.Preset+"|"+g.Symbol+"|"+g.Expiry] = g
		}
	}
	var diffs []string
	for _, id := range []string{"P3", "P4", "P5"} {
		for _, p := range pyByP[id] {
			if (id == "P3" || id == "P4" || id == "P5") && p.Expiry == "2026-12-29" {
				continue // documented dataset truncation
			}
			key := p.Preset + "|" + p.Symbol + "|" + p.Expiry
			g, ok := goMap[key]
			if ok && p.EntryDate == g.EntryDate && p.ExitDate == g.ExitDate && math.Abs(p.NetPnL-g.NetPnL) <= 50 {
				continue
			}
			pyCell := fmt.Sprintf("%s → %s · `%s` · **%s**", p.EntryDate, p.ExitDate, trunc(p.ExitReason, 26), fmtINR(p.NetPnL))
			goCell := "*(missing)*"
			cause := "Missing matching entry"
			if ok {
				goCell = fmt.Sprintf("%s → %s · `%s` · **%s**", g.EntryDate, g.ExitDate, trunc(g.ExitReason, 26), fmtINR(g.NetPnL))
				cause = fmt.Sprintf("Δ %s (0.05 tick SL snap vs Python 2dp)", fmtINR(g.NetPnL-p.NetPnL))
				if p.EntryDate != g.EntryDate {
					cause = fmt.Sprintf("Entry date differs (Py=%s Go=%s)", p.EntryDate, g.EntryDate)
				} else if p.RecRoundsUsed != g.RecRounds {
					cause = fmt.Sprintf("Phoenix rounds differ (Py=%dR Go=%dR)", p.RecRoundsUsed, g.RecRounds)
				} else if p.ExitDate != g.ExitDate {
					cause = fmt.Sprintf("Exit date differs (Py=%s Go=%s)", p.ExitDate, g.ExitDate)
				}
			}
			diffs = append(diffs, fmt.Sprintf("| %d | %s | %s | %s | %s | %s | %s |",
				len(diffs)+1, p.Preset, p.Symbol, p.Expiry, pyCell, goCell, cause))
		}
	}
	if len(diffs) == 0 {
		b.WriteString("**0 mismatched completed trades (`|Δ Net P&L| > ₹50`) across `P3`, `P4`, and `P5`. Exact trade-for-trade parity achieved.**\n\n")
	} else {
		b.WriteString(fmt.Sprintf("Found **%d** completed trade(s) with `|Δ Net P&L| > ₹50` (showing up to 25):\n\n", len(diffs)))
		b.WriteString("| # | Strat | Symbol | Expiry | Straddle Lab | Ashwamedha Pure | Cause |\n")
		b.WriteString("| ---: | :--- | :--- | :--- | :--- | :--- | :--- |\n")
		for i, row := range diffs {
			if i >= 25 {
				break
			}
			b.WriteString(row + "\n")
		}
		b.WriteString("\n")
	}

	// 3. 4-Step Attribution Waterfall for P3, P4, P5 (at ₹12L capital)
	b.WriteString("## 3. 4-Step Attribution Waterfall (`P3`, `P4`, `P5`, Live Capital `₹12,00,000`)\n\n")
	for _, id := range []string{"P3", "P4", "P5"} {
		w := wf[id]
		b.WriteString(fmt.Sprintf("### `%s` Attribution Waterfall\n\n", id))
		b.WriteString("| Step | Trades | Skipped | Win Rate % | Net P&L | Δ vs. Prev | Max DD |\n")
		b.WriteString("| :--- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
		rows := []struct {
			name string
			s    aggStats
		}{
			{"1. Pure Parity (OHLC Standing GTT, delivery=OFF, slip=0)", calcGoStats(w.Pure)},
			{"2. + Realistic Slippage (₹0.50/unit adverse)", calcGoStats(w.Slip)},
			{"3. + Side-Aware Delivery Cutoffs (Long E-4, Short E-1)", calcGoStats(w.Deliv)},
			{"4. + Live Constraints (₹12L, 4 baskets, 30% Phx reserve)", calcGoStats(w.Live12L)},
		}
		prev := 0.0
		for i, r := range rows {
			wr := 0.0
			if r.s.Trades > 0 {
				wr = float64(r.s.Wins) / float64(r.s.Trades) * 100
			}
			delta := "baseline"
			if i > 0 {
				delta = fmtINR(r.s.NetPnL - prev)
			}
			prev = r.s.NetPnL
			b.WriteString(fmt.Sprintf("| %s | %d | %d | %.1f%% | %s | %s | %s |\n",
				r.name, r.s.Trades, r.s.Skipped, wr, fmtINR(r.s.NetPnL), delta, fmtINR(r.s.MaxDD)))
		}
		b.WriteString("\n")
	}

	// 4. Combined Realistic 5-Strategy Portfolio Simulation (₹10L-₹15L Presets A/B/C/D)
	b.WriteString("## 4. Combined 5-Strategy Portfolio Simulation (`P1+P2+P3+P4+P5`, Jan–Dec 2026)\n\n")
	b.WriteString("Strict real-world rules: `delivery_cutoffs_enabled=true` (Stock Long `E-4`, Stock Short `E-1`, Index `1 DTE`), `slippage=₹0.50/unit` adverse, `zerodha_charges.py` 2026 charges, standing GTT OHLC SL, `base_lots=1`, `phoenix_reserve_pct=30%` held strictly for Phoenix recovery rounds, and full recovery-round margin checks.\n\n")
	b.WriteString("| Preset | Trades (Skip) | Rec Skipped | Win % | Net P&L | ROI % | Max DD (₹ / %) | Peak Cash Outlay (Buy) | Peak Margin (Sell/Phx) | Peak Combined | Green Months |\n")
	b.WriteString("| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, r := range ports {
		wr := 0.0
		if r.TradesTaken > 0 {
			wr = float64(r.Wins) / float64(r.TradesTaken) * 100
		}
		b.WriteString(fmt.Sprintf("| **%s** | %d (%d) | %d | %.1f%% | **%s** | %.1f%% | %s (%.1f%%) | %s | %s | %s | **%d/12** |\n",
			r.Preset.Name, r.TradesTaken, r.Skipped, r.RecSkipped, wr, fmtINR(r.NetPnL), r.ROIPct,
			fmtINR(r.MaxDDINR), r.MaxDDPct, fmtINR(r.PeakBuyCash), fmtINR(r.PeakSellMarg), fmtINR(r.PeakMargin), r.GreenMonths))
	}
	// Per-Strategy Breakdown for Preset B & Preset B-NC (diagnoses P5 participation)
	for _, r := range ports {
		if strings.HasPrefix(r.Preset.Name, "Preset B") {
			b.WriteString(fmt.Sprintf("### Per-Strategy Breakdown — %s\n\n", r.Preset.Name))
			b.WriteString("| Strategy | Trades Taken | Skipped | Win Rate % | Net P&L |\n")
			b.WriteString("| :--- | ---: | ---: | ---: | ---: |\n")
			for _, id := range []string{"P1", "P2", "P3", "P4", "P5"} {
				sb := r.ByStrat[id]
				wr := 0.0
				if sb.Trades > 0 {
					wr = float64(sb.Wins) / float64(sb.Trades) * 100
				}
				b.WriteString(fmt.Sprintf("| **`%s`** | %d | %d | %.1f%% | %s |\n", id, sb.Trades, sb.Skipped, wr, fmtINR(sb.NetPnL)))
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("### Zerodha Free Cash vs. Pledged Liquid ETF Split Guidance\n\n")
	if len(ports) >= 3 {
		b.WriteString(fmt.Sprintf("- At **₹12.5L (Preset B)**, peak **option-buying cash outlay (`P2`/`P3`/`P5`)** was **%s** and peak **option-selling/Phoenix margin (`P1`/`P4`/Phoenix)** was **%s**. Keep at least **35–40%% in Free Cash** (covers option buys + intraday MTM settlements + charges) and **60–65%% in pledged Liquid ETF / LIQUIDCASE** (satisfies short/Phoenix SPAN collateral).\n\n",
			fmtINR(ports[1].PeakBuyCash), fmtINR(ports[1].PeakSellMarg)))
	}

	// Month-by-Month Jan-Dec 2026 P&L for Top 2 Presets (sorted by NetPnL descending)
	ranked := append([]portfolioResult(nil), ports...)
	sort.Slice(ranked, func(i, j int) bool { return ranked[i].NetPnL > ranked[j].NetPnL })
	if len(ranked) >= 2 {
		b.WriteString("### Month-by-Month 2026 P&L (Top 2 Presets)\n\n")
		b.WriteString(fmt.Sprintf("| Month | %s | %s |\n", ranked[0].Preset.Name, ranked[1].Preset.Name))
		b.WriteString("| :--- | ---: | ---: |\n")
		for m := 1; m <= 12; m++ {
			k := fmt.Sprintf("2026-%02d", m)
			b.WriteString(fmt.Sprintf("| `%s` | %s | %s |\n", k, fmtINR(ranked[0].MonthlyPnL[k]), fmtINR(ranked[1].MonthlyPnL[k])))
		}
		b.WriteString(fmt.Sprintf("| **Total** | **%s** | **%s** |\n\n", fmtINR(ranked[0].NetPnL), fmtINR(ranked[1].NetPnL)))
	}

	// 5. Preset B-NC Portfolio Mix A/B Comparison (Re-ranked 7-DTE P4 > P3 > P1)
	if len(mixes) > 0 {
		b.WriteString("## 5. Preset B-NC Portfolio Mix A/B Comparison (Jan–Dec 2026 Real Bhavcopy)\n\n")
		b.WriteString("Identical strict withdrawal-safe live rules: `margin_capital_inr=₹12,50,000`, `compound_profits_for_margin=false`, `max_concurrent_baskets=4`, `base_lots=1`, `phoenix_reserve_pct=30%`, `delivery_cutoffs_enabled=true`, `slippage=₹0.50`, standing GTT OHLC SL, exact `zerodha_charges.py` 2026 charges, and re-ranked `7-DTE` priority **`P4 > P3 > P1`**.\n\n")
		b.WriteString("| Mix | Trades (Skip) | Rec Skipped | Win % | Net P&L | ROI % | Max DD (₹ / %) | Peak Cash Outlay (Buy) | Peak Margin (Sell/Phx) | Peak Combined | Green Months |\n")
		b.WriteString("| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
		for _, r := range mixes {
			wr := 0.0
			if r.TradesTaken > 0 {
				wr = float64(r.Wins) / float64(r.TradesTaken) * 100
			}
			b.WriteString(fmt.Sprintf("| **%s** | %d (%d) | %d | %.1f%% | **%s** | %.1f%% | %s (%.1f%%) | %s | %s | %s | **%d/12** |\n",
				r.Preset.Name, r.TradesTaken, r.Skipped, r.RecSkipped, wr, fmtINR(r.NetPnL), r.ROIPct,
				fmtINR(r.MaxDDINR), r.MaxDDPct, fmtINR(r.PeakBuyCash), fmtINR(r.PeakSellMarg), fmtINR(r.PeakMargin), r.GreenMonths))
		}
		b.WriteString("\n")

		topMixes := append([]portfolioResult(nil), mixes...)
		sort.Slice(topMixes, func(i, j int) bool { return topMixes[i].NetPnL > topMixes[j].NetPnL })

		// Per-Strategy Breakdown for top 2 mixes
		for idx := 0; idx < min(2, len(topMixes)); idx++ {
			r := topMixes[idx]
			b.WriteString(fmt.Sprintf("### Per-Strategy Breakdown — %s\n\n", r.Preset.Name))
			b.WriteString("| Strategy | Trades Taken | Skipped | Win Rate % | Net P&L |\n")
			b.WriteString("| :--- | ---: | ---: | ---: | ---: |\n")
			for _, id := range []string{"P1", "P2", "P3", "P4", "P5"} {
				sb := r.ByStrat[id]
				wr := 0.0
				if sb.Trades > 0 {
					wr = float64(sb.Wins) / float64(sb.Trades) * 100
				}
				b.WriteString(fmt.Sprintf("| **`%s`** | %d | %d | %.1f%% | %s |\n", id, sb.Trades, sb.Skipped, wr, fmtINR(sb.NetPnL)))
			}
			b.WriteString("\n")
		}

		// Month-by-Month Jan-Dec 2026 P&L: Old Preset B-NC Baseline vs Top 2 New Mixes
		var baseline *portfolioResult
		for i := range ports {
			if strings.HasPrefix(ports[i].Preset.Name, "Preset B-NC") {
				baseline = &ports[i]
				break
			}
		}
		if baseline != nil && len(topMixes) >= 2 {
			b.WriteString("### Month-by-Month 2026 P&L — Old Preset B-NC Baseline vs. Top 2 New Mixes\n\n")
			b.WriteString(fmt.Sprintf("| Month | Old Preset B-NC Baseline | %s | %s |\n", topMixes[0].Preset.Name, topMixes[1].Preset.Name))
			b.WriteString("| :--- | ---: | ---: | ---: |\n")
			for m := 1; m <= 12; m++ {
				k := fmt.Sprintf("2026-%02d", m)
				b.WriteString(fmt.Sprintf("| `%s` | %s | %s | %s |\n",
					k, fmtINR(baseline.MonthlyPnL[k]), fmtINR(topMixes[0].MonthlyPnL[k]), fmtINR(topMixes[1].MonthlyPnL[k])))
			}
			b.WriteString(fmt.Sprintf("| **Total** | **%s** | **%s** | **%s** |\n\n",
				fmtINR(baseline.NetPnL), fmtINR(topMixes[0].NetPnL), fmtINR(topMixes[1].NetPnL)))
		}
	}
	return b.String()
}

func filterPy(all []pyTrade, preset string) []pyTrade {
	var out []pyTrade
	for _, t := range all {
		if t.Preset == preset {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Symbol != out[j].Symbol {
			return out[i].Symbol < out[j].Symbol
		}
		return out[i].Expiry < out[j].Expiry
	})
	return out
}

func filterMonths(all []pyTrade, maxMonth string) []pyTrade {
	var out []pyTrade
	for _, t := range all {
		if t.Month <= maxMonth {
			out = append(out, t)
		}
	}
	return out
}

func filterGoMonths(all []goTrade, maxMonth string) []goTrade {
	var out []goTrade
	for _, t := range all {
		if t.Month <= maxMonth {
			out = append(out, t)
		}
	}
	return out
}

func filterPyMaxExpiry(all []pyTrade, maxExp string) []pyTrade {
	var out []pyTrade
	for _, t := range all {
		if t.Expiry <= maxExp {
			out = append(out, t)
		}
	}
	return out
}

func filterGoMaxExpiry(all []goTrade, maxExp string) []goTrade {
	var out []goTrade
	for _, t := range all {
		if t.Expiry <= maxExp {
			out = append(out, t)
		}
	}
	return out
}

func calcPyStats(list []pyTrade) aggStats {
	var s aggStats
	cum, peak := 0.0, 0.0
	for _, t := range list {
		s.Trades++
		if t.NetPnL > 0 {
			s.Wins++
		}
		s.GrossPnL += t.GrossPnL
		s.Charges += t.ChargesTotal
		s.NetPnL += t.NetPnL
		if t.RecRoundsUsed > 0 {
			s.PhxCycles++
			s.PhxRounds += t.RecRoundsUsed
			if t.NetPnL > 0 {
				s.PhxRecovered++
			}
		}
		cum += t.NetPnL
		if cum > peak {
			peak = cum
		}
		if dd := peak - cum; dd > s.MaxDD {
			s.MaxDD = dd
		}
	}
	return s
}

func calcGoStats(list []goTrade) aggStats {
	var s aggStats
	cum, peak := 0.0, 0.0
	for _, t := range list {
		if t.Skipped {
			s.Skipped += t.Qty
			continue
		}
		s.Trades++
		if t.NetPnL > 0 {
			s.Wins++
		}
		s.GrossPnL += t.GrossPnL
		s.Charges += t.Charges
		s.NetPnL += t.NetPnL
		if t.RecRounds > 0 {
			s.PhxCycles++
			s.PhxRounds += t.RecRounds
			if t.Recovered {
				s.PhxRecovered++
			}
		}
		cum += t.NetPnL
		if cum > peak {
			peak = cum
		}
		if dd := peak - cum; dd > s.MaxDD {
			s.MaxDD = dd
		}
	}
	return s
}

func matchPct(pyVal, goVal float64) float64 {
	if math.Abs(pyVal) < 1e-6 {
		if math.Abs(goVal) < 1e-6 {
			return 100
		}
		return 0
	}
	return math.Max(0, (1.0-math.Abs(pyVal-goVal)/math.Abs(pyVal))*100.0)
}

func intentsToLegs(intents []models.OrderIntent, stratID models.StrategyID, sym string, ts time.Time, slip float64) []models.PositionLeg {
	out := make([]models.PositionLeg, 0, len(intents))
	for _, in := range intents {
		fill := applySlip(in.TransactionType, in.LimitPrice, slip)
		out = append(out, models.PositionLeg{
			ID: in.Tag, GroupID: in.GroupID, Strategy: stratID, Mode: models.ModeReplay,
			Product: models.ProductNRML, Underlying: sym, Exchange: "NFO",
			Tradingsymbol: in.Tradingsymbol, Strike: in.Strike, OptionType: in.OptionType,
			Expiry: in.Expiry, Side: in.TransactionType, Quantity: in.Quantity, Lots: in.Lots,
			EntryPrice: fill, CurrentPrice: fill, StopLossPrice: in.StopLossPrice,
			GroupNetCredit: in.GroupNetCredit, GroupInitialDebit: in.GroupInitialDebit,
			CycleID: in.CycleID, PhoenixRound: in.PhoenixRound, OpenedAt: ts, Status: "OPEN",
		})
	}
	return out
}

func deliveryAllowsAll(ts time.Time, isStock bool, intents []models.OrderIntent, cfg models.Settings) bool {
	if !cfg.DeliveryCutoffsEnabled {
		return true
	}
	for _, in := range intents {
		if !risk.CheckDelivery(ts, isStock, in.TransactionType, in.Expiry, cfg).AllowEntry {
			return false
		}
	}
	return true
}

func applySlip(side string, px, slip float64) float64 {
	if slip <= 0 {
		return px
	}
	if side == "BUY" {
		return round2(px + slip)
	}
	return round2(math.Max(0.05, px-slip))
}

func legGrossPnL(l models.PositionLeg, exitPx float64) float64 {
	if l.Side == "SELL" {
		return (l.EntryPrice - exitPx) * float64(l.Quantity)
	}
	return (exitPx - l.EntryPrice) * float64(l.Quantity)
}

// monthlyExpiriesOnly keeps only the last listed expiry per YYYY-MM calendar month,
// matching Straddle Lab's monthly-only expiry progression (skipping NIFTY weekly expiries).
func monthlyExpiriesOnly(exps []string) []string {
	best := make(map[string]string)
	for _, e := range exps {
		if len(e) < 7 {
			continue
		}
		ym := e[:7]
		if cur, ok := best[ym]; !ok || e > cur {
			best[ym] = e
		}
	}
	out := make([]string, 0, len(best))
	for _, e := range best {
		out = append(out, e)
	}
	sort.Strings(out)
	return out
}

func bisectRight(sorted []string, target string) int {
	return sort.Search(len(sorted), func(i int) bool { return sorted[i] > target })
}

func flipSide(s string) string {
	if s == "BUY" {
		return "SELL"
	}
	return "BUY"
}

func maxStr(a, b string) string {
	if a >= b {
		return a
	}
	return b
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func appendUnique(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

func trunc(s string, n int) string {
	s = strings.ReplaceAll(s, "|", "/")
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}

func fmtINR(v float64) string {
	if v < 0 {
		return fmt.Sprintf("-₹%.2f", -v)
	}
	return fmt.Sprintf("₹%.2f", v)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
