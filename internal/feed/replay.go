package feed

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/instruments"
	"kite-edge/internal/models"
)

// ReplayFeed replays 1-minute historical candles (single day or multi-day range) using a VirtualClock.
type ReplayFeed struct {
	vclk        *clock.VirtualClock
	underlying  string
	lotSize     int
	spreadPts   float64
	label       string
	dataQuality string
	dataNote    string
	candles        []models.Candle
	getExpiryPrefs func() (string, models.ProductType, int)
	idx            int
	currDate    string
	dayStartIdx int
	vwapSum     float64
	vwapCount   int
	spotOpen    float64
	spotHigh    float64
	spotLow     float64
	prevClose   float64
	orbHigh     float64
	orbLow      float64
	vixOpen     float64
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
	// Clean intraday rollover across multi-day date ranges while positional NRML legs stay open!
	if dayStr != f.currDate {
		if f.idx > 0 {
			f.prevClose = f.candles[f.idx-1].Close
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
	atr := estimateATR(f.candles, f.idx, 15)
	expMode, prod, minDTE := f.getExpiryPrefs()
	expiry, dte := NextExpiryForMode(c.Timestamp, expMode, prod, minDTE)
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
		Expiry:       expiry,
		DTE:          dte,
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

// BuildSampleSessionCandles generates a deterministic 1-day Nifty session (fallback when offline).
func BuildSampleSessionCandles(dateStr string, baseSpot, baseVIX float64) []models.Candle {
	day, err := time.ParseInLocation("2006-01-02", dateStr, clock.IST)
	if err != nil {
		day = time.Date(2026, 12, 22, 0, 0, 0, 0, clock.IST)
	}
	start := time.Date(day.Year(), day.Month(), day.Day(), 9, 15, 0, 0, clock.IST)
	total := 375
	out := make([]models.Candle, 0, total)
	price := baseSpot
	for i := 0; i < total; i++ {
		ts := start.Add(time.Duration(i) * time.Minute)
		drift := 0.0
		vix := baseVIX
		switch {
		case i < 90:
			drift = math.Sin(float64(i)*0.22) * 3.8
			vix = baseVIX + math.Sin(float64(i)*0.08)*0.25
		case i < 195:
			drift = 1.45 + math.Sin(float64(i)*0.31)*2.5
			vix = baseVIX + 0.6 + float64(i-90)*0.008
		case i < 290:
			drift = -0.55 + math.Sin(float64(i)*0.19)*3.0
			vix = baseVIX + 1.0 - float64(i-195)*0.007
		default:
			drift = math.Sin(float64(i)*0.25) * 2.1
			vix = baseVIX - 0.35
		}
		o := price
		cl := o + drift
		hi := math.Max(o, cl) + 4.5 + math.Abs(math.Cos(float64(i)*0.41))*4.0
		lo := math.Min(o, cl) - 4.5 - math.Abs(math.Sin(float64(i)*0.37))*4.0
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
