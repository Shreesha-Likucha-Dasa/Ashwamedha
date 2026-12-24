package engine

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

const (
	marketOpenMinsIST  = 9*60 + 15  // 09:15 IST
	marketCloseMinsIST = 15*60 + 45 // 15:45 IST (NSE F&O hours)
)

func parseHHMM(hhmm string, fallbackMins int) int {
	parts := strings.Split(strings.TrimSpace(hhmm), ":")
	if len(parts) != 2 {
		return fallbackMins
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return fallbackMins
	}
	return h*60 + m
}

// IsWithinMarketHoursIST returns true only on NSE trading days (Mon-Fri, non-holiday)
// between 09:15 and 15:45 IST inclusive.
func IsWithinMarketHoursIST(now time.Time) bool {
	if !risk.IsTradingDay(now) {
		return false
	}
	mins := clock.MinutesOfDayIST(now)
	return mins >= marketOpenMinsIST && mins <= marketCloseMinsIST
}

// normalizedCheckpoints parses, deduplicates, and sorts HH:MM IST checkpoints ascending.
func normalizedCheckpoints(list []string) []struct {
	label string
	mins  int
} {
	seen := make(map[int]string)
	for _, raw := range list {
		trimmed := strings.TrimSpace(raw)
		parts := strings.Split(trimmed, ":")
		if len(parts) != 2 {
			continue
		}
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			continue
		}
		mins := h*60 + m
		seen[mins] = fmt.Sprintf("%02d:%02d", h, m)
	}
	if len(seen) == 0 {
		seen[9*60+25] = "09:25"
		seen[12*60+30] = "12:30"
		seen[15*60+5] = "15:05"
	}
	out := make([]struct {
		label string
		mins  int
	}, 0, len(seen))
	for m, lbl := range seen {
		out = append(out, struct {
			label string
			mins  int
		}{label: lbl, mins: m})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].mins < out[j].mins })
	return out
}

// DueCheckpointKey returns (key, label, true) when `now` is within market hours on an NSE trading day
// and a configured checkpoint is due (within a 2-minute trigger window >= checkpoint) and hasn't fired yet.
func DueCheckpointKey(now time.Time, checkpoints []string, lastFiredKey string) (key, label string, due bool) {
	if !IsWithinMarketHoursIST(now) {
		return "", "", false
	}
	today := clock.TradingDateIST(now)
	mins := clock.MinutesOfDayIST(now)
	cps := normalizedCheckpoints(checkpoints)
	for _, cp := range cps {
		if mins >= cp.mins && mins <= cp.mins+2 {
			k := today + "|" + cp.label
			if k != lastFiredKey {
				return k, cp.label, true
			}
		}
	}
	return "", "", false
}

// NextCheckpointLabel returns a concise human-readable label for the next scheduled IST checkpoint.
func NextCheckpointLabel(now time.Time, checkpoints []string) string {
	cps := normalizedCheckpoints(checkpoints)
	ist := now.In(clock.IST)
	if risk.IsTradingDay(ist) {
		mins := clock.MinutesOfDayIST(ist)
		for _, cp := range cps {
			if mins < cp.mins {
				return fmt.Sprintf("Today %s IST", cp.label)
			}
		}
	}
	next := time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, clock.IST).AddDate(0, 0, 1)
	for i := 0; i < 10; i++ {
		if risk.IsTradingDay(next) {
			return fmt.Sprintf("%s %s IST", next.Format("02 Jan"), cps[0].label)
		}
		next = next.AddDate(0, 0, 1)
	}
	return cps[0].label + " IST"
}

// ShouldSuppressLegSL returns true during mid-day scheduled checkpoints when eval_sl_eod_only=true
// for positional NRML trading, preventing intraday noise from triggering leg SLs before eod_decision_hhmm.
func ShouldSuppressLegSL(now time.Time, cfg models.Settings, mode models.ExecutionMode, product models.ProductType) bool {
	if mode != models.ModeLiveDry || cfg.LiveCadenceMode != "scheduled" || !cfg.EvalSLEODOnly || product != models.ProductNRML {
		return false
	}
	eodMins := parseHHMM(cfg.EODDecisionHHMM, 15*60+5)
	return clock.MinutesOfDayIST(now) < eodMins
}
