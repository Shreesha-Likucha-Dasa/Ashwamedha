package feed

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/instruments"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// DefaultUniverseReplayBasket is the default liquid NIFTY 50 + Index basket for Universe Auto-Scan Replay.
var DefaultUniverseReplayBasket = []string{
	"NIFTY", "BANKNIFTY", "RELIANCE", "HDFCBANK", "ICICIBANK",
	"INFY", "TCS", "SBIN", "LT", "BHARTIARTL",
}

// UniverseProvider is optionally implemented by multi-symbol feeds (UniverseReplayFeed)
// so Engine.Step, RunScanner, and snapshotForSymbol share exact synchronized per-symbol state.
type UniverseProvider interface {
	UniverseSpotQuotes() map[string]models.Quote
	SnapshotFor(underlying string) *models.MarketSnapshot
	LoadedSources() map[string]string
}

// UniverseSymbolSeries holds candles and provenance for one symbol inside UniverseReplayFeed.
type UniverseSymbolSeries struct {
	Symbol  string
	Candles []models.Candle
	Source  string // KITE_HISTORICAL, LOCAL_FILE, SYNTHETIC_SAMPLE
}

type universeSymState struct {
	info        models.InstrumentInfo
	candles     []models.Candle
	source      string
	cursor      int
	lastBar     *models.Candle
	currDate    string
	barsToday   int
	vwapSum     float64
	vwapCount   int
	spotOpen    float64
	spotHigh    float64
	spotLow     float64
	prevClose   float64
	orbHigh     float64
	orbLow      float64
	vixOpen     float64
	trend7DPct  float64
	atr15       float64
	dailyCloses []float64
	ranges      []float64
	latestQuote models.Quote
	cachedSnap  *models.MarketSnapshot
}

// UniverseReplayFeed steps multiple symbols synchronously on the exact same VirtualClock.
// Option chains are computed lazily on SnapshotFor() so multi-day multi-stock replays stay fast and deterministic.
type UniverseReplayFeed struct {
	mu             sync.RWMutex
	vclk           *clock.VirtualClock
	primarySym     string
	spreadPts      float64
	label          string
	dataQuality    string
	dataNote       string
	getExpiryPrefs func() (string, models.ProductType, int)
	lastExpMode    string
	lastProd       models.ProductType
	lastMinDTE     int
	symbols        []string
	states         map[string]*universeSymState
	timeline       []time.Time
	idx            int
	currTime       time.Time
}

func NewUniverseReplayFeed(
	vclk *clock.VirtualClock,
	primarySym string,
	spreadPts float64,
	label string,
	series []UniverseSymbolSeries,
	getExpiryPrefs func() (string, models.ProductType, int),
) *UniverseReplayFeed {
	if getExpiryPrefs == nil {
		getExpiryPrefs = func() (string, models.ProductType, int) { return "auto_roll", models.ProductMIS, 1 }
	}
	states := make(map[string]*universeSymState, len(series))
	tsSeen := make(map[int64]time.Time)
	symbols := make([]string, 0, len(series))
	realCount := 0
	synthCount := 0

	for _, s := range series {
		if len(s.Candles) == 0 {
			continue
		}
		info := instruments.Lookup(s.Symbol)
		bars := append([]models.Candle(nil), s.Candles...)
		sort.Slice(bars, func(i, j int) bool { return bars[i].Timestamp.Before(bars[j].Timestamp) })
		src := s.Source
		if src == "" {
			src = "KITE_HISTORICAL"
		}
		if src == "SYNTHETIC_SAMPLE" {
			synthCount++
		} else {
			realCount++
		}
		states[info.Symbol] = &universeSymState{
			info:    info,
			candles: bars,
			source:  src,
		}
		symbols = append(symbols, info.Symbol)
		for _, b := range bars {
			k := b.Timestamp.Unix()
			if _, ok := tsSeen[k]; !ok {
				tsSeen[k] = b.Timestamp
			}
		}
	}
	sort.Strings(symbols)
	timeline := make([]time.Time, 0, len(tsSeen))
	for _, t := range tsSeen {
		timeline = append(timeline, t)
	}
	sort.Slice(timeline, func(i, j int) bool { return timeline[i].Before(timeline[j]) })

	primary := strings.ToUpper(strings.TrimSpace(primarySym))
	if _, ok := states[primary]; !ok {
		if _, hasNifty := states["NIFTY"]; hasNifty {
			primary = "NIFTY"
		} else if len(symbols) > 0 {
			primary = symbols[0]
		}
	}

	dq := "KITE_HISTORICAL"
	note := fmt.Sprintf("Universe replay (%d symbols: %s) — all real cached/fetched Kite 1-min candles.", len(symbols), strings.Join(symbols, ", "))
	if realCount == 0 && synthCount > 0 {
		dq = "SYNTHETIC_SAMPLE"
		note = fmt.Sprintf("Universe replay (%d symbols: %s) — offline deterministic SYNTHETIC_SAMPLE candles (not real Kite prices).", len(symbols), strings.Join(symbols, ", "))
	} else if realCount > 0 && synthCount > 0 {
		dq = "MIXED_UNIVERSE"
		note = fmt.Sprintf("Universe replay (%d real Kite + %d synthetic fallback symbols).", realCount, synthCount)
	}

	return &UniverseReplayFeed{
		vclk:           vclk,
		primarySym:     primary,
		spreadPts:      spreadPts,
		label:          label,
		dataQuality:    dq,
		dataNote:       note,
		getExpiryPrefs: getExpiryPrefs,
		symbols:        symbols,
		states:         states,
		timeline:       timeline,
	}
}

func (f *UniverseReplayFeed) Name() string               { return "Universe Historical Replay" }
func (f *UniverseReplayFeed) Mode() models.ExecutionMode { return models.ModeReplay }

func (f *UniverseReplayFeed) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idx = 0
	f.currTime = time.Time{}
	for _, st := range f.states {
		st.cursor = 0
		st.lastBar = nil
		st.currDate = ""
		st.barsToday = 0
		st.vwapSum = 0
		st.vwapCount = 0
		st.spotOpen = 0
		st.spotHigh = 0
		st.spotLow = 0
		st.prevClose = 0
		st.orbHigh = 0
		st.orbLow = 0
		st.vixOpen = 0
		st.trend7DPct = 0
		st.atr15 = 0
		st.dailyCloses = nil
		st.ranges = nil
		st.latestQuote = models.Quote{}
		st.cachedSnap = nil
	}
	if len(f.timeline) > 0 && f.vclk != nil {
		f.vclk.Set(f.timeline[0])
	}
}

func (f *UniverseReplayFeed) LoadedSources() map[string]string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make(map[string]string, len(f.states))
	for _, sym := range f.symbols {
		out[sym] = f.states[sym].source
	}
	return out
}

func (f *UniverseReplayFeed) UniverseSpotQuotes() map[string]models.Quote {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make(map[string]models.Quote, len(f.states)+1)
	vix := 13.8
	if ps, ok := f.states[f.primarySym]; ok && ps.lastBar != nil && ps.lastBar.VIX > 0 {
		vix = ps.lastBar.VIX
	}
	out["NSE:INDIA VIX"] = models.Quote{Instrument: "NSE:INDIA VIX", LTP: vix, Timestamp: f.currTime}
	for _, sym := range f.symbols {
		st := f.states[sym]
		if st.latestQuote.LTP > 0 {
			out[st.info.SpotInstrument] = st.latestQuote
		}
	}
	return out
}

func (f *UniverseReplayFeed) SnapshotFor(underlying string) *models.MarketSnapshot {
	u := strings.ToUpper(strings.TrimSpace(underlying))
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.states[u]
	if !ok || st.lastBar == nil {
		return nil
	}
	if st.cachedSnap != nil {
		return st.cachedSnap
	}
	ts := f.currTime
	if ts.IsZero() {
		ts = st.lastBar.Timestamp
	}
	vix := st.lastBar.VIX
	if vix <= 0 {
		vix = 13.8
	}
	expMode, prod, minDTE := f.lastExpMode, f.lastProd, f.lastMinDTE
	if expMode == "" {
		expMode, prod, minDTE = "auto_roll", models.ProductMIS, 1
	}
	expiry, dte := NextExpiryForUnderlying(ts, st.info.Symbol, expMode, prod, minDTE)
	chain := BuildOptionChain(ts, st.info.Symbol, st.lastBar.Close, vix, expiry, dte, f.spreadPts)
	vwap := st.lastBar.Close
	if st.vwapCount > 0 {
		vwap = st.vwapSum / float64(st.vwapCount)
	}
	snap := &models.MarketSnapshot{
		Timestamp:    ts,
		Underlying:   st.info.Symbol,
		Spot:         round2(st.lastBar.Close),
		SpotOpen:     round2(st.spotOpen),
		SpotHigh:     round2(st.spotHigh),
		SpotLow:      round2(st.spotLow),
		PrevClose:    round2(st.prevClose),
		VWAP:         round2(vwap),
		ORBHigh:      round2(st.orbHigh),
		ORBLow:       round2(st.orbLow),
		VIX:          round2(vix),
		VIXOpen:      round2(st.vixOpen),
		ATR15:        round2(st.atr15),
		Trend7DPct:   st.trend7DPct,
		Expiry:       expiry,
		DTE:          dte,
		TradingDTE:   risk.TradingDaysToExpiry(ts, expiry),
		LotSize:      st.info.DefaultLotSize,
		StrikeStep:   st.info.DefaultStrikeStep,
		IsStock:      st.info.Category == "STOCK",
		Quotes:       chain,
		Source:       "replay",
		StepIndex:    f.idx,
		TotalSteps:   len(f.timeline),
		SessionLabel: fmt.Sprintf("%s • Universe (%d)", f.label, len(f.symbols)),
		DataQuality:  f.dataQuality,
		DataNote:     f.dataNote,
	}
	st.cachedSnap = snap
	return snap
}

func (f *UniverseReplayFeed) Next(_ context.Context) (*models.MarketSnapshot, bool, error) {
	// Fetch expiry prefs outside both f.mu and caller's Engine.mu to prevent lock-order inversion.
	expMode, prod, minDTE := f.getExpiryPrefs()

	f.mu.Lock()
	if f.idx >= len(f.timeline) {
		f.mu.Unlock()
		return nil, false, nil
	}
	f.lastExpMode = expMode
	f.lastProd = prod
	f.lastMinDTE = minDTE
	ts := f.timeline[f.idx]
	f.currTime = ts
	if f.vclk != nil {
		f.vclk.Set(ts)
	}
	for _, sym := range f.symbols {
		st := f.states[sym]
		st.cachedSnap = nil
		for st.cursor < len(st.candles) && !st.candles[st.cursor].Timestamp.After(ts) {
			c := st.candles[st.cursor]
			cDay := clock.TradingDateIST(c.Timestamp)
			if cDay != st.currDate {
				if st.lastBar != nil {
					st.prevClose = st.lastBar.Close
					st.dailyCloses = append(st.dailyCloses, st.prevClose)
				} else {
					st.prevClose = c.Open
				}
				st.currDate = cDay
				st.barsToday = 0
				st.spotOpen = c.Open
				st.spotHigh = c.High
				st.spotLow = c.Low
				st.orbHigh = c.High
				st.orbLow = c.Low
				st.vwapSum = 0
				st.vwapCount = 0
				if c.VIX > 0 {
					st.vixOpen = c.VIX
				} else {
					st.vixOpen = 13.8
				}
			}
			st.spotHigh = math.Max(st.spotHigh, c.High)
			st.spotLow = math.Min(st.spotLow, c.Low)
			st.vwapSum += (c.High + c.Low + c.Close) / 3.0
			st.vwapCount++
			if st.barsToday < 15 {
				st.orbHigh = math.Max(st.orbHigh, c.High)
				st.orbLow = math.Min(st.orbLow, c.Low)
			}
			st.barsToday++
			r := c.High - c.Low
			st.ranges = append(st.ranges, r)
			if len(st.ranges) > 15 {
				st.ranges = st.ranges[len(st.ranges)-15:]
			}
			sumR := 0.0
			for _, rv := range st.ranges {
				sumR += rv
			}
			st.atr15 = math.Max(0.5, sumR/float64(len(st.ranges)))
			if len(st.dailyCloses) > 0 {
				lb := max(0, len(st.dailyCloses)-7)
				if base := st.dailyCloses[lb]; base > 0 {
					st.trend7DPct = round2((c.Close - base) / base * 100.0)
				}
			}
			cp := c
			st.lastBar = &cp
			st.cursor++
		}
		if st.lastBar != nil {
			st.latestQuote = models.Quote{
				Instrument: st.info.SpotInstrument,
				Symbol:     st.info.Symbol,
				Exchange:   "NSE",
				LTP:        st.lastBar.Close,
				Open:       st.spotOpen,
				High:       st.spotHigh,
				Low:        st.spotLow,
				Close:      st.prevClose,
				Volume:     st.lastBar.Volume,
				Timestamp:  ts,
			}
		}
	}
	f.idx++
	primary := f.primarySym
	f.mu.Unlock()
	return f.SnapshotFor(primary), true, nil
}

// BuildSampleRangeCandlesForSymbol produces deterministic, distinct synthetic candles per symbol
// for offline universe replay without changing BuildSampleSessionCandles behavior.
func BuildSampleRangeCandlesForSymbol(symbol, fromDate, toDate string, baseSpot, baseVIX float64) []models.Candle {
	base := BuildSampleRangeCandles(fromDate, toDate, baseSpot, baseVIX)
	var h uint32
	for _, r := range strings.ToUpper(strings.TrimSpace(symbol)) {
		h = h*31 + uint32(r)
	}
	if h == 0 || symbol == "NIFTY" {
		return base
	}
	// Apply subtle deterministic drift/amplitude modulation so each stock differentiates cleanly in scanner ranking.
	driftBps := float64(int(h%9)-4) * 0.00004
	amp := 0.85 + float64(h%5)*0.12
	price := baseSpot
	out := make([]models.Candle, len(base))
	for i, c := range base {
		ret := 0.0
		if c.Open > 0 {
			ret = (c.Close - c.Open) / c.Open
		}
		o := price
		cl := math.Max(1.0, o*(1.0+ret*amp+driftBps))
		hi := math.Max(o, cl) + (c.High-math.Max(c.Open, c.Close))*amp
		lo := math.Max(0.5, math.Min(o, cl)-(math.Min(c.Open, c.Close)-c.Low)*amp)
		out[i] = models.Candle{
			Timestamp: c.Timestamp,
			Open:      round2(o),
			High:      round2(hi),
			Low:       round2(lo),
			Close:     round2(cl),
			Volume:    c.Volume,
			VIX:       c.VIX,
		}
		price = cl
	}
	return out
}

// ReplayFeed replays 1-minute historical candles (single day or multi-day range) using a VirtualClock.
type ReplayFeed struct {
	vclk           *clock.VirtualClock
	underlying     string
	lotSize        int
	spreadPts      float64
	label          string
	dataQuality    string
	dataNote       string
	candles        []models.Candle
	getExpiryPrefs func() (string, models.ProductType, int)
	idx            int
	currDate       string
	dayStartIdx    int
	vwapSum        float64
	vwapCount      int
	spotOpen       float64
	spotHigh       float64
	spotLow        float64
	prevClose      float64
	orbHigh        float64
	orbLow         float64
	vixOpen        float64
	dailyCloses    []float64
}

func NewReplayFeed(vclk *clock.VirtualClock, underlying string, lotSize int, spreadPts float64, label string, candles []models.Candle, dataQuality, dataNote string, getExpiryPrefs func() (string, models.ProductType, int)) *ReplayFeed {
	if len(candles) == 0 {
		candles = BuildSampleSessionCandles(label, 24250, 13.4)
		dataQuality = "SYNTHETIC_SAMPLE"
		dataNote = "Built-in synthetic sample candles (not live Kite data)."
	}
	if dataQuality == "" {
		dataQuality = "KITE_HISTORICAL"
	}
	if getExpiryPrefs == nil {
		getExpiryPrefs = func() (string, models.ProductType, int) { return "auto_roll", models.ProductMIS, 1 }
	}
	return &ReplayFeed{
		vclk:           vclk,
		underlying:     underlying,
		lotSize:        lotSize,
		spreadPts:      spreadPts,
		label:          label,
		dataQuality:    dataQuality,
		dataNote:       dataNote,
		candles:        candles,
		getExpiryPrefs: getExpiryPrefs,
	}
}

func (f *ReplayFeed) Name() string               { return "Historical Replay" }
func (f *ReplayFeed) Mode() models.ExecutionMode { return models.ModeReplay }
func (f *ReplayFeed) CandlesCount() int          { return len(f.candles) }

func (f *ReplayFeed) Reset() {
	f.idx = 0
	f.currDate = ""
	f.dayStartIdx = 0
	f.vwapSum = 0
	f.vwapCount = 0
	f.spotOpen = 0
	f.spotHigh = 0
	f.spotLow = 0
	f.prevClose = 0
	f.orbHigh = 0
	f.orbLow = 0
	f.vixOpen = 0
	f.dailyCloses = nil
	if len(f.candles) > 0 && f.vclk != nil {
		f.vclk.Set(f.candles[0].Timestamp)
	}
}

func (f *ReplayFeed) Next(_ context.Context) (*models.MarketSnapshot, bool, error) {
	if f.idx >= len(f.candles) {
		return nil, false, nil
	}
	c := f.candles[f.idx]
	if f.vclk != nil {
		f.vclk.Set(c.Timestamp)
	}
	vix := c.VIX
	if vix <= 0 {
		vix = 13.8
	}
	dayStr := clock.TradingDateIST(c.Timestamp)
	if dayStr != f.currDate {
		if f.idx > 0 {
			f.prevClose = f.candles[f.idx-1].Close
			f.dailyCloses = append(f.dailyCloses, f.prevClose)
		} else {
			f.prevClose = c.Open
		}
		f.currDate = dayStr
		f.dayStartIdx = f.idx
		f.spotOpen = c.Open
		f.spotHigh = c.High
		f.spotLow = c.Low
		f.orbHigh = c.High
		f.orbLow = c.Low
		f.vwapSum = 0
		f.vwapCount = 0
		f.vixOpen = vix
	}

	f.spotHigh = math.Max(f.spotHigh, c.High)
	f.spotLow = math.Min(f.spotLow, c.Low)
	f.vwapSum += (c.High + c.Low + c.Close) / 3.0
	f.vwapCount++
	vwap := f.vwapSum / float64(f.vwapCount)

	if f.idx-f.dayStartIdx < 15 {
		f.orbHigh = math.Max(f.orbHigh, c.High)
		f.orbLow = math.Min(f.orbLow, c.Low)
	}
	trend7D := 0.0
	if len(f.dailyCloses) > 0 {
		lb := max(0, len(f.dailyCloses)-7)
		base := f.dailyCloses[lb]
		if base > 0 {
			trend7D = round2((c.Close - base) / base * 100.0)
		}
	}

	atr := estimateATR(f.candles, f.idx, 15)
	expMode, prod, minDTE := f.getExpiryPrefs()
	expiry, dte := NextExpiryForUnderlying(c.Timestamp, f.underlying, expMode, prod, minDTE)
	info := instruments.Lookup(f.underlying)
	chain := BuildOptionChain(c.Timestamp, f.underlying, c.Close, vix, expiry, dte, f.spreadPts)

	f.idx++
	return &models.MarketSnapshot{
		Timestamp:    c.Timestamp,
		Underlying:   f.underlying,
		Spot:         round2(c.Close),
		SpotOpen:     round2(f.spotOpen),
		SpotHigh:     round2(f.spotHigh),
		SpotLow:      round2(f.spotLow),
		PrevClose:    round2(f.prevClose),
		VWAP:         round2(vwap),
		ORBHigh:      round2(f.orbHigh),
		ORBLow:       round2(f.orbLow),
		VIX:          round2(vix),
		VIXOpen:      round2(f.vixOpen),
		ATR15:        round2(atr),
		Trend7DPct:   trend7D,
		Expiry:       expiry,
		DTE:          dte,
		TradingDTE:   risk.TradingDaysToExpiry(c.Timestamp, expiry),
		LotSize:      f.lotSize,
		StrikeStep:   info.DefaultStrikeStep,
		IsStock:      info.Category == "STOCK",
		Quotes:       chain,
		Source:       "replay",
		StepIndex:    f.idx,
		TotalSteps:   len(f.candles),
		SessionLabel: f.label,
		DataQuality:  f.dataQuality,
		DataNote:     f.dataNote,
	}, true, nil
}

func estimateATR(candles []models.Candle, idx, window int) float64 {
	start := max(0, idx-window+1)
	sum := 0.0
	count := 0
	for i := start; i <= idx; i++ {
		sum += candles[i].High - candles[i].Low
		count++
	}
	if count == 0 {
		return 15
	}
	return math.Max(8, sum/float64(count))
}

// BuildSampleSessionCandles generates a deterministic 1-day session (fallback when offline).
func BuildSampleSessionCandles(dateStr string, baseSpot, baseVIX float64) []models.Candle {
	day, err := time.ParseInLocation("2006-01-02", dateStr, clock.IST)
	if err != nil {
		day = time.Date(2026, 12, 22, 0, 0, 0, 0, clock.IST)
	}
	start := time.Date(day.Year(), day.Month(), day.Day(), 9, 15, 0, 0, clock.IST)
	total := 375
	out := make([]models.Candle, 0, total)
	price := baseSpot
	scale := baseSpot / 24250.0
	if scale <= 0 {
		scale = 1
	}
	for i := 0; i < total; i++ {
		ts := start.Add(time.Duration(i) * time.Minute)
		drift := 0.0
		vix := baseVIX
		switch {
		case i < 90:
			drift = math.Sin(float64(i)*0.22) * 3.8 * scale
			vix = baseVIX + math.Sin(float64(i)*0.08)*0.25
		case i < 195:
			drift = (1.45 + math.Sin(float64(i)*0.31)*2.5) * scale
			vix = baseVIX + 0.6 + float64(i-90)*0.008
		case i < 290:
			drift = (-0.55 + math.Sin(float64(i)*0.19)*3.0) * scale
			vix = baseVIX + 1.0 - float64(i-195)*0.007
		default:
			drift = math.Sin(float64(i)*0.25) * 2.1 * scale
			vix = baseVIX - 0.35
		}
		o := price
		cl := o + drift
		hi := math.Max(o, cl) + (4.5+math.Abs(math.Cos(float64(i)*0.41))*4.0)*scale
		lo := math.Min(o, cl) - (4.5+math.Abs(math.Sin(float64(i)*0.37))*4.0)*scale
		out = append(out, models.Candle{
			Timestamp: ts,
			Open:      round2(o),
			High:      round2(hi),
			Low:       round2(lo),
			Close:     round2(cl),
			Volume:    int64(18000 + (i%17)*1200),
			VIX:       round2(vix),
		})
		price = cl
	}
	return out
}

// BuildSampleRangeCandles creates multi-day synthetic weekday candles for offline range testing.
func BuildSampleRangeCandles(fromDate, toDate string, baseSpot, baseVIX float64) []models.Candle {
	startDay, err1 := time.ParseInLocation("2006-01-02", fromDate, clock.IST)
	endDay, err2 := time.ParseInLocation("2006-01-02", toDate, clock.IST)
	if err1 != nil || err2 != nil || endDay.Before(startDay) {
		return BuildSampleSessionCandles(fromDate, baseSpot, baseVIX)
	}
	out := make([]models.Candle, 0)
	spot := baseSpot
	for d := startDay; !d.After(endDay); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		dayCandles := BuildSampleSessionCandles(d.Format("2006-01-02"), spot, baseVIX)
		out = append(out, dayCandles...)
		if len(dayCandles) > 0 {
			spot = dayCandles[len(dayCandles)-1].Close
		}
	}
	if len(out) == 0 {
		return BuildSampleSessionCandles(fromDate, baseSpot, baseVIX)
	}
	return out
}

// LoadCandlesFile loads candles from a local CSV (timestamp,open,high,low,close,volume[,vix]) or JSON file.
func LoadCandlesFile(path string) ([]models.Candle, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		var list []models.Candle
		if err := json.Unmarshal(raw, &list); err == nil && len(list) > 0 {
			return list, nil
		}
		var env struct {
			Candles []models.Candle `json:"candles"`
		}
		if err := json.Unmarshal(raw, &env); err == nil && len(env.Candles) > 0 {
			return env.Candles, nil
		}
		return nil, fmt.Errorf("could not parse JSON candles from %s", path)
	}
	r := csv.NewReader(strings.NewReader(trimmed))
	rows, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	out := make([]models.Candle, 0, len(rows))
	for i, row := range rows {
		if len(row) < 5 {
			continue
		}
		if i == 0 && strings.Contains(strings.ToLower(row[0]), "time") {
			continue
		}
		ts, err := parseFlexTime(strings.TrimSpace(row[0]))
		if err != nil {
			continue
		}
		o, _ := strconv.ParseFloat(row[1], 64)
		h, _ := strconv.ParseFloat(row[2], 64)
		l, _ := strconv.ParseFloat(row[3], 64)
		cl, _ := strconv.ParseFloat(row[4], 64)
		var vol int64
		var vix float64
		if len(row) > 5 {
			vol, _ = strconv.ParseInt(strings.TrimSpace(row[5]), 10, 64)
		}
		if len(row) > 6 {
			vix, _ = strconv.ParseFloat(strings.TrimSpace(row[6]), 64)
		}
		out = append(out, models.Candle{Timestamp: ts, Open: o, High: h, Low: l, Close: cl, Volume: vol, VIX: vix})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no valid candles found in %s", path)
	}
	return out, nil
}

func parseFlexTime(s string) (time.Time, error) {
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05-0700",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, clock.IST); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp %q", s)
}
