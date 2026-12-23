package feed

import (
	"context"
	"math"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
)

// StressFeed runs one of the 4 built-in deterministic stress scenarios with VirtualClock.
type StressFeed struct {
	vclk       *clock.VirtualClock
	scenario   models.StressScenario
	underlying string
	lotSize    int
	spreadPts  float64
	candles    []models.Candle
	idx        int
	vwapSum    float64
	spotHigh   float64
	spotLow    float64
	orbHigh    float64
	orbLow     float64
	vixOpen    float64
}

func NewStressFeed(vclk *clock.VirtualClock, scenario models.StressScenario, underlying string, lotSize int, spreadPts float64) *StressFeed {
	if scenario == "" {
		scenario = models.ScenarioFlashCrash
	}
	candles := buildStressCandles(scenario, 24000, 13.5)
	return &StressFeed{
		vclk:       vclk,
		scenario:   scenario,
		underlying: underlying,
		lotSize:    lotSize,
		spreadPts:  spreadPts,
		candles:    candles,
	}
}

func (f *StressFeed) Name() string               { return "Stress: " + string(f.scenario) }
func (f *StressFeed) Mode() models.ExecutionMode { return models.ModeStress }
func (f *StressFeed) Scenario() models.StressScenario { return f.scenario }

func (f *StressFeed) Reset() {
	f.idx = 0
	f.vwapSum = 0
	f.spotHigh = 0
	f.spotLow = 0
	f.orbHigh = 0
	f.orbLow = 0
	f.vixOpen = 0
	if len(f.candles) > 0 && f.vclk != nil {
		f.vclk.Set(f.candles[0].Timestamp)
	}
}

func (f *StressFeed) Next(_ context.Context) (*models.MarketSnapshot, bool, error) {
	if f.idx >= len(f.candles) {
		return nil, false, nil
	}
	c := f.candles[f.idx]
	if f.vclk != nil {
		f.vclk.Set(c.Timestamp)
	}
	if f.idx == 0 {
		f.spotHigh = c.High
		f.spotLow = c.Low
		f.orbHigh = c.Close + 22
		f.orbLow = c.Close - 22
		f.vixOpen = c.VIX
	}
	f.spotHigh = math.Max(f.spotHigh, c.High)
	f.spotLow = math.Min(f.spotLow, c.Low)
	f.vwapSum += (c.High + c.Low + c.Close) / 3.0
	vwap := f.vwapSum / float64(f.idx+1)

	if f.idx < 10 {
		f.orbHigh = math.Max(f.orbHigh, c.High)
		f.orbLow = math.Min(f.orbLow, c.Low)
	}
	atr := estimateATR(f.candles, f.idx, 10)
	expiry, dte := NextWeeklyExpiry(c.Timestamp)
	// During a flash crash liquidity vacuum (bars 20..25), market makers widen option bid-ask spreads sharply.
	chainSpread := f.spreadPts
	if f.scenario == models.ScenarioFlashCrash && f.idx >= 20 && f.idx <= 25 {
		chainSpread = math.Max(chainSpread, 22.0)
	}
	chain := BuildOptionChain(c.Timestamp, f.underlying, c.Close, c.VIX, expiry, dte, chainSpread)

	// In ai_outage, trigger simulated HTTP 503 / malformed JSON starting at minute 10.
	simOutage := f.scenario == models.ScenarioAIOutage && f.idx >= 10 && f.idx <= 55

	f.idx++
	return &models.MarketSnapshot{
		Timestamp:        c.Timestamp,
		Underlying:       f.underlying,
		Spot:             round2(c.Close),
		SpotOpen:         round2(f.candles[0].Open),
		SpotHigh:         round2(f.spotHigh),
		SpotLow:          round2(f.spotLow),
		PrevClose:        round2(f.candles[0].Open),
		VWAP:             round2(vwap),
		ORBHigh:          round2(f.orbHigh),
		ORBLow:           round2(f.orbLow),
		VIX:              round2(c.VIX),
		VIXOpen:          round2(f.vixOpen),
		ATR15:            round2(atr),
		Expiry:           expiry,
		DTE:              dte,
		LotSize:          f.lotSize,
		StrikeStep:       StrikeStep(f.underlying),
		Quotes:           chain,
		Source:           "stress:" + string(f.scenario),
		StepIndex:        f.idx,
		TotalSteps:       len(f.candles),
		SessionLabel:     "Stress • " + string(f.scenario),
		DataQuality:      "SYNTHETIC_STRESS",
		DataNote:         "Deterministic synthetic stress shock generated to test risk guards & Kill Switch.",
		SimulateAIOutage: simOutage,
	}, true, nil
}

func buildStressCandles(scenario models.StressScenario, baseSpot, baseVIX float64) []models.Candle {
	// Fixed deterministic virtual session date (never uses time.Now()).
	start := time.Date(2026, 12, 21, 9, 15, 0, 0, clock.IST)
	total := 75
	out := make([]models.Candle, 0, total)
	price := baseSpot

	for i := 0; i < total; i++ {
		ts := start.Add(time.Duration(i) * time.Minute)
		o := price
		cl := o
		vix := baseVIX

		switch scenario {
		case models.ScenarioFlashCrash:
			// Calm opening -> violent 2.6% drop + IV spike in 5 minutes (i=20..24) -> shock aftershocks.
			if i < 20 {
				cl = o + math.Sin(float64(i)*0.4)*2.5
				vix = baseVIX + 0.1
			} else if i < 25 {
				cl = o - 125.0 // 625 pts drop on 24000 (~2.6%)
				vix = baseVIX + float64(i-19)*2.4
			} else if i < 40 {
				cl = o - 14.0 + math.Sin(float64(i)*0.9)*18.0
				vix = baseVIX + 12.0 + math.Sin(float64(i)*0.5)*1.2
			} else {
				cl = o + math.Sin(float64(i)*0.3)*8.0
				vix = baseVIX + 9.0
			}

		case models.ScenarioVIXSurge:
			// Steady opening, then VIX expands from 13.5 to 22.8 mid-session.
			if i < 15 {
				cl = o + math.Sin(float64(i)*0.35)*3.0
				vix = baseVIX
			} else if i < 40 {
				cl = o + math.Sin(float64(i)*0.5)*12.0 - 4.0
				vix = baseVIX + float64(i-14)*0.37
			} else {
				cl = o + math.Sin(float64(i)*0.3)*6.0
				vix = baseVIX + 9.3
			}

		case models.ScenarioWhipsawChop:
			// Repeated false breakouts across VWAP / ORB.
			cycle := i % 10
			if cycle < 5 {
				cl = o + 18.0
			} else {
				cl = o - 18.5
			}
			vix = baseVIX + 1.2 + math.Abs(math.Sin(float64(i)*0.4))*1.8

		case models.ScenarioAIOutage:
			// Moderate market with AI HTTP 503 outage window (handled in Next()).
			cl = o + math.Sin(float64(i)*0.28)*4.5
			vix = baseVIX + 0.5 + math.Sin(float64(i)*0.12)*0.7
		}

		spread := 5.0
		if scenario == models.ScenarioFlashCrash && i >= 20 && i < 28 {
			spread = 28.0
		}
		hi := math.Max(o, cl) + spread
		lo := math.Min(o, cl) - spread
		out = append(out, models.Candle{
			Timestamp: ts,
			Open:      round2(o),
			High:      round2(hi),
			Low:       round2(lo),
			Close:     round2(cl),
			Volume:    int64(25000 + i*800),
			VIX:       round2(vix),
		})
		price = cl
	}
	return out
}
