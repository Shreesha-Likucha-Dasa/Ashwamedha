package engine

import (
	"fmt"

	"kite-edge/internal/models"
	"kite-edge/internal/strategy"
)

// applyP2LockNextBar raises the P2 profit-lock stop after the day's stop checks, so it applies from the next daily bar.
func (e *Engine) applyP2LockNextBar() {
	e.mu.Lock()
	defer e.mu.Unlock()
	sess := e.sessLocked()
	count := map[string]int{}
	unreal := map[string]float64{}
	for _, l := range sess.openLegs {
		if l.Status == "OPEN" {
			count[l.GroupID]++
			unreal[l.GroupID] += l.UnrealizedPnL
		}
	}
	for i := range sess.openLegs {
		leg := &sess.openLegs[i]
		debit := leg.GroupInitialDebit
		if leg.Status != "OPEN" || leg.Strategy != models.StrategyP2 || leg.PhoenixRound != 0 || debit <= 0 || leg.Quantity <= 0 {
			continue
		}
		realized := sess.groupRealizedPnL[leg.GroupID]
		if realized+unreal[leg.GroupID] >= debit*0.45 {
			leg.MFEActivated = true
		}
		if !leg.MFEActivated || count[leg.GroupID] != 1 {
			continue
		}
		base := debit / float64(leg.Quantity)
		lock := strategy.ComputeP2MFELockPrice(base, (base-leg.EntryPrice)+realized/float64(leg.Quantity))
		if lock > leg.StopLossPrice {
			leg.StopLossPrice, leg.GTTTriggerPrice = lock, lock
			if err := e.store.UpsertPosition(*leg); err != nil {
				e.emitEventLocked("ERROR", "ENGINE", fmt.Sprintf("Persisting P2 MFE Lock for %s failed: %v", leg.Tradingsymbol, err), "")
			}
			e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("P2 MFE Lock raised %s SL to %.2f from next bar", leg.Tradingsymbol, lock), "")
		}
	}
}
