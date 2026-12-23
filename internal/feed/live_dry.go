package feed

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/instruments"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// LiveDryFeed fetches real NSE spot quotes, VIX, and real NFO option quotes + 5-level depth
// in batched MarketQuote calls (<= 450 symbols, strictly <= 1 req/sec).
// Uses the shared daily NFO instrument master cache, bootstraps ORB/VWAP/Trend7DPct once per day,
// and tracks quotes for ALL open multi-symbol legs.
type LiveDryFeed struct {
	clk              clock.Clock
	kiteClient       *kite.Client
	underlying       string
	info             models.InstrumentInfo
	lotSize          int
	spreadPts        float64
	spotOpen         float64
	spotHigh         float64
	spotLow          float64
	prevClose        float64
	vixOpen          float64
	vwapPVSum        float64
	vwapVolSum       float64
	vwapPriceSum     float64
	vwapCount        int
	prevCumVolume    int64
	orbHigh          float64
	orbLow           float64
	orbBootstrapped  bool
	trend7DBootDate  string
	trend7DPct       float64
	stepIdx          int
	sessionDate      string
	trackSyms        func() []string
	getExpiryPrefs   func() (string, models.ProductType, int)
	cachedATM        int
	cachedExpiry     string
	cachedExpiryMode string
	cachedDTE        int
	cachedLot        int
	cachedStep       int
	cachedSyms       []kite.InstrumentMatch

	quotesMu        sync.RWMutex
	lastSpotQuotes  map[string]models.Quote
	lastOptQuotes   map[string]models.OptionQuote
}

func NewLiveDryFeed(clk clock.Clock, kc *kite.Client, underlying string, lotSize int, spreadPts float64, trackSyms func() []string, getExpiryPrefs func() (string, models.ProductType, int)) *LiveDryFeed {
	info := instruments.Lookup(underlying)
	if lotSize <= 0 {
		lotSize = info.DefaultLotSize
	}
	if getExpiryPrefs == nil {
		getExpiryPrefs = func() (string, models.ProductType, int) { return "auto_roll", models.ProductMIS, 1 }
	}
	return &LiveDryFeed{
		clk:            clk,
		kiteClient:     kc,
		underlying:     info.Symbol,
		info:           info,
		lotSize:        lotSize,
		spreadPts:      spreadPts,
		trackSyms:      trackSyms,
		getExpiryPrefs: getExpiryPrefs,
	}
}

func (f *LiveDryFeed) Name() string               { return "Live Dry-Run (Kite CLI)" }
func (f *LiveDryFeed) Mode() models.ExecutionMode { return models.ModeLiveDry }
func (f *LiveDryFeed) Reset() {
	f.spotOpen, f.spotHigh, f.spotLow, f.prevClose = 0, 0, 0, 0
	f.vwapPVSum, f.vwapVolSum, f.vwapPriceSum, f.vwapCount = 0, 0, 0, 0
	f.prevCumVolume = 0
	f.orbHigh, f.orbLow = 0, 0
	f.orbBootstrapped = false
	f.trend7DBootDate = ""
	f.trend7DPct = 0
	f.stepIdx = 0
	f.sessionDate = ""
	f.cachedATM = 0
	f.cachedExpiry = ""
	f.cachedStep = 0
	f.cachedSyms = nil
	f.quotesMu.Lock()
	f.lastSpotQuotes = nil
	f.lastOptQuotes = nil
	f.quotesMu.Unlock()
}

// SpotQuoteFor returns the most recent live NSE spot quote captured inside the batched feed poll.
func (f *LiveDryFeed) SpotQuoteFor(underlying string) (models.Quote, bool) {
	info := instruments.Lookup(underlying)
	f.quotesMu.RLock()
	defer f.quotesMu.RUnlock()
	if f.lastSpotQuotes == nil {
		return models.Quote{}, false
	}
	q, ok := f.lastSpotQuotes[info.SpotInstrument]
	return q, ok
}

// OptionQuoteFor returns the most recent live NFO option quote captured inside the batched feed poll.
func (f *LiveDryFeed) OptionQuoteFor(tradingsymbol string) (models.OptionQuote, bool) {
	f.quotesMu.RLock()
	defer f.quotesMu.RUnlock()
	if f.lastOptQuotes == nil {
		return models.OptionQuote{}, false
	}
	q, ok := f.lastOptQuotes[tradingsymbol]
	return q, ok
}

// UpdateVWAP accumulates true volume-weighted VWAP using cumulative volume deltas.
// Exported for direct unit testing.
func (f *LiveDryFeed) UpdateVWAP(spot float64, cumVolume int64) float64 {
	if cumVolume > 0 {
		if f.prevCumVolume > 0 && cumVolume >= f.prevCumVolume {
			deltaVol := cumVolume - f.prevCumVolume
			if deltaVol > 0 {
				f.vwapPVSum += spot * float64(deltaVol)
				f.vwapVolSum += float64(deltaVol)
			}
		} else if f.prevCumVolume == 0 && f.vwapVolSum == 0 {
			// Seed initial tick with current snapshot price if no intraday history bootstrap exists yet.
			f.vwapPriceSum += spot
			f.vwapCount++
		}
		f.prevCumVolume = cumVolume
	} else {
		f.vwapPriceSum += spot
		f.vwapCount++
	}
	if f.vwapVolSum > 0 {
		return f.vwapPVSum / f.vwapVolSum
	}
	if f.vwapCount > 0 {
		return f.vwapPriceSum / float64(f.vwapCount)
	}
	return spot
}

func (f *LiveDryFeed) Next(ctx context.Context) (*models.MarketSnapshot, bool, error) {
	now := f.clk.Now()
	today := clock.TradingDateIST(now)
	spotSym := f.info.SpotInstrument

	expiryMode, product, minDTE := f.getExpiryPrefs()
	effectiveKey := fmt.Sprintf("%s:%s:%d", expiryMode, product, minDTE)

	batchSyms := make([]string, 0, 40)
	seen := make(map[string]bool)
	addSym := func(s string) {
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		batchSyms = append(batchSyms, s)
	}
	addSym(spotSym)
	addSym("NSE:INDIA VIX")
	for _, m := range f.cachedSyms {
		addSym("NFO:" + m.Tradingsymbol)
	}
	if f.trackSyms != nil {
		for _, s := range f.trackSyms() {
			if !strings.Contains(s, ":") {
				s = "NFO:" + s
			}
			addSym(s)
		}
	}

	allQuotes, err := f.kiteClient.MarketQuoteBatched(ctx, batchSyms...)
	if err != nil {
		return nil, true, fmt.Errorf("live quote fetch failed (%s): %w", spotSym, err)
	}
	spotQ, ok := allQuotes[spotSym]
	if !ok || spotQ.LTP <= 0 {
		return nil, true, fmt.Errorf("no quote returned for %s", spotSym)
	}

	spot := spotQ.LTP
	vix := 14.0
	if vq, ok := allQuotes["NSE:INDIA VIX"]; ok && vq.LTP > 0 {
		vix = vq.LTP
	}

	if f.sessionDate != today || f.spotOpen == 0 {
		f.sessionDate = today
		f.spotOpen = spotQ.Open
		if f.spotOpen <= 0 {
			f.spotOpen = spot
		}
		f.prevClose = spotQ.Close
		if f.prevClose <= 0 {
			f.prevClose = f.spotOpen
		}
		f.spotHigh = math.Max(spot, spotQ.High)
		f.spotLow = spotQ.Low
		if f.spotLow <= 0 {
			f.spotLow = spot
		}
		f.vixOpen = vix
		f.vwapPVSum, f.vwapVolSum, f.vwapPriceSum, f.vwapCount = 0, 0, 0, 0
		f.prevCumVolume = 0
		buf := math.Max(1.0, spot*0.002)
		f.orbHigh = math.Max(spot+buf, f.spotOpen+buf)
		f.orbLow = math.Min(spot-buf, f.spotOpen-buf)
		f.orbBootstrapped = false
		f.cachedATM = 0
		f.cachedSyms = nil
	}

	mins := clock.MinutesOfDayIST(now)
	if !f.orbBootstrapped && mins > 9*60+15 && f.info.InstrumentToken != "" && f.kiteClient.BinaryExists() {
		f.bootstrapORBAndVWAP(ctx, today, spot)
		f.orbBootstrapped = true
	}
	if f.trend7DBootDate != today && f.info.InstrumentToken != "" && f.kiteClient.BinaryExists() {
		f.bootstrapTrend7D(ctx, now, today, spot)
		f.trend7DBootDate = today
	}

	f.spotHigh = math.Max(f.spotHigh, spot)
	f.spotLow = math.Min(f.spotLow, spot)
	vwap := f.UpdateVWAP(spot, spotQ.Volume)

	if mins >= 9*60+15 && mins <= 9*60+30 {
		f.orbHigh = math.Max(f.orbHigh, spot)
		f.orbLow = math.Min(f.orbLow, spot)
	}

	strikeStep := f.info.DefaultStrikeStep
	if f.cachedStep > 0 {
		strikeStep = f.cachedStep
	}
	atm := RoundStrikeForStep(spot, strikeStep)
	expiry, dte := NextExpiryForUnderlying(now, f.underlying, expiryMode, product, minDTE)
	lotSize := f.lotSize

	needNewQuotes := false
	if f.cachedATM != atm || f.cachedExpiryMode != effectiveKey || len(f.cachedSyms) == 0 {
		if f.selectFromMasterCache(ctx, spot, today, now, expiryMode, product, minDTE, effectiveKey) {
			needNewQuotes = true
		}
	}
	if f.cachedExpiry != "" {
		expiry = f.cachedExpiry
		dte = f.cachedDTE
	}
	if f.cachedLot > 0 {
		lotSize = f.cachedLot
	}
	if f.cachedStep > 0 {
		strikeStep = f.cachedStep
	}

	if needNewQuotes && len(f.cachedSyms) > 0 {
		missing := make([]string, 0, len(f.cachedSyms))
		for _, m := range f.cachedSyms {
			full := "NFO:" + m.Tradingsymbol
			if _, ok := allQuotes[full]; !ok {
				missing = append(missing, full)
			}
		}
		if len(missing) > 0 {
			if extra, qerr := f.kiteClient.MarketQuoteBatched(ctx, missing...); qerr == nil {
				for k, v := range extra {
					allQuotes[k] = v
				}
			}
		}
	}

	chain := BuildOptionChain(now, f.underlying, spot, vix, expiry, dte, f.spreadPts)

	liveOptCount := 0
	metaBySym := make(map[string]kite.InstrumentMatch, len(f.cachedSyms))
	for _, m := range f.cachedSyms {
		metaBySym[m.Tradingsymbol] = m
	}
	latestSpots := make(map[string]models.Quote)
	latestOpts := make(map[string]models.OptionQuote)
	for fullSym, q := range allQuotes {
		if strings.HasPrefix(fullSym, "NSE:") && q.LTP > 0 {
			latestSpots[fullSym] = q
			continue
		}
		if !strings.HasPrefix(fullSym, "NFO:") || q.LTP <= 0 {
			continue
		}
		tsym := strings.TrimPrefix(fullSym, "NFO:")
		existing := chain[tsym]
		if meta, ok := metaBySym[tsym]; ok {
			existing.Strike = int(math.Round(meta.Strike))
			existing.OptionType = meta.InstrumentType
			existing.Expiry = meta.Expiry
			existing.DTE = computeDTE(now, meta.Expiry)
		} else if existing.Expiry == "" {
			existing.Expiry = expiry
			existing.DTE = dte
		}
		existing.Tradingsymbol = tsym
		existing.Exchange = "NFO"
		existing.LTP = q.LTP
		existing.Bid = q.Bid
		existing.Ask = q.Ask
		existing.OI = q.OI
		existing.Volume = q.Volume
		existing.BuyDepth = q.BuyDepth
		existing.SellDepth = q.SellDepth
		chain[tsym] = existing
		latestOpts[tsym] = existing
		liveOptCount++
	}
	f.quotesMu.Lock()
	f.lastSpotQuotes = latestSpots
	f.lastOptQuotes = latestOpts
	f.quotesMu.Unlock()

	quality := "LIVE_SPOT_MODEL"
	note := fmt.Sprintf("%s spot (%.2f) & VIX (%.2f) are LIVE from Zerodha; option premiums are Black-Scholes estimated.", f.underlying, spot, vix)
	if liveOptCount >= 4 {
		quality = "LIVE_KITE_OPTIONS"
		note = fmt.Sprintf("LIVE Zerodha %s spot, VIX, and %d real NFO option Bid/Ask + 5-level depth quotes (expiry %s, lot %d, step %d).", f.underlying, liveOptCount, expiry, lotSize, strikeStep)
	}
	if f.info.Category == "STOCK" {
		note += " Physical settlement: Long E-4, Short E-1."
	}

	f.stepIdx++
	return &models.MarketSnapshot{
		Timestamp:    now,
		Underlying:   f.underlying,
		Spot:         round2(spot),
		SpotOpen:     round2(f.spotOpen),
		SpotHigh:     round2(f.spotHigh),
		SpotLow:      round2(f.spotLow),
		PrevClose:    round2(f.prevClose),
		VWAP:         round2(vwap),
		ORBHigh:      round2(f.orbHigh),
		ORBLow:       round2(f.orbLow),
		VIX:          round2(vix),
		VIXOpen:      round2(f.vixOpen),
		ATR15:        round2(math.Max(spot*0.001, (f.spotHigh-f.spotLow)*0.22)),
		Trend7DPct:   round2(f.trend7DPct),
		Expiry:       expiry,
		DTE:          dte,
		TradingDTE:   risk.TradingDaysToExpiry(now, expiry),
		LotSize:      lotSize,
		StrikeStep:   strikeStep,
		IsStock:      f.info.Category == "STOCK",
		Quotes:       chain,
		Source:       "live-dry",
		StepIndex:    f.stepIdx,
		TotalSteps:   0,
		SessionLabel: fmt.Sprintf("%s • %s Live", today, f.underlying),
		DataQuality:  quality,
		DataNote:     note,
	}, true, nil
}

func (f *LiveDryFeed) bootstrapORBAndVWAP(ctx context.Context, today string, fallbackSpot float64) {
	bars, err := f.kiteClient.HistoricalCandles(ctx, f.info.InstrumentToken, "minute", today+" 09:15:00", today+" 15:30:00")
	if err != nil || len(bars) == 0 {
		return
	}
	orbHigh := 0.0
	orbLow := math.MaxFloat64
	pvSum := 0.0
	volSum := 0.0
	pSum := 0.0
	for i, b := range bars {
		m := clock.MinutesOfDayIST(b.Timestamp)
		if m >= 9*60+15 && m <= 9*60+30 {
			if b.High > orbHigh {
				orbHigh = b.High
			}
			if b.Low > 0 && b.Low < orbLow {
				orbLow = b.Low
			}
		}
		typ := (b.High + b.Low + b.Close) / 3.0
		if b.Volume > 0 {
			pvSum += typ * float64(b.Volume)
			volSum += float64(b.Volume)
		}
		pSum += typ
		if i == 0 && b.Open > 0 {
			f.spotOpen = b.Open
		}
		if b.High > f.spotHigh {
			f.spotHigh = b.High
		}
		if b.Low > 0 && (f.spotLow == 0 || b.Low < f.spotLow) {
			f.spotLow = b.Low
		}
	}
	if orbHigh > 0 && orbLow < math.MaxFloat64 {
		f.orbHigh = orbHigh
		f.orbLow = orbLow
	} else if fallbackSpot > 0 {
		f.orbHigh = fallbackSpot * 1.002
		f.orbLow = fallbackSpot * 0.998
	}
	if volSum > 0 {
		f.vwapPVSum = pvSum
		f.vwapVolSum = volSum
	} else if len(bars) > 0 {
		f.vwapPriceSum = pSum
		f.vwapCount = len(bars)
	}
}

// bootstrapTrend7D fetches the last 10 calendar days of daily candles once per trading day
// so P2's ±3.0% 7-day trend filter works in live-dry identically to replay.
func (f *LiveDryFeed) bootstrapTrend7D(ctx context.Context, now time.Time, today string, spot float64) {
	fromDay := now.In(clock.IST).AddDate(0, 0, -14).Format("2006-01-02")
	bars, err := f.kiteClient.HistoricalCandles(ctx, f.info.InstrumentToken, "day", fromDay+" 09:15:00", today+" 15:30:00")
	if err != nil || len(bars) == 0 {
		return
	}
	// Exclude today's partial candle if present so we compare against prior daily close.
	prior := make([]models.Candle, 0, len(bars))
	for _, b := range bars {
		if clock.TradingDateIST(b.Timestamp) < today && b.Close > 0 {
			prior = append(prior, b)
		}
	}
	if len(prior) == 0 {
		return
	}
	idx := 0
	if len(prior) > 7 {
		idx = len(prior) - 7
	}
	ref := prior[idx].Close
	if ref > 0 {
		f.trend7DPct = round2((spot - ref) / ref * 100.0)
	}
}

func (f *LiveDryFeed) selectFromMasterCache(ctx context.Context, spot float64, today string, now time.Time, expiryMode string, product models.ProductType, minDTE int, effectiveKey string) bool {
	u := f.info.Symbol
	allMatches := f.kiteClient.GetNFOInstrumentsForDay(ctx, today, u)
	if len(allMatches) == 0 {
		return false
	}

	expiries := make([]string, 0)
	expSeen := map[string]bool{}
	lotSize := 0
	for _, m := range allMatches {
		if strings.ToUpper(m.Name) != u || (m.InstrumentType != "CE" && m.InstrumentType != "PE") {
			continue
		}
		if m.Expiry < today {
			continue
		}
		if !expSeen[m.Expiry] {
			expSeen[m.Expiry] = true
			expiries = append(expiries, m.Expiry)
		}
		if m.LotSize > 0 && lotSize == 0 {
			lotSize = m.LotSize
		}
	}
	if len(expiries) == 0 {
		return false
	}
	sort.Strings(expiries)
	selectedExp := expiries[0]
	nearestDTE := computeDTE(now, expiries[0])
	if len(expiries) >= 2 {
		switch expiryMode {
		case "next":
			selectedExp = expiries[1]
		case "auto_roll":
			if (product == models.ProductNRML || f.info.Category == "STOCK") && nearestDTE <= minDTE {
				selectedExp = expiries[1]
			}
		}
	}

	type strikePair struct {
		strike int
		ce     *kite.InstrumentMatch
		pe     *kite.InstrumentMatch
	}
	byStrike := map[int]*strikePair{}
	for i := range allMatches {
		m := allMatches[i]
		if strings.ToUpper(m.Name) != u || m.Expiry != selectedExp || (m.InstrumentType != "CE" && m.InstrumentType != "PE") {
			continue
		}
		st := int(math.Round(m.Strike))
		if math.Abs(m.Strike-float64(st)) > 0.01 {
			continue
		}
		p := byStrike[st]
		if p == nil {
			p = &strikePair{strike: st}
			byStrike[st] = p
		}
		mc := m
		if m.InstrumentType == "CE" {
			p.ce = &mc
		} else {
			p.pe = &mc
		}
	}

	strikes := make([]int, 0, len(byStrike))
	for st := range byStrike {
		strikes = append(strikes, st)
	}
	sort.Ints(strikes)
	if len(strikes) == 0 {
		return false
	}

	bestIdx := 0
	bestDist := math.MaxFloat64
	for i, st := range strikes {
		d := math.Abs(float64(st) - spot)
		if d < bestDist {
			bestDist = d
			bestIdx = i
		}
	}
	startIdx := max(0, bestIdx-5)
	endIdx := min(len(strikes)-1, bestIdx+5)
	selectedStrikes := strikes[startIdx : endIdx+1]
	inferredStep := instruments.InferStepFromStrikes(selectedStrikes, f.info.DefaultStrikeStep)

	collected := make([]kite.InstrumentMatch, 0, len(selectedStrikes)*2)
	for _, st := range selectedStrikes {
		p := byStrike[st]
		if p.ce != nil {
			collected = append(collected, *p.ce)
		}
		if p.pe != nil {
			collected = append(collected, *p.pe)
		}
	}

	if len(collected) > 0 {
		f.cachedATM = strikes[bestIdx]
		f.cachedExpiry = selectedExp
		f.cachedExpiryMode = effectiveKey
		f.cachedDTE = computeDTE(now, selectedExp)
		f.cachedLot = lotSize
		f.cachedStep = inferredStep
		f.cachedSyms = collected
		return true
	}
	return false
}

func computeDTE(now time.Time, expiry string) int {
	exp, err := time.ParseInLocation("2006-01-02", expiry, clock.IST)
	if err != nil {
		return 1
	}
	nowDay := time.Date(now.In(clock.IST).Year(), now.In(clock.IST).Month(), now.In(clock.IST).Day(), 0, 0, 0, 0, clock.IST)
	days := int(exp.Sub(nowDay).Hours() / 24)
	return max(0, days)
}
