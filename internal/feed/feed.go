package feed

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/instruments"
	"kite-edge/internal/models"
)

// MarketFeed abstracts live dry-run, historical replay, and synthetic stress market data.
type MarketFeed interface {
	Name() string
	Mode() models.ExecutionMode
	Next(ctx context.Context) (*models.MarketSnapshot, bool, error) // bool=false when finite session ends
	Reset()
}

// RoundStrike rounds spot to the nearest exchange strike step (50 for NIFTY, 100 for BANKNIFTY).
func RoundStrike(spot float64, underlying string) int {
	step := StrikeStep(underlying)
	return int(math.Round(spot/float64(step))) * step
}

func StrikeStep(underlying string) int {
	return instruments.Lookup(underlying).DefaultStrikeStep
}

// RoundStrikeForStep rounds spot to the nearest strike step.
func RoundStrikeForStep(spot float64, step int) int {
	if step <= 0 {
		step = 50
	}
	return int(math.Round(spot/float64(step))) * step
}

// BuildOptionSymbol formats a clean NFO-style option symbol for simulation and display.
func BuildOptionSymbol(underlying string, expiry string, strike int, optType string) string {
	u := strings.ToUpper(strings.ReplaceAll(underlying, " ", ""))
	t, err := time.Parse("2006-01-02", expiry)
	expTag := strings.ReplaceAll(expiry, "-", "")
	if err == nil {
		expTag = strings.ToUpper(t.Format("02Jan06"))
	}
	return fmt.Sprintf("%s%s%d%s", u, expTag, strike, strings.ToUpper(optType))
}

// NextWeeklyExpiry returns the upcoming Tuesday expiry relative to ts (in IST), matching NSE Nifty schedule.
func NextWeeklyExpiry(ts time.Time) (string, int) {
	ist := ts.In(clock.IST)
	// Tuesday = 2
	days := (int(time.Tuesday) - int(ist.Weekday()) + 7) % 7
	if days == 0 && ist.Hour() >= 15 && ist.Minute() >= 30 {
		days = 7
	}
	exp := ist.AddDate(0, 0, days)
	return exp.Format("2006-01-02"), max(0, days)
}

// NextExpiryForMode selects nearest (expiries[0]), next (expiries[1]), or auto_roll relative to ts.
func NextExpiryForMode(ts time.Time, expiryMode string, product models.ProductType, minDTE int) (string, int) {
	expStr, dte := NextWeeklyExpiry(ts)
	roll := expiryMode == "next" || (expiryMode == "auto_roll" && product == models.ProductNRML && dte <= minDTE)
	if !roll {
		return expStr, dte
	}
	t, err := time.ParseInLocation("2006-01-02", expStr, clock.IST)
	if err != nil {
		return expStr, dte
	}
	nextExp := t.AddDate(0, 0, 7)
	return nextExp.Format("2006-01-02"), dte + 7
}

// BuildOptionChain generates realistic Black-Scholes priced CE/PE quotes around ATM with bid/ask spread.
func BuildOptionChain(ts time.Time, underlying string, spot, vix float64, expiry string, dte int, spreadPts float64) map[string]models.OptionQuote {
	step := StrikeStep(underlying)
	if spot > 0 && instruments.Lookup(underlying).Category == "STOCK" && step <= 0 {
		step = instruments.StepForPrice(spot)
	}
	atm := RoundStrikeForStep(spot, step)
	quotes := make(map[string]models.OptionQuote, 74)

	// Time to expiry in years, factoring intraday decay between 09:15 and 15:30 IST.
	mins := clock.MinutesOfDayIST(ts)
	sessionFrac := math.Max(0.05, math.Min(1.0, float64(15*60+30-mins)/375.0))
	tYears := math.Max(1.0/365.0/24.0, (float64(max(0, dte))+sessionFrac)/365.0)
	sigmaBase := math.Max(0.06, vix/100.0)
	r := 0.065

	for offset := -18; offset <= 18; offset++ {
		strike := atm + offset*step
		// Mild volatility smile/skew (puts slightly richer).
		moneyness := (float64(strike) - spot) / spot
		skew := 0.0
		if moneyness < 0 {
			skew = math.Min(0.08, math.Abs(moneyness)*0.9)
		} else {
			skew = math.Min(0.04, moneyness*0.35)
		}
		iv := sigmaBase * (1.0 + skew)

		for _, optType := range []string{"CE", "PE"} {
			price, delta := blackScholes(spot, float64(strike), tYears, r, iv, optType)
			price = math.Max(1.0, round2(price))
			halfSpread := math.Max(0.15, math.Max(spreadPts*0.5, price*0.0025))
			bid := math.Max(0.5, round2(price-halfSpread))
			ask := round2(price + halfSpread)
			sym := BuildOptionSymbol(underlying, expiry, strike, optType)
			distPenalty := math.Exp(-math.Abs(float64(offset)) * 0.25)
			oi := int64(2_800_000 * distPenalty)
			quotes[sym] = models.OptionQuote{
				Tradingsymbol: sym,
				Exchange:      "NFO",
				Strike:        strike,
				OptionType:    optType,
				Expiry:        expiry,
				DTE:           dte,
				LTP:           price,
				Bid:           bid,
				Ask:           ask,
				IV:            round2(iv * 100),
				Delta:         round2(delta),
				OI:            oi,
			}
		}
	}
	return quotes
}

// PriceSingleOption computes a deterministic Black-Scholes OptionQuote for an open leg
// whose expiry or strike falls outside the currently rolled chain window.
func PriceSingleOption(ts time.Time, underlying, tradingsymbol string, spot, vix float64, strike int, optType, expiry string, spreadPts float64) models.OptionQuote {
	exp, err := time.ParseInLocation("2006-01-02", expiry, clock.IST)
	dte := 0
	if err == nil {
		nowDay := time.Date(ts.In(clock.IST).Year(), ts.In(clock.IST).Month(), ts.In(clock.IST).Day(), 0, 0, 0, 0, clock.IST)
		dte = int(exp.Sub(nowDay).Hours() / 24)
	}
	mins := clock.MinutesOfDayIST(ts)
	if dte <= 0 && mins >= 15*60+30 {
		// Expired option settles at exact intrinsic value.
		intrinsic := 0.0
		if optType == "CE" {
			intrinsic = math.Max(0, spot-float64(strike))
		} else {
			intrinsic = math.Max(0, float64(strike)-spot)
		}
		p := round2(intrinsic)
		return models.OptionQuote{Tradingsymbol: tradingsymbol, Exchange: "NFO", Strike: strike, OptionType: optType, Expiry: expiry, DTE: dte, LTP: p, Bid: p, Ask: p}
	}
	sessionFrac := math.Max(0.05, math.Min(1.0, float64(15*60+30-mins)/375.0))
	tYears := math.Max(1.0/365.0/24.0, (float64(max(0, dte))+sessionFrac)/365.0)
	sigma := math.Max(0.06, vix/100.0)
	price, delta := blackScholes(spot, float64(strike), tYears, 0.065, sigma, optType)
	price = math.Max(0.5, round2(price))
	halfSpread := math.Max(0.15, math.Max(spreadPts*0.5, price*0.0025))
	return models.OptionQuote{
		Tradingsymbol: tradingsymbol,
		Exchange:      "NFO",
		Strike:        strike,
		OptionType:    optType,
		Expiry:        expiry,
		DTE:           dte,
		LTP:           price,
		Bid:           math.Max(0.5, round2(price-halfSpread)),
		Ask:           round2(price + halfSpread),
		IV:            round2(sigma * 100),
		Delta:         round2(delta),
	}
}

func blackScholes(s, k, t, r, sigma float64, optType string) (price, delta float64) {
	sqrtT := math.Sqrt(t)
	d1 := (math.Log(s/k) + (r+0.5*sigma*sigma)*t) / (sigma * sqrtT)
	d2 := d1 - sigma*sqrtT
	disc := math.Exp(-r * t)
	if optType == "CE" {
		price = s*normCDF(d1) - k*disc*normCDF(d2)
		delta = normCDF(d1)
	} else {
		price = k*disc*normCDF(-d2) - s*normCDF(-d1)
		delta = normCDF(d1) - 1.0
	}
	return price, delta
}

func normCDF(x float64) float64 {
	return 0.5 * (1.0 + math.Erf(x/math.Sqrt2))
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
