package feed

import (
	"context"
	"math"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/instruments"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// StressFeed runs one of the 5 built-in deterministic stress scenarios with VirtualClock.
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
	baseSpot := 24000.0
	if info := instruments.Lookup(underlying); info.Category == "STOCK" && info.FallbackSpot > 0 {
		baseSpot = info.FallbackSpot
	}
	candles := buildStressCandles(scenario, baseSpot, 13.5)
	return &StressFeed{
		vclk:       vclk,
		scenario:   scenario,
		underlying: underlying,
		lotSize:    lotSize,
		spreadPts:  spreadPts,
		candles:    candles,
	}
}

func (f *StressFeed) Name() string                  { return "Stress: " + string(f.scenario) }
func (f *StressFeed) Mode() models.ExecutionMode    { return models.ModeStress }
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
		f.orbHigh = c.Close + math.Max(1.0, c.Close*0.0009)
		f.orbLow = c.Close - math.Max(1.0, c.Close*0.0009)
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
	expiry, dte := NextExpiryForUnderlying(c.Timestamp, f.underlying, "auto_roll", models.ProductMIS, 1)
	info := instruments.Lookup(f.underlying)

	chainSpread := f.spreadPts
	if f.scenario == models.ScenarioFlashCrash && f.idx >= 20 && f.idx <= 25 {
		chainSpread = math.Max(chainSpread, 22.0)
	}
	chain := BuildOptionChain(c.Timestamp, f.underlying, c.Close, c.VIX, expiry, dte, chainSpread)

	// Scenario #5: `illiquid_exit` widens Bid-Ask to 20% and empties order-book depth on exit (bars >= 20).
	illiquidNow := f.scenario == models.ScenarioIlliquidExit && f.idx >= 20
	if illiquidNow {
		for sym, q := range chain {
			mid := math.Max(1.0, q.LTP)
			q.Bid = risk.SnapTick05(mid * 0.90)
			q.Ask = risk.SnapTick05(mid * 1.10)
			q.BuyDepth = nil
			q.SellDepth = nil
			q.Volume = 0
			chain[sym] = q
		}
	}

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
		TradingDTE:       risk.TradingDaysToExpiry(c.Timestamp, expiry),
		LotSize:          f.lotSize,
		StrikeStep:       info.DefaultStrikeStep,
		IsStock:          info.Category == "STOCK",
		Quotes:           chain,
		Source:           "stress:" + string(f.scenario),
		StepIndex:        f.idx,
		TotalSteps:       len(f.candles),
		SessionLabel:     "Stress • " + string(f.scenario),
		DataQuality:      "SYNTHETIC_STRESS",
		DataNote:         "Deterministic synthetic stress shock generated to test risk guards & Kill Switch.",
		SimulateAIOutage: simOutage,
		IlliquidExit:     illiquidNow,
	}, true, nil
}

func buildStressCandles(scenario models.StressScenario, baseSpot, baseVIX float64) []models.Candle {
	start := time.Date(2026, 12, 21, 9, 15, 0, 0, clock.IST)
	total := 75
	out := make([]models.Candle, 0, total)
	price := baseSpot
	scale := baseSpot / 24000.0
	if scale <= 0 {
		scale = 1
	}

	for i := 0; i < total; i++ {
		ts := start.Add(time.Duration(i) * time.Minute)
		o := price
		cl := o
		vix := baseVIX

		switch scenario {
		case models.ScenarioFlashCrash:
			if i < 20 {
				cl = o + math.Sin(float64(i)*0.4)*2.5*scale
				vix = baseVIX + 0.1
			} else if i < 25 {
				cl = o - 125.0*scale
				vix = baseVIX + float64(i-19)*2.4
			} else if i < 40 {
				cl = o + (-14.0+math.Sin(float64(i)*0.9)*18.0)*scale
				vix = baseVIX + 12.0 + math.Sin(float64(i)*0.5)*1.2
			} else {
				cl = o + math.Sin(float64(i)*0.3)*8.0*scale
				vix = baseVIX + 9.0
			}

		case models.ScenarioVIXSurge:
			if i < 15 {
				cl = o + math.Sin(float64(i)*0.35)*3.0*scale
				vix = baseVIX
			} else if i < 40 {
				cl = o + (math.Sin(float64(i)*0.5)*12.0-4.0)*scale
				vix = baseVIX + float64(i-14)*0.37
			} else {
				cl = o + math.Sin(float64(i)*0.3)*6.0*scale
				vix = baseVIX + 9.3
			}

		case models.ScenarioWhipsawChop:
			cycle := i % 10
			if cycle < 5 {
				cl = o + 18.0*scale
			} else {
				cl = o - 18.5*scale
			}
			vix = baseVIX + 1.2 + math.Abs(math.Sin(float64(i)*0.4))*1.8

		case models.ScenarioAIOutage:
			cl = o + math.Sin(float64(i)*0.28)*4.5*scale
			vix = baseVIX + 0.5 + math.Sin(float64(i)*0.12)*0.7

		case models.ScenarioIlliquidExit:
			// Calm entry window (bars 0..19) followed by sudden shock + zero liquidity depth (bars 20+).
			if i < 20 {
				cl = o + math.Sin(float64(i)*0.3)*2.0*scale
				vix = baseVIX + 0.1
			} else if i < 26 {
				cl = o - 110.0*scale
				vix = baseVIX + float64(i-19)*2.8
			} else {
				cl = o + math.Sin(float64(i)*0.2)*6.0*scale
				vix = baseVIX + 14.0
			}
		}

		spread := 5.0 * scale
		if (scenario == models.ScenarioFlashCrash || scenario == models.ScenarioIlliquidExit) && i >= 20 && i < 28 {
			spread = 28.0 * scale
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
