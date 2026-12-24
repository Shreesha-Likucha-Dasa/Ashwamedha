package risk

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
	"kite-edge/internal/store"
)

// Guard enforces pre-trade limits and the independent Hard Daily MTM Kill Switch.
// Strict rule: NEVER calls time.Now(); always uses the injected clock.Clock.
type Guard struct {
	mu           sync.RWMutex
	clk          clock.Clock
	st           *store.Store
	lockFilePath string
	flagKey      string
	status       models.KillSwitchStatus
	seenTags     map[string]bool
	dailyDate    string
	dailyOrders  int
}

func NewGuard(clk clock.Clock, st *store.Store, lockFilePath string, lossLimit float64) *Guard {
	return NewGuardWithKey(clk, st, lockFilePath, "kill_switch_tripped", lossLimit)
}

func NewGuardWithKey(clk clock.Clock, st *store.Store, lockFilePath, flagKey string, lossLimit float64) *Guard {
	if flagKey == "" {
		flagKey = "kill_switch_tripped"
	}
	g := &Guard{
		clk:          clk,
		st:           st,
		lockFilePath: lockFilePath,
		flagKey:      flagKey,
		seenTags:     make(map[string]bool),
		dailyDate:    clock.TradingDateIST(clk.Now()),
		status: models.KillSwitchStatus{
			LossLimit: lossLimit,
			LockFile:  lockFilePath,
		},
	}
	g.loadPersistedLock()
	return g
}

func (g *Guard) loadPersistedLock() {
	if raw, err := os.ReadFile(g.lockFilePath); err == nil {
		var saved models.KillSwitchStatus
		if json.Unmarshal(raw, &saved) == nil && saved.Tripped {
			saved.LockFile = g.lockFilePath
			g.status = saved
			return
		}
		g.status.Tripped = true
		g.status.Reason = strings.TrimSpace(string(raw))
		return
	}
	if val, ok, err := g.st.GetFlag(g.flagKey); err == nil && ok && val != "" {
		var saved models.KillSwitchStatus
		if json.Unmarshal([]byte(val), &saved) == nil {
			saved.LockFile = g.lockFilePath
			g.status = saved
		} else {
			g.status.Tripped = true
			g.status.Reason = val
		}
	}
}

func (g *Guard) Status(lossLimit float64) models.KillSwitchStatus {
	g.mu.RLock()
	defer g.mu.RUnlock()
	st := g.status
	st.LossLimit = lossLimit
	st.LockFile = g.lockFilePath
	return st
}

func (g *Guard) IsTripped() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.status.Tripped
}

// CheckMTM evaluates combined realized + unrealized MTM against -maxDailyLossINR.
// Returns true on the transition into tripped state so the engine immediately squares off all legs.
func (g *Guard) CheckMTM(mtm, maxDailyLossINR float64) (newlyTripped bool, status models.KillSwitchStatus) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.status.LossLimit = maxDailyLossINR
	if g.status.Tripped {
		return false, g.status
	}
	if maxDailyLossINR > 0 && mtm <= -maxDailyLossINR {
		g.tripLocked(fmt.Sprintf("Daily MTM loss limit breached: ₹%.2f <= -₹%.2f", mtm, maxDailyLossINR), mtm)
		return true, g.status
	}
	return false, g.status
}

// TripManually activates the kill switch on explicit operator request.
func (g *Guard) TripManually(reason string, currentMTM, maxDailyLossINR float64) models.KillSwitchStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.status.LossLimit = maxDailyLossINR
	if reason == "" {
		reason = "Emergency Kill Switch triggered by operator"
	}
	g.tripLocked(reason, currentMTM)
	return g.status
}

func (g *Guard) tripLocked(reason string, mtm float64) {
	g.status.Tripped = true
	g.status.Reason = reason
	g.status.TrippedAt = g.clk.Now()
	g.status.MTMAtTrip = mtm
	raw, _ := json.MarshalIndent(g.status, "", "  ")
	_ = os.WriteFile(g.lockFilePath, raw, 0o600)
	_ = g.st.SetFlag(g.flagKey, string(raw), g.clk.Now())
}

// Reset requires explicit human acknowledgment to lift the persistent lock.
func (g *Guard) Reset(acknowledged bool, lossLimit float64) error {
	if !acknowledged {
		return fmt.Errorf("explicit human acknowledgment is required to reset the kill switch")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.status = models.KillSwitchStatus{
		Tripped:   false,
		LossLimit: lossLimit,
		LockFile:  g.lockFilePath,
	}
	if err := os.Remove(g.lockFilePath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return g.st.DeleteFlag(g.flagKey)
}

// ResetDailyCounters refreshes intraday order counts when virtual/real date rolls over.
func (g *Guard) ResetDailyCounters(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := clock.TradingDateIST(now)
	if d != g.dailyDate {
		g.dailyDate = d
		g.dailyOrders = 0
		g.seenTags = make(map[string]bool)
	}
}

func (g *Guard) DailyOrderCount() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.dailyOrders
}

func (g *Guard) ClearForNewSession(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.dailyDate = clock.TradingDateIST(now)
	g.dailyOrders = 0
	g.seenTags = make(map[string]bool)
}

// ValidateIntent checks every pre-trade safety invariant before a strategy order reaches Kite CLI.
func (g *Guard) ValidateIntent(intent models.OrderIntent, cfg models.Settings, openLegs []models.PositionLeg) error {
	// Emergency exits always pass (except duplicate tag).
	g.mu.Lock()
	defer g.mu.Unlock()

	if intent.Tag != "" {
		if g.seenTags[intent.Tag] {
			return fmt.Errorf("duplicate order tag rejected: %s", intent.Tag)
		}
		if !g.clk.IsVirtual() {
			if exists, err := g.st.HasOrderTag(intent.Tag); err == nil && exists {
				return fmt.Errorf("order tag already recorded in SQLite: %s", intent.Tag)
			}
		}
	}

	if intent.IsExit {
		return nil
	}

	if g.status.Tripped {
		return fmt.Errorf("kill switch tripped — new entries blocked")
	}

	d := clock.TradingDateIST(g.clk.Now())
	if d != g.dailyDate {
		g.dailyDate = d
		g.dailyOrders = 0
	}

	if g.dailyOrders >= cfg.MaxDailyOrders {
		return fmt.Errorf("max daily order count reached (%d/%d)", g.dailyOrders, cfg.MaxDailyOrders)
	}

	if intent.Lots > cfg.MaxLots {
		return fmt.Errorf("order lots (%d) exceeds max_lots cap (%d)", intent.Lots, cfg.MaxLots)
	}

	// Total open same-side exposure check.
	openLots := 0
	for _, leg := range openLegs {
		if leg.Status == "OPEN" && leg.Side == intent.TransactionType {
			openLots += leg.Lots
		}
	}
	if openLots+intent.Lots > cfg.MaxLots*2 {
		return fmt.Errorf("combined open lots (%d) exceeds cap (%d)", openLots+intent.Lots, cfg.MaxLots*2)
	}

	// F&O ban list check.
	upperSym := strings.ToUpper(intent.Tradingsymbol)
	for _, banned := range cfg.FnOBanList {
		b := strings.TrimSpace(strings.ToUpper(banned))
		if b != "" && strings.Contains(upperSym, b) {
			return fmt.Errorf("symbol %s is on F&O ban list (%s)", intent.Tradingsymbol, b)
		}
	}
	return nil
}

func (g *Guard) HasSeenTag(tag string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.seenTags[tag]
}

// RecordAcceptedOrder tracks the deduplication tag; only entries count towards max_daily_orders.
func (g *Guard) RecordAcceptedOrder(tag string, isExit bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if tag != "" {
		g.seenTags[tag] = true
	}
	if !isExit {
		g.dailyOrders++
	}
}
