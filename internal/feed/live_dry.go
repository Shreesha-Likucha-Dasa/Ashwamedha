package feed

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/instruments"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
)

// LiveDryFeed fetches real NSE spot quotes (index OR NIFTY 50 stock) AND real NFO option quotes
// (bid/ask/ltp/oi/lot_size/expiry) via `kite --json market search` + `kite --json market quote`.
type LiveDryFeed struct {
	clk         clock.Clock
	kiteClient  *kite.Client
	underlying  string
	info        models.InstrumentInfo
	lotSize     int
	spreadPts   float64
	spotOpen    float64
	spotHigh    float64
	spotLow     float64
	prevClose   float64
	vixOpen     float64
	vwapSum     float64
	vwapCount   int
	orbHigh     float64
	orbLow      float64
	stepIdx     int
	sessionDate string
	trackSyms   func() []string

	// Cached live NFO contract lookup for current ATM + expiry mode.
	cachedATM        int
	cachedExpiry     string
	cachedExpiryMode string
	cachedDTE        int
	cachedLot        int
	cachedStep       int
	cachedSyms       []kite.InstrumentMatch
	lastLookupAt     time.Time
	getExpiryPrefs   func() (string, models.ProductType, int)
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
	f.vwapSum, f.vwapCount = 0, 0
	f.orbHigh, f.orbLow = 0, 0
	f.stepIdx = 0
	f.sessionDate = ""
	f.cachedATM = 0
	f.cachedExpiry = ""
	f.cachedStep = 0
	f.cachedSyms = nil
}

func (f *LiveDryFeed) Next(ctx context.Context) (*models.MarketSnapshot, bool, error) {
	spotSym := f.info.SpotInstrument
	baseQuotes, err := f.kiteClient.MarketQuote(ctx, spotSym, "NSE:INDIA VIX")
	if err != nil {
		return nil, true, fmt.Errorf("live quote fetch failed (%s): %w", spotSym, err)
	}
	spotQ, ok := baseQuotes[spotSym]
	if !ok || spotQ.LTP <= 0 {
		return nil, true, fmt.Errorf("no quote returned for %s", spotSym)
	}

	now := f.clk.Now()
	today := clock.TradingDateIST(now)
	spot := spotQ.LTP
	vix := 14.0
	if vq, ok := baseQuotes["NSE:INDIA VIX"]; ok && vq.LTP > 0 {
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
		f.vwapSum, f.vwapCount = 0, 0
		buf := math.Max(1.0, spot*0.002)
		f.orbHigh = math.Max(spot+buf, f.spotOpen+buf)
		f.orbLow = math.Min(spot-buf, f.spotOpen-buf)
		f.cachedATM = 0
		f.cachedSyms = nil
	}

	f.spotHigh = math.Max(f.spotHigh, spot)
	f.spotLow = math.Min(f.spotLow, spot)
	f.vwapSum += spot
	f.vwapCount++
	vwap := f.vwapSum / float64(f.vwapCount)

	mins := clock.MinutesOfDayIST(now)
	if mins >= 9*60+15 && mins <= 9*60+30 {
		f.orbHigh = math.Max(f.orbHigh, spot)
		f.orbLow = math.Min(f.orbLow, spot)
	}

	expiryMode, product, minDTE := f.getExpiryPrefs()
	effectiveKey := fmt.Sprintf("%s:%s:%d", expiryMode, product, minDTE)

	strikeStep := f.info.DefaultStrikeStep
	if f.cachedStep > 0 {
		strikeStep = f.cachedStep
	}
	atm := RoundStrikeForStep(spot, strikeStep)
	expiry, dte := NextExpiryForMode(now, expiryMode, product, minDTE)
	lotSize := f.lotSize

	if f.cachedATM != atm || f.cachedExpiryMode != effectiveKey || len(f.cachedSyms) == 0 || now.Sub(f.lastLookupAt) > 30*time.Minute {
		f.refreshOptionContracts(ctx, spot, today, now, expiryMode, product, minDTE, effectiveKey)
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

	nfoFetch := make([]string, 0, len(f.cachedSyms)+6)
	seen := make(map[string]bool)
	for _, m := range f.cachedSyms {
		full := "NFO:" + m.Tradingsymbol
		if !seen[full] {
			seen[full] = true
			nfoFetch = append(nfoFetch, full)
		}
	}
	if f.trackSyms != nil {
		for _, s := range f.trackSyms() {
			if !strings.Contains(s, ":") {
				s = "NFO:" + s
			}
			if !seen[s] {
				seen[s] = true
				nfoFetch = append(nfoFetch, s)
			}
		}
	}

	chain := BuildOptionChain(now, f.underlying, spot, vix, expiry, dte, f.spreadPts)

	// Overlay REAL live NFO option quotes directly from Zerodha Kite CLI.
	liveOptCount := 0
	if len(nfoFetch) > 0 {
		if optQuotes, err := f.kiteClient.MarketQuote(ctx, nfoFetch...); err == nil {
			metaBySym := make(map[string]kite.InstrumentMatch, len(f.cachedSyms))
			for _, m := range f.cachedSyms {
				metaBySym[m.Tradingsymbol] = m
			}
			for fullSym, q := range optQuotes {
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
				} else {
					existing.Expiry = expiry
					existing.DTE = dte
				}
				existing.Tradingsymbol = tsym
				existing.Exchange = "NFO"
				existing.LTP = q.LTP
				existing.Bid = q.Bid
				existing.Ask = q.Ask
				existing.OI = q.OI
				chain[tsym] = existing
				liveOptCount++
			}
		}
	}

	quality := "LIVE_SPOT_MODEL"
	note := fmt.Sprintf("%s spot (%.2f) & VIX (%.2f) are LIVE from Zerodha; option premiums are Black-Scholes estimated.", f.underlying, spot, vix)
	if liveOptCount >= 4 {
		quality = "LIVE_KITE_OPTIONS"
		note = fmt.Sprintf("LIVE Zerodha %s spot, VIX, and %d real NFO option Bid/Ask quotes (expiry %s, lot %d, step %d).", f.underlying, liveOptCount, expiry, lotSize, strikeStep)
	}
	if f.info.Category == "STOCK" {
		note += " Note: Stock F&O contracts are physically settled at expiry."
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
		Expiry:       expiry,
		DTE:          dte,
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

func (f *LiveDryFeed) refreshOptionContracts(ctx context.Context, spot float64, today string, now time.Time, expiryMode string, product models.ProductType, minDTE int, effectiveKey string) {
	u := f.info.Symbol
	// Fetch option chain entries for this index/stock directly from Kite's instrument master.
	allMatches, err := f.kiteClient.SearchInstruments(ctx, u, "NFO", 0)
	if err != nil || len(allMatches) == 0 {
		return
	}

	expiries := make([]string, 0)
	expSeen := map[string]bool{}
	lotSize := 0
	for _, m := range allMatches {
		if m.Name != u || (m.InstrumentType != "CE" && m.InstrumentType != "PE") {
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
		return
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
	nearestExp := selectedExp

	// Collect all unique integer strikes for nearest expiry and pick the 11 closest around spot (±5).
	type strikePair struct {
		strike int
		ce     *kite.InstrumentMatch
		pe     *kite.InstrumentMatch
	}
	byStrike := map[int]*strikePair{}
	for i := range allMatches {
		m := allMatches[i]
		if m.Name != u || m.Expiry != nearestExp || (m.InstrumentType != "CE" && m.InstrumentType != "PE") {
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
		return
	}

	// Find index closest to spot.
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
		f.cachedExpiry = nearestExp
		f.cachedExpiryMode = effectiveKey
		f.cachedDTE = computeDTE(now, nearestExp)
		f.cachedLot = lotSize
		f.cachedStep = inferredStep
		f.cachedSyms = collected
		f.lastLookupAt = now
	}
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
