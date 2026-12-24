package risk

import (
	"fmt"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
)

// DeliveryVerdict reports side-aware NSE/Zerodha physical settlement eligibility.
type DeliveryVerdict struct {
	AllowEntry bool
	ForceExit  bool
	TradingDTE int
	EDayLabel  string // e.g. "E-4"
	Reason     string
}

// TradingDaysToExpiry counts NSE weekday trading sessions strictly after nowDay up to and including expiry.
// Returns 0 on expiry day itself, negative after expiry.
func TradingDaysToExpiry(now time.Time, expiry string) int {
	if expiry == "" {
		return 0
	}
	exp, err := time.ParseInLocation("2006-01-02", expiry, clock.IST)
	if err != nil {
		return 0
	}
	istNow := now.In(clock.IST)
	nowDay := time.Date(istNow.Year(), istNow.Month(), istNow.Day(), 0, 0, 0, 0, clock.IST)
	if exp.Before(nowDay) {
		return -1
	}
	if exp.Equal(nowDay) {
		return 0
	}
	td := 0
	for d := nowDay.AddDate(0, 0, 1); !d.After(exp); d = d.AddDate(0, 0, 1) {
		if !IsTradingDay(d) {
			continue
		}
		td++
	}
	return td
}

// CutoffEvalTime moves a recorded EOD bar (stamped 15:05) to its own session's 15:15 IST cutoff.
// Live and synthetic snapshots keep their real time.
func CutoffEvalTime(now time.Time, snapSource string) time.Time {
	if snapSource != "bhavcopy" {
		return now
	}
	ist := now.In(clock.IST)
	return time.Date(ist.Year(), ist.Month(), ist.Day(), 15, 15, 0, 0, clock.IST)
}

// CheckDelivery evaluates side-aware physical settlement rules:
//   - Indices (NIFTY, BANKNIFTY — cash-settled): honor index_min_dte_exit (default 1).
//   - Stock Shorts (P1, P4, or any short stock option leg): exempt from E-4..E-2 staggered long-ITM ramp;
//     block fresh entries after E-2 14:30 IST, force-close open legs at E-1 15:15 IST.
//   - Stock Longs (P2, P3, P5 long legs, or any long stock option leg): block fresh entries when
//     tradingDTE <= StockLongExitEDay (default E-4), force-close open legs by E-4 15:15 IST.
func CheckDelivery(now time.Time, isStock bool, side string, expiry string, cfg models.Settings) DeliveryVerdict {
	td := TradingDaysToExpiry(now, expiry)
	label := fmt.Sprintf("E-%d", max(0, td))
	if td < 0 {
		return DeliveryVerdict{AllowEntry: false, ForceExit: true, TradingDTE: td, EDayLabel: "EXPIRED", Reason: "Contract expired"}
	}
	if !cfg.DeliveryCutoffsEnabled {
		return DeliveryVerdict{AllowEntry: true, ForceExit: false, TradingDTE: td, EDayLabel: label, Reason: "Delivery cutoffs disabled (Pure Parity Mode)"}
	}

	mins := clock.MinutesOfDayIST(now)
	exitMins := 15*60 + 15 // 15:15 IST mandatory cutoff

	if !isStock {
		minIdx := cfg.IndexMinDTEExit
		if minIdx < 0 {
			minIdx = 1
		}
		if td <= minIdx && mins >= exitMins {
			return DeliveryVerdict{
				AllowEntry: false, ForceExit: true, TradingDTE: td, EDayLabel: label,
				Reason: fmt.Sprintf("Index cash-settled cutoff (%s <= %d DTE @ 15:15 IST)", label, minIdx),
			}
		}
		if td < minIdx {
			return DeliveryVerdict{
				AllowEntry: false, ForceExit: true, TradingDTE: td, EDayLabel: label,
				Reason: fmt.Sprintf("Index cash-settled cutoff (%s < %d DTE)", label, minIdx),
			}
		}
		if td == minIdx {
			return DeliveryVerdict{
				AllowEntry: false, ForceExit: false, TradingDTE: td, EDayLabel: label,
				Reason: fmt.Sprintf("Index entry paused inside min DTE cutoff (%s)", label),
			}
		}
		return DeliveryVerdict{AllowEntry: true, TradingDTE: td, EDayLabel: label, Reason: "Cash-settled index OK"}
	}

	longCutoff := cfg.StockLongExitEDay
	if longCutoff < 0 {
		longCutoff = 4
	}
	shortCutoff := cfg.StockShortExitEDay
	if shortCutoff < 0 {
		shortCutoff = 1
	}

	// Stock SHORT leg: exempt from E-4..E-2 ramp, block entries after E-2 14:30 IST, force exit at E-1 15:15 IST.
	if side == "SELL" || side == "SHORT" {
		if td < shortCutoff || (td == shortCutoff && mins >= exitMins) {
			return DeliveryVerdict{
				AllowEntry: false, ForceExit: true, TradingDTE: td, EDayLabel: label,
				Reason: fmt.Sprintf("Stock short physical delivery force-exit (%s 15:15 IST cutoff)", label),
			}
		}
		if td < 2 || (td == 2 && mins >= 14*60+30) {
			return DeliveryVerdict{
				AllowEntry: false, ForceExit: false, TradingDTE: td, EDayLabel: label,
				Reason: fmt.Sprintf("Stock short fresh entry blocked after E-2 14:30 IST (%s)", label),
			}
		}
		return DeliveryVerdict{
			AllowEntry: true, TradingDTE: td, EDayLabel: label,
			Reason: fmt.Sprintf("Stock short clear until E-%d 15:15 IST", shortCutoff),
		}
	}

	// Stock LONG leg (or BOTH straddle containing long legs): block <= E-4, force exit at E-4 15:15 IST.
	if td < longCutoff || (td == longCutoff && mins >= exitMins) {
		return DeliveryVerdict{
			AllowEntry: false, ForceExit: true, TradingDTE: td, EDayLabel: label,
			Reason: fmt.Sprintf("Stock long physical delivery force-exit (%s >= E-%d margin ramp)", label, longCutoff),
		}
	}
	if td == longCutoff {
		return DeliveryVerdict{
			AllowEntry: false, ForceExit: false, TradingDTE: td, EDayLabel: label,
			Reason: fmt.Sprintf("Stock long entry blocked at %s (Zerodha E-%d delivery ramp)", label, longCutoff),
		}
	}
	return DeliveryVerdict{
		AllowEntry: true, TradingDTE: td, EDayLabel: label,
		Reason: fmt.Sprintf("Stock long clear until E-%d 15:15 IST", longCutoff),
	}
}

// InEntryDTEWindow enforces entry TradingDTE windows for P1/P3/P4:
//   - P1 (dte7_atm_pt40), P3 (ce_long_7d_sl40_phx4), P4 (ce_short_7d_sl40_phx4):
//     exact 7 trading days before expiry (matching Straddle Lab all_dates[end_i - 8]).
func InEntryDTEWindow(strat models.StrategyID, isStock bool, tradingDTE int, underlying string) bool {
	if strat == models.StrategyP1 || strat == models.StrategyP3 || strat == models.StrategyP4 {
		return tradingDTE == 7
	}
	return true
}
