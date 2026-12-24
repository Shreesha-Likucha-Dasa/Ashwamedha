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
	"kite-edge/internal/risk"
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

// FormatZerodhaNFOSymbol formats option tradingsymbols using official Zerodha Kite NFO conventions:
//   - Monthly expiry (last trading Tuesday of month): <UNDERLYING><YY><MMM><STRIKE><CE|PE> (e.g. NIFTY26DEC25500CE)
//   - Non-monthly weekly expiry (NIFTY): <UNDERLYING><YY><1-9|O|N|D><DD><STRIKE><CE|PE> (e.g. NIFTY26D0825500CE)
func FormatZerodhaNFOSymbol(underlying string, expiry string, strike int, optType string) string {
	u := strings.ToUpper(strings.ReplaceAll(underlying, " ", ""))
	ot := strings.ToUpper(optType)
	t, err := time.ParseInLocation("2006-01-02", expiry, clock.IST)
	if err != nil {
		return fmt.Sprintf("%s%s%d%s", u, strings.ReplaceAll(expiry, "-", ""), strike, ot)
	}
	yy := t.Format("06")
	monthlyExp := lastTuesdayOfMonth(t.Year(), t.Month()).Format("2006-01-02")
	if IsMonthlyOnlyUnderlying(u) || expiry == monthlyExp {
		mmm := strings.ToUpper(t.Format("Jan"))
		return fmt.Sprintf("%s%s%s%d%s", u, yy, mmm, strike, ot)
	}
	// Non-monthly weekly month code: 1-9 for Jan-Sep, O/N/D for Oct/Nov/Dec.
	var mCode string
	switch t.Month() {
	case time.October:
		mCode = "O"
	case time.November:
		mCode = "N"
	case time.December:
		mCode = "D"
	default:
		mCode = fmt.Sprintf("%d", int(t.Month()))
	}
	return fmt.Sprintf("%s%s%s%02d%d%s", u, yy, mCode, t.Day(), strike, ot)
}

// BuildOptionSymbol returns the official Zerodha NFO tradingsymbol format.
func BuildOptionSymbol(underlying string, expiry string, strike int, optType string) string {
	return FormatZerodhaNFOSymbol(underlying, expiry, strike, optType)
}

// NextWeeklyExpiry returns the upcoming Tuesday expiry (shifted backward to Monday if Tuesday is an NSE holiday).
func NextWeeklyExpiry(ts time.Time) (string, int) {
	ist := ts.In(clock.IST)
	nowDay := time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, clock.IST)
	days := (int(time.Tuesday) - int(ist.Weekday()) + 7) % 7
	exp := risk.AdjustToTradingDay(nowDay.AddDate(0, 0, days))
	if exp.Before(nowDay) || (exp.Equal(nowDay) && (ist.Hour() > 15 || (ist.Hour() == 15 && ist.Minute() >= 30))) {
		nextTue := nowDay.AddDate(0, 0, days+7)
		exp = risk.AdjustToTradingDay(nextTue)
	}
	dte := int(math.Round(exp.Sub(nowDay).Hours() / 24))
	return exp.Format("2006-01-02"), max(0, dte)
}

// lastTuesdayOfMonth returns the last Tuesday of (year, month) in IST, shifted backward if an NSE holiday.
func lastTuesdayOfMonth(year int, month time.Month) time.Time {
	lastDay := time.Date(year, month+1, 0, 0, 0, 0, 0, clock.IST)
	back := (int(lastDay.Weekday()) - int(time.Tuesday) + 7) % 7
	return risk.AdjustToTradingDay(lastDay.AddDate(0, 0, -back))
}

// LastTuesdayExpiry returns the active monthly expiry (last Tuesday of the month) relative to ts (in IST).
// Per NSE 2025/2026 rules, BANKNIFTY and ALL NIFTY 50 stocks have monthly-only expiries (no weekly contracts).
func LastTuesdayExpiry(ts time.Time) (string, int) {
	ist := ts.In(clock.IST)
	nowDay := time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, clock.IST)
	exp := lastTuesdayOfMonth(ist.Year(), ist.Month())
	if exp.Before(nowDay) || (exp.Equal(nowDay) && (ist.Hour() > 15 || (ist.Hour() == 15 && ist.Minute() >= 30))) {
		nextMonth := time.Date(ist.Year(), ist.Month()+1, 1, 0, 0, 0, 0, clock.IST)
		exp = lastTuesdayOfMonth(nextMonth.Year(), nextMonth.Month())
	}
	dte := int(math.Round(exp.Sub(nowDay).Hours() / 24))
	return exp.Format("2006-01-02"), max(0, dte)
}

// NextMonthlyAfter returns the monthly last-Tuesday expiry strictly after currentExpiry.
func NextMonthlyAfter(currentExpiry string) string {
	t, err := time.ParseInLocation("2006-01-02", currentExpiry, clock.IST)
	if err != nil {
		return currentExpiry
	}
	nextMonth := time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, clock.IST)
	return lastTuesdayOfMonth(nextMonth.Year(), nextMonth.Month()).Format("2006-01-02")
}

// IsMonthlyOnlyUnderlying returns true for BANKNIFTY and all NIFTY 50 stocks (false only for NIFTY weekly).
func IsMonthlyOnlyUnderlying(underlying string) bool {
	u := strings.ToUpper(strings.TrimSpace(underlying))
	return u != "NIFTY" && u != "NIFTY 50" && u != "NIFTY50"
}

// NextExpiryForMode keeps backward compatibility (uses NIFTY weekly schedule).
func NextExpiryForMode(ts time.Time, expiryMode string, product models.ProductType, minDTE int) (string, int) {
	return NextExpiryForUnderlying(ts, "NIFTY", expiryMode, product, minDTE)
}

// NextExpiryForUnderlying returns the accurate NSE expiry:
//   - NIFTY: weekly Tuesday expiries.
//   - BANKNIFTY and all Stocks: monthly last-Tuesday expiries only.
func NextExpiryForUnderlying(ts time.Time, underlying, expiryMode string, product models.ProductType, minDTE int) (string, int) {
	return NextExpiryForStrategy(ts, underlying, expiryMode, product, minDTE, false)
}

// NextExpiryForStrategy chooses monthly expiry for all symbols (including NIFTY) when forceMonthly is true
// (matching Straddle Lab's P1-P4 monthly-only calendar), else falls back to weekly NIFTY / monthly stocks+BANKNIFTY.
func NextExpiryForStrategy(ts time.Time, underlying, expiryMode string, product models.ProductType, minDTE int, forceMonthly bool) (string, int) {
	ist := ts.In(clock.IST)
	nowDay := time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, clock.IST)

	if forceMonthly || IsMonthlyOnlyUnderlying(underlying) {
		expStr, dte := LastTuesdayExpiry(ts)
		roll := expiryMode == "next" || (expiryMode == "auto_roll" && product == models.ProductNRML && dte <= minDTE)
		if !roll {
			return expStr, dte
		}
		nextStr := NextMonthlyAfter(expStr)
		nextT, err := time.ParseInLocation("2006-01-02", nextStr, clock.IST)
		if err != nil {
			return expStr, dte
		}
		return nextStr, max(0, int(math.Round(nextT.Sub(nowDay).Hours()/24)))
	}

	expStr, dte := NextWeeklyExpiry(ts)
	roll := expiryMode == "next" || (expiryMode == "auto_roll" && product == models.ProductNRML && dte <= minDTE)
	if !roll {
		return expStr, dte
	}
	t, err := time.ParseInLocation("2006-01-02", expStr, clock.IST)
	if err != nil {
		return expStr, dte
	}
	// Advance strictly to the following week's Tuesday (handles holiday-shifted Monday like
	// 2026-03-30 -> curWeekTue 2026-03-31 -> nextWeekTue 2026-04-07), then shift backward if
	// that Tuesday is also an NSE holiday.
	daysToCurWeekTue := (int(time.Tuesday) - int(t.Weekday()) + 7) % 7
	nextWeekTue := t.AddDate(0, 0, daysToCurWeekTue+7)
	nextExp := risk.AdjustToTradingDay(nextWeekTue)
	return nextExp.Format("2006-01-02"), max(0, int(math.Round(nextExp.Sub(nowDay).Hours()/24)))
}

// BuildSyntheticDepth constructs realistic 5-level buy/sell order-book depth around bid/ask.
func BuildSyntheticDepth(bid, ask float64, lotSize int, illiquid bool) (buyDepth, sellDepth []models.DepthLevel) {
	if illiquid {
		return nil, nil
	}
	if lotSize <= 0 {
		lotSize = 65
	}
	buyDepth = make([]models.DepthLevel, 5)
	sellDepth = make([]models.DepthLevel, 5)
	tick := 0.05
	stepMults := []int{10, 14, 18, 22, 30}
	for i := 0; i < 5; i++ {
		bp := risk.SnapTick05(bid - float64(i)*tick*2)
		ap := risk.SnapTick05(ask + float64(i)*tick*2)
		q := lotSize * stepMults[i]
		buyDepth[i] = models.DepthLevel{Price: bp, Quantity: q, Orders: 3 + i*2}
		sellDepth[i] = models.DepthLevel{Price: ap, Quantity: q, Orders: 3 + i*2}
	}
	return buyDepth, sellDepth
}

// BuildOptionChain generates realistic Black-Scholes priced CE/PE quotes around ATM with 5-level depth.
func BuildOptionChain(ts time.Time, underlying string, spot, vix float64, expiry string, dte int, spreadPts float64) map[string]models.OptionQuote {
	info := instruments.Lookup(underlying)
	step := info.DefaultStrikeStep
	if spot > 0 && info.Category == "STOCK" && step <= 0 {
		step = instruments.StepForPrice(spot)
	}
	atm := RoundStrikeForStep(spot, step)
	quotes := make(map[string]models.OptionQuote, 74)
	lotSize := info.DefaultLotSize
	if lotSize <= 0 {
		lotSize = 65
	}

	mins := clock.MinutesOfDayIST(ts)
	sessionFrac := math.Max(0.05, math.Min(1.0, float64(15*60+30-mins)/375.0))
	tYears := math.Max(1.0/365.0/24.0, (float64(max(0, dte))+sessionFrac)/365.0)
	sigmaBase := math.Max(0.06, vix/100.0)
	r := 0.065

	for offset := -18; offset <= 18; offset++ {
		strike := atm + offset*step
		if strike <= 0 {
			continue
		}
		moneyness := (float64(strike) - spot) / math.Max(1, spot)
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
			// Normal liquid NSE option spreads scale with price (~0.5% round-trip), floored at ₹0.05 tick.
			// Explicit wide stress spreadPts (> 1.0, e.g. 22.0 during flash_crash) always widens spreads.
			halfSpread := math.Max(0.05, price*0.0025)
			if spreadPts > 1.0 {
				halfSpread = math.Max(halfSpread, spreadPts*0.5)
			}
			bid := risk.SnapTick05(math.Max(0.5, price-halfSpread))
			ask := risk.SnapTick05(price + halfSpread)
			sym := BuildOptionSymbol(underlying, expiry, strike, optType)
			distPenalty := math.Exp(-math.Abs(float64(offset)) * 0.25)
			oi := int64(2_800_000 * distPenalty)
			vol := int64(math.Max(25, 22000*distPenalty))
			buyD, sellD := BuildSyntheticDepth(bid, ask, lotSize, false)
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
				Volume:        vol,
				BuyDepth:      buyD,
				SellDepth:     sellD,
			}
		}
	}
	return quotes
}

// PriceSingleOption computes a deterministic Black-Scholes OptionQuote for an open leg
// whose expiry or strike falls outside the currently rolled chain window.
func PriceSingleOption(ts time.Time, underlying, tradingsymbol string, spot, vix float64, strike int, optType, expiry string, spreadPts float64) models.OptionQuote {
	info := instruments.Lookup(underlying)
	exp, err := time.ParseInLocation("2006-01-02", expiry, clock.IST)
	dte := 0
	if err == nil {
		nowDay := time.Date(ts.In(clock.IST).Year(), ts.In(clock.IST).Month(), ts.In(clock.IST).Day(), 0, 0, 0, 0, clock.IST)
		dte = int(exp.Sub(nowDay).Hours() / 24)
	}
	mins := clock.MinutesOfDayIST(ts)
	if dte <= 0 && mins >= 15*60+30 {
		intrinsic := 0.0
		if optType == "CE" {
			intrinsic = math.Max(0, spot-float64(strike))
		} else {
			intrinsic = math.Max(0, float64(strike)-spot)
		}
		p := round2(intrinsic)
		buyD, sellD := BuildSyntheticDepth(p, p, info.DefaultLotSize, false)
		return models.OptionQuote{
			Tradingsymbol: tradingsymbol, Exchange: "NFO", Strike: strike, OptionType: optType,
			Expiry: expiry, DTE: dte, LTP: p, Bid: p, Ask: p, Volume: 100, BuyDepth: buyD, SellDepth: sellD,
		}
	}
	sessionFrac := math.Max(0.05, math.Min(1.0, float64(15*60+30-mins)/375.0))
	tYears := math.Max(1.0/365.0/24.0, (float64(max(0, dte))+sessionFrac)/365.0)
	sigma := math.Max(0.06, vix/100.0)
	price, delta := blackScholes(spot, float64(strike), tYears, 0.065, sigma, optType)
	price = math.Max(0.5, round2(price))
	halfSpread := math.Max(0.05, price*0.0025)
	if spreadPts > 1.0 {
		halfSpread = math.Max(halfSpread, spreadPts*0.5)
	}
	bid := risk.SnapTick05(math.Max(0.5, price-halfSpread))
	ask := risk.SnapTick05(price + halfSpread)
	buyD, sellD := BuildSyntheticDepth(bid, ask, info.DefaultLotSize, false)
	return models.OptionQuote{
		Tradingsymbol: tradingsymbol,
		Exchange:      "NFO",
		Strike:        strike,
		OptionType:    optType,
		Expiry:        expiry,
		DTE:           dte,
		LTP:           price,
		Bid:           bid,
		Ask:           ask,
		IV:            round2(sigma * 100),
		Delta:         round2(delta),
		Volume:        100,
		BuyDepth:      buyD,
		SellDepth:     sellD,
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
