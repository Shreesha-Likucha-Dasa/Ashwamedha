package risk

import (
	"sync"
	"time"

	"kite-edge/internal/clock"
)

// DefaultNSEHolidays holds official NSE F&O Equity Derivatives trading holidays (YYYY-MM-DD) for 2021-2027.
// Extensible at runtime via AddMarketHolidays.
var DefaultNSEHolidays = map[string]string{
	// 2021 NSE Equity Derivatives holidays
	"2021-01-26": "Republic Day",
	"2021-03-11": "Mahashivratri",
	"2021-03-29": "Holi",
	"2021-04-02": "Good Friday",
	"2021-04-14": "Dr. Baba Saheb Ambedkar Jayanti",
	"2021-04-21": "Ram Navami",
	"2021-05-13": "Id-Ul-Fitr (Ramzan Id)",
	"2021-07-21": "Bakri Id",
	"2021-08-19": "Muharram",
	"2021-09-10": "Ganesh Chaturthi",
	"2021-10-15": "Dussehra",
	"2021-11-05": "Diwali-Balipratipada",
	"2021-11-19": "Gurunanak Jayanti",

	// 2022 NSE Equity Derivatives holidays
	"2022-01-26": "Republic Day",
	"2022-03-01": "Mahashivratri",
	"2022-03-18": "Holi",
	"2022-04-14": "Dr. Baba Saheb Ambedkar Jayanti",
	"2022-04-15": "Good Friday",
	"2022-05-03": "Id-Ul-Fitr (Ramzan Id)",
	"2022-08-09": "Muharram",
	"2022-08-15": "Independence Day",
	"2022-08-31": "Ganesh Chaturthi",
	"2022-10-05": "Dussehra",
	"2022-10-26": "Diwali-Balipratipada",
	"2022-11-08": "Gurunanak Jayanti",

	// 2023 NSE Equity Derivatives holidays
	"2023-01-26": "Republic Day",
	"2023-03-07": "Holi",
	"2023-03-30": "Ram Navami",
	"2023-04-04": "Mahavir Jayanti",
	"2023-04-07": "Good Friday",
	"2023-04-14": "Dr. Baba Saheb Ambedkar Jayanti",
	"2023-05-01": "Maharashtra Day",
	"2023-06-29": "Bakri Id",
	"2023-08-15": "Independence Day",
	"2023-09-19": "Ganesh Chaturthi",
	"2023-10-02": "Mahatma Gandhi Jayanti",
	"2023-10-24": "Dussehra",
	"2023-11-14": "Diwali-Balipratipada",
	"2023-11-27": "Gurunanak Jayanti",
	"2023-12-25": "Christmas",

	// 2024 NSE Equity Derivatives holidays
	"2024-01-22": "Special Holiday (Ayodhya Ram Mandir)",
	"2024-01-26": "Republic Day",
	"2024-03-08": "Mahashivratri",
	"2024-03-25": "Holi",
	"2024-03-29": "Good Friday",
	"2024-04-11": "Id-Ul-Fitr (Ramzan Id)",
	"2024-04-17": "Shri Ram Navami",
	"2024-05-01": "Maharashtra Day",
	"2024-05-20": "General Elections (Mumbai)",
	"2024-06-17": "Bakri Id",
	"2024-07-17": "Muharram",
	"2024-08-15": "Independence Day",
	"2024-10-02": "Mahatma Gandhi Jayanti",
	"2024-11-15": "Prakash Gurpurb Sri Guru Nanak Dev",
	"2024-11-20": "Maharashtra Assembly Election",
	"2024-12-25": "Christmas",

	// 2025 NSE Equity Derivatives holidays
	"2025-02-26": "Mahashivratri",
	"2025-03-14": "Holi",
	"2025-03-31": "Id-Ul-Fitr (Ramzan Id)",
	"2025-04-10": "Shri Mahavir Jayanti",
	"2025-04-14": "Dr. Baba Saheb Ambedkar Jayanti",
	"2025-04-18": "Good Friday",
	"2025-05-01": "Maharashtra Day",
	"2025-08-15": "Independence Day",
	"2025-08-27": "Ganesh Chaturthi",
	"2025-10-02": "Mahatma Gandhi Jayanti / Dussehra",
	"2025-10-22": "Diwali-Balipratipada",
	"2025-11-05": "Prakash Gurpurb Sri Guru Nanak Dev",
	"2025-12-25": "Christmas",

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
