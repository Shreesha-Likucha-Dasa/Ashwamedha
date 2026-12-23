package instruments

import (
	"math"
	"strings"

	"kite-edge/internal/models"
)

// All contains Indices (NIFTY, BANKNIFTY) plus all 50 NIFTY 50 F&O stocks.
// Verified tokens for the original 26 instruments are preserved; LiveDryFeed refreshes exact
// expiry, lot size, strike step, and tokens dynamically from Kite's NFO instrument master once per day.
var All = []models.InstrumentInfo{
	// Indices (cash-settled)
	{Symbol: "NIFTY", DisplayName: "NIFTY 50 Index", SpotInstrument: "NSE:NIFTY 50", InstrumentToken: "256265", Category: "INDEX", DefaultLotSize: 65, DefaultStrikeStep: 50, FallbackSpot: 25500},
	{Symbol: "BANKNIFTY", DisplayName: "NIFTY BANK Index", SpotInstrument: "NSE:NIFTY BANK", InstrumentToken: "260105", Category: "INDEX", DefaultLotSize: 30, DefaultStrikeStep: 100, FallbackSpot: 55000},

	// Verified NIFTY 50 F&O Stocks (physical settlement near expiry)
	{Symbol: "RELIANCE", DisplayName: "Reliance Industries", SpotInstrument: "NSE:RELIANCE", InstrumentToken: "738561", Category: "STOCK", DefaultLotSize: 500, DefaultStrikeStep: 20, FallbackSpot: 1300},
	{Symbol: "HDFCBANK", DisplayName: "HDFC Bank", SpotInstrument: "NSE:HDFCBANK", InstrumentToken: "341249", Category: "STOCK", DefaultLotSize: 650, DefaultStrikeStep: 20, FallbackSpot: 1700},
	{Symbol: "ICICIBANK", DisplayName: "ICICI Bank", SpotInstrument: "NSE:ICICIBANK", InstrumentToken: "1270529", Category: "STOCK", DefaultLotSize: 700, DefaultStrikeStep: 20, FallbackSpot: 1300},
	{Symbol: "INFY", DisplayName: "Infosys", SpotInstrument: "NSE:INFY", InstrumentToken: "408065", Category: "STOCK", DefaultLotSize: 400, DefaultStrikeStep: 20, FallbackSpot: 1850},
	{Symbol: "TCS", DisplayName: "Tata Consultancy", SpotInstrument: "NSE:TCS", InstrumentToken: "2953217", Category: "STOCK", DefaultLotSize: 225, DefaultStrikeStep: 50, FallbackSpot: 4100},
	{Symbol: "ITC", DisplayName: "ITC", SpotInstrument: "NSE:ITC", InstrumentToken: "424961", Category: "STOCK", DefaultLotSize: 1725, DefaultStrikeStep: 5, FallbackSpot: 470},
	{Symbol: "LT", DisplayName: "Larsen & Toubro", SpotInstrument: "NSE:LT", InstrumentToken: "2939649", Category: "STOCK", DefaultLotSize: 175, DefaultStrikeStep: 50, FallbackSpot: 3600},
	{Symbol: "SBIN", DisplayName: "State Bank of India", SpotInstrument: "NSE:SBIN", InstrumentToken: "779521", Category: "STOCK", DefaultLotSize: 750, DefaultStrikeStep: 10, FallbackSpot: 830},
	{Symbol: "BHARTIARTL", DisplayName: "Bharti Airtel", SpotInstrument: "NSE:BHARTIARTL", InstrumentToken: "2714625", Category: "STOCK", DefaultLotSize: 475, DefaultStrikeStep: 20, FallbackSpot: 1600},
	{Symbol: "AXISBANK", DisplayName: "Axis Bank", SpotInstrument: "NSE:AXISBANK", InstrumentToken: "1510401", Category: "STOCK", DefaultLotSize: 625, DefaultStrikeStep: 10, FallbackSpot: 1150},
	{Symbol: "KOTAKBANK", DisplayName: "Kotak Mahindra Bank", SpotInstrument: "NSE:KOTAKBANK", InstrumentToken: "492033", Category: "STOCK", DefaultLotSize: 2000, DefaultStrikeStep: 20, FallbackSpot: 1800},
	{Symbol: "HINDUNILVR", DisplayName: "Hindustan Unilever", SpotInstrument: "NSE:HINDUNILVR", InstrumentToken: "356865", Category: "STOCK", DefaultLotSize: 300, DefaultStrikeStep: 20, FallbackSpot: 2400},
	{Symbol: "BAJFINANCE", DisplayName: "Bajaj Finance", SpotInstrument: "NSE:BAJFINANCE", InstrumentToken: "81153", Category: "STOCK", DefaultLotSize: 750, DefaultStrikeStep: 100, FallbackSpot: 7000},
	{Symbol: "MARUTI", DisplayName: "Maruti Suzuki", SpotInstrument: "NSE:MARUTI", InstrumentToken: "2815745", Category: "STOCK", DefaultLotSize: 50, DefaultStrikeStep: 100, FallbackSpot: 12000},
	{Symbol: "SUNPHARMA", DisplayName: "Sun Pharma", SpotInstrument: "NSE:SUNPHARMA", InstrumentToken: "857857", Category: "STOCK", DefaultLotSize: 350, DefaultStrikeStep: 20, FallbackSpot: 1800},
	{Symbol: "M&M", DisplayName: "Mahindra & Mahindra", SpotInstrument: "NSE:M&M", InstrumentToken: "519937", Category: "STOCK", DefaultLotSize: 200, DefaultStrikeStep: 50, FallbackSpot: 3000},
	{Symbol: "NTPC", DisplayName: "NTPC", SpotInstrument: "NSE:NTPC", InstrumentToken: "2977281", Category: "STOCK", DefaultLotSize: 1500, DefaultStrikeStep: 5, FallbackSpot: 350},
	{Symbol: "TITAN", DisplayName: "Titan Company", SpotInstrument: "NSE:TITAN", InstrumentToken: "897537", Category: "STOCK", DefaultLotSize: 175, DefaultStrikeStep: 50, FallbackSpot: 3400},
	{Symbol: "ULTRACEMCO", DisplayName: "UltraTech Cement", SpotInstrument: "NSE:ULTRACEMCO", InstrumentToken: "2952193", Category: "STOCK", DefaultLotSize: 50, DefaultStrikeStep: 100, FallbackSpot: 11000},
	{Symbol: "ASIANPAINT", DisplayName: "Asian Paints", SpotInstrument: "NSE:ASIANPAINT", InstrumentToken: "60417", Category: "STOCK", DefaultLotSize: 250, DefaultStrikeStep: 20, FallbackSpot: 2400},
	{Symbol: "HCLTECH", DisplayName: "HCL Technologies", SpotInstrument: "NSE:HCLTECH", InstrumentToken: "1850625", Category: "STOCK", DefaultLotSize: 400, DefaultStrikeStep: 20, FallbackSpot: 1900},
	{Symbol: "WIPRO", DisplayName: "Wipro", SpotInstrument: "NSE:WIPRO", InstrumentToken: "969473", Category: "STOCK", DefaultLotSize: 3000, DefaultStrikeStep: 5, FallbackSpot: 300},
	{Symbol: "POWERGRID", DisplayName: "Power Grid Corp", SpotInstrument: "NSE:POWERGRID", InstrumentToken: "3834113", Category: "STOCK", DefaultLotSize: 1900, DefaultStrikeStep: 5, FallbackSpot: 320},
	{Symbol: "ONGC", DisplayName: "ONGC", SpotInstrument: "NSE:ONGC", InstrumentToken: "633601", Category: "STOCK", DefaultLotSize: 2250, DefaultStrikeStep: 5, FallbackSpot: 250},

	// Remaining NIFTY 50 Constituents (tokens/lots auto-resolved live via Kite CLI when online)
	{Symbol: "ADANIENT", DisplayName: "Adani Enterprises", SpotInstrument: "NSE:ADANIENT", Category: "STOCK", DefaultLotSize: 300, DefaultStrikeStep: 50, FallbackSpot: 2450},
	{Symbol: "ADANIPORTS", DisplayName: "Adani Ports", SpotInstrument: "NSE:ADANIPORTS", Category: "STOCK", DefaultLotSize: 400, DefaultStrikeStep: 20, FallbackSpot: 1250},
	{Symbol: "APOLLOHOSP", DisplayName: "Apollo Hospitals", SpotInstrument: "NSE:APOLLOHOSP", Category: "STOCK", DefaultLotSize: 125, DefaultStrikeStep: 100, FallbackSpot: 6800},
	{Symbol: "BAJAJ-AUTO", DisplayName: "Bajaj Auto", SpotInstrument: "NSE:BAJAJ-AUTO", Category: "STOCK", DefaultLotSize: 75, DefaultStrikeStep: 100, FallbackSpot: 9200},
	{Symbol: "BAJAJFINSV", DisplayName: "Bajaj Finserv", SpotInstrument: "NSE:BAJAJFINSV", Category: "STOCK", DefaultLotSize: 500, DefaultStrikeStep: 20, FallbackSpot: 1750},
	{Symbol: "BEL", DisplayName: "Bharat Electronics", SpotInstrument: "NSE:BEL", Category: "STOCK", DefaultLotSize: 1425, DefaultStrikeStep: 5, FallbackSpot: 300},
	{Symbol: "BRITANNIA", DisplayName: "Britannia Industries", SpotInstrument: "NSE:BRITANNIA", Category: "STOCK", DefaultLotSize: 125, DefaultStrikeStep: 50, FallbackSpot: 5100},
	{Symbol: "CIPLA", DisplayName: "Cipla", SpotInstrument: "NSE:CIPLA", Category: "STOCK", DefaultLotSize: 375, DefaultStrikeStep: 20, FallbackSpot: 1500},
	{Symbol: "COALINDIA", DisplayName: "Coal India", SpotInstrument: "NSE:COALINDIA", Category: "STOCK", DefaultLotSize: 1350, DefaultStrikeStep: 5, FallbackSpot: 420},
	{Symbol: "DRREDDY", DisplayName: "Dr. Reddy's Labs", SpotInstrument: "NSE:DRREDDY", Category: "STOCK", DefaultLotSize: 625, DefaultStrikeStep: 20, FallbackSpot: 1280},
	{Symbol: "EICHERMOT", DisplayName: "Eicher Motors", SpotInstrument: "NSE:EICHERMOT", Category: "STOCK", DefaultLotSize: 175, DefaultStrikeStep: 50, FallbackSpot: 4950},
	{Symbol: "ETERNAL", DisplayName: "Eternal (Zomato)", SpotInstrument: "NSE:ETERNAL", Category: "STOCK", DefaultLotSize: 2425, DefaultStrikeStep: 5, FallbackSpot: 260},
	{Symbol: "GRASIM", DisplayName: "Grasim Industries", SpotInstrument: "NSE:GRASIM", Category: "STOCK", DefaultLotSize: 250, DefaultStrikeStep: 20, FallbackSpot: 2600},
	{Symbol: "HDFCLIFE", DisplayName: "HDFC Life Insurance", SpotInstrument: "NSE:HDFCLIFE", Category: "STOCK", DefaultLotSize: 1100, DefaultStrikeStep: 10, FallbackSpot: 650},
	{Symbol: "HINDALCO", DisplayName: "Hindalco Industries", SpotInstrument: "NSE:HINDALCO", Category: "STOCK", DefaultLotSize: 700, DefaultStrikeStep: 10, FallbackSpot: 640},
	{Symbol: "INDUSINDBK", DisplayName: "IndusInd Bank", SpotInstrument: "NSE:INDUSINDBK", Category: "STOCK", DefaultLotSize: 500, DefaultStrikeStep: 20, FallbackSpot: 1050},
	{Symbol: "JIOFIN", DisplayName: "Jio Financial", SpotInstrument: "NSE:JIOFIN", Category: "STOCK", DefaultLotSize: 2350, DefaultStrikeStep: 5, FallbackSpot: 310},
	{Symbol: "JSWSTEEL", DisplayName: "JSW Steel", SpotInstrument: "NSE:JSWSTEEL", Category: "STOCK", DefaultLotSize: 675, DefaultStrikeStep: 10, FallbackSpot: 980},
	{Symbol: "NESTLEIND", DisplayName: "Nestle India", SpotInstrument: "NSE:NESTLEIND", Category: "STOCK", DefaultLotSize: 200, DefaultStrikeStep: 20, FallbackSpot: 2300},
	{Symbol: "SBILIFE", DisplayName: "SBI Life Insurance", SpotInstrument: "NSE:SBILIFE", Category: "STOCK", DefaultLotSize: 375, DefaultStrikeStep: 20, FallbackSpot: 1550},
	{Symbol: "SHRIRAMFIN", DisplayName: "Shriram Finance", SpotInstrument: "NSE:SHRIRAMFIN", Category: "STOCK", DefaultLotSize: 825, DefaultStrikeStep: 10, FallbackSpot: 640},
	{Symbol: "TATACONSUM", DisplayName: "Tata Consumer", SpotInstrument: "NSE:TATACONSUM", Category: "STOCK", DefaultLotSize: 550, DefaultStrikeStep: 20, FallbackSpot: 1020},
	{Symbol: "TATASTEEL", DisplayName: "Tata Steel", SpotInstrument: "NSE:TATASTEEL", Category: "STOCK", DefaultLotSize: 5500, DefaultStrikeStep: 2, FallbackSpot: 150},
	{Symbol: "TECHM", DisplayName: "Tech Mahindra", SpotInstrument: "NSE:TECHM", Category: "STOCK", DefaultLotSize: 600, DefaultStrikeStep: 20, FallbackSpot: 1700},
	{Symbol: "TRENT", DisplayName: "Trent", SpotInstrument: "NSE:TRENT", Category: "STOCK", DefaultLotSize: 100, DefaultStrikeStep: 100, FallbackSpot: 6800},
	{Symbol: "HEROMOTOCO", DisplayName: "Hero MotoCorp", SpotInstrument: "NSE:HEROMOTOCO", Category: "STOCK", DefaultLotSize: 150, DefaultStrikeStep: 50, FallbackSpot: 4500},
}

// AllSpotInstruments returns NSE spot names for Stage-1 universe sweep plus INDIA VIX.
func AllSpotInstruments() []string {
	out := make([]string, 0, len(All)+1)
	out = append(out, "NSE:INDIA VIX")
	for _, item := range All {
		out = append(out, item.SpotInstrument)
	}
	return out
}

// Lookup finds an instrument in the catalog (case-insensitive) or constructs a safe dynamic fallback for custom NSE symbols.
func Lookup(symbol string) models.InstrumentInfo {
	norm := strings.ToUpper(strings.TrimSpace(symbol))
	norm = strings.TrimPrefix(norm, "NSE:")
	for _, item := range All {
		if item.Symbol == norm {
			return item
		}
	}
	if strings.Contains(norm, "BANK") {
		return All[1]
	}
	if norm == "" || norm == "NIFTY" || norm == "NIFTY 50" || norm == "NIFTY50" {
		return All[0]
	}
	return models.InstrumentInfo{
		Symbol:            norm,
		DisplayName:       norm,
		SpotInstrument:    "NSE:" + norm,
		Category:          "STOCK",
		DefaultLotSize:    1,
		DefaultStrikeStep: 20,
		FallbackSpot:      1000,
	}
}

// StepForPrice estimates a sensible integer strike step when an option chain isn't fetched yet.
func StepForPrice(price float64) int {
	switch {
	case price >= 10000:
		return 100
	case price >= 3000:
		return 50
	case price >= 1000:
		return 20
	case price >= 500:
		return 10
	default:
		return 5
	}
}

// InferStepFromStrikes returns the smallest positive gap between adjacent strikes in a real option chain.
func InferStepFromStrikes(strikes []int, fallback int) int {
	if len(strikes) < 2 {
		return fallback
	}
	best := 0
	for i := 1; i < len(strikes); i++ {
		diff := int(math.Abs(float64(strikes[i] - strikes[i-1])))
		if diff > 0 && (best == 0 || diff < best) {
			best = diff
		}
	}
	if best <= 0 {
		return fallback
	}
	return best
}
