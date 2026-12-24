package risk

import (
	"sync"
	"time"

	"kite-edge/internal/clock"
)

// DefaultNSEHolidays holds NSE F&O trading holidays (YYYY-MM-DD) for 2026 and 2027.
// Extensible at runtime via AddMarketHolidays / SetCustomMarketHolidays.
var DefaultNSEHolidays = map[string]string{
	// 2026 NSE Equity Derivatives holidays
	"2026-01-15": "Maharashtra Civic Election Holiday",
	"2026-01-26": "Republic Day",
	"2026-03-03": "Holi",
	"2026-03-26": "Shri Ram Navami",
	"2026-03-31": "Shri Mahavir Jayanti",
	"2026-04-03": "Good Friday",
	"2026-04-14": "Dr. Baba Saheb Ambedkar Jayanti",
	"2026-05-01": "Maharashtra Day",
	"2026-05-28": "Bakri Id",
	"2026-06-26": "Muharram",
	"2026-09-14": "Ganesh Chaturthi",
	"2026-10-02": "Mahatma Gandhi Jayanti",
	"2026-10-20": "Dussehra",
	"2026-11-10": "Diwali-Balipratipada",
	"2026-11-24": "Prakash Gurpurb Sri Guru Nanak Dev",
	"2026-12-25": "Christmas",

	// 2027 NSE Equity Derivatives holidays (weekday observances + extensible set)
	"2027-01-26": "Republic Day",
	"2027-03-22": "Holi",
	"2027-03-26": "Good Friday",
	"2027-04-14": "Dr. Baba Saheb Ambedkar Jayanti",
	"2027-04-15": "Shri Ram Navami",
	"2027-05-17": "Bakri Id",
	"2027-06-16": "Muharram",
	"2027-08-15": "Independence Day",
	"2027-10-29": "Diwali",
}

var (
	holidaysMu     sync.RWMutex
	customHolidays = map[string]string{}
)

// AddMarketHolidays registers additional YYYY-MM-DD market holiday dates at runtime.
func AddMarketHolidays(dates []string) {
	holidaysMu.Lock()
	defer holidaysMu.Unlock()
	for _, d := range dates {
		if len(d) == 10 {
			customHolidays[d] = "Custom Holiday"
		}
	}
}

// IsMarketHoliday returns true when the IST calendar date is a configured NSE holiday.
func IsMarketHoliday(t time.Time) bool {
	key := t.In(clock.IST).Format("2006-01-02")
	if _, ok := DefaultNSEHolidays[key]; ok {
		return true
	}
	holidaysMu.RLock()
	_, ok := customHolidays[key]
	holidaysMu.RUnlock()
	return ok
}

// IsTradingDay returns true for Monday-Friday dates that are not NSE market holidays.
func IsTradingDay(t time.Time) bool {
	ist := t.In(clock.IST)
	if ist.Weekday() == time.Saturday || ist.Weekday() == time.Sunday {
		return false
	}
	return !IsMarketHoliday(ist)
}

// AdjustToTradingDay moves a weekend or NSE holiday expiry backward to the preceding trading day
// (e.g. a Tuesday expiry that falls on a holiday shifts to Monday).
func AdjustToTradingDay(t time.Time) time.Time {
	d := t.In(clock.IST)
	d = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, clock.IST)
	for !IsTradingDay(d) {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

// IsFirstTradingDayOfMonth returns true iff t is an NSE trading day and no earlier calendar day
// in the same IST month is a trading day (exact match to Straddle Lab entry_day = 1).
func IsFirstTradingDayOfMonth(t time.Time) bool {
	ist := t.In(clock.IST)
	if !IsTradingDay(ist) {
		return false
	}
	for day := 1; day < ist.Day(); day++ {
		prev := time.Date(ist.Year(), ist.Month(), day, 0, 0, 0, 0, clock.IST)
		if IsTradingDay(prev) {
			return false
		}
	}
	return true
}
