package engine

import (
	"context"
	"fmt"
	"time"

	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// checkRecoveryLegs runs delivery, liquidity and pre-trade guards on every leg before any is sent,
// so a predictable refusal never leaves a half-filled recovery. It returns an empty reason when all pass.
func (e *Engine) checkRecoveryLegs(sess *modeSession, snap *models.MarketSnapshot, cfg models.Settings, intents []models.OrderIntent, openLegs []models.PositionLeg, now time.Time) (reason, category string) {
	if n := sess.riskGuard.DailyOrderCount(); n+len(intents) > cfg.MaxDailyOrders {
		return fmt.Sprintf("daily order cap leaves no room for %d legs (%d/%d)", len(intents), n, cfg.MaxDailyOrders), "RISK"
	}
	for i := range intents {
		in := &intents[i]
		dv := risk.CheckDelivery(risk.CutoffEvalTime(now, snap.Source), snap.IsStock, in.TransactionType, in.Expiry, cfg)
		if !dv.AllowEntry {
			return dv.Reason, "DELIVERY"
		}
		if q, ok := snap.Quotes[in.Tradingsymbol]; ok {
			lr := risk.CheckEntryLiquidity(q, in.TransactionType, in.Quantity, snap.IsStock, cfg)
			if !lr.Allowed {
				return fmt.Sprintf("Liquidity guard blocked %s: %s", in.Tradingsymbol, lr.Reason), "RISK"
			}
			in.LimitPrice = lr.CappedLimit
		}
		check := *in
		check.Tag = "" // executeIntent assigns the real, collision-free tag
		if err := sess.riskGuard.ValidateIntent(check, cfg, openLegs); err != nil {
			return err.Error(), "RISK"
		}
		openLegs = append(openLegs, models.PositionLeg{Status: "OPEN", Side: in.TransactionType, Lots: in.Lots})
	}
	return "", ""
}

// unwindHalfRecovery squares off the filled legs of a recovery whose next leg failed. The unwind's P&L
// stays in the cycle's CumulativeLoss, but the round is not consumed. If a leg cannot be closed, trading halts.
func (e *Engine) unwindHalfRecovery(ctx context.Context, sess *modeSession, snap *models.MarketSnapshot, cfg models.Settings, before models.PhoenixCycle, groupID, failedSymbol string) {
	openInGroup := func() []models.PositionLeg {
		var out []models.PositionLeg
		for _, l := range sess.openLegs {
			if l.GroupID == groupID && (l.Status == "OPEN" || l.Status == "EXIT_PENDING_MANUAL") {
				out = append(out, l)
			}
		}
		return out
	}

	e.mu.Lock()
	orphans := openInGroup()
	e.emitEventLocked("CRITICAL", "PHOENIX", fmt.Sprintf("[%s] Half-filled recovery %s: %s failed — squaring off %d filled leg(s).", e.mode, groupID, failedSymbol, len(orphans)), "")
	e.mu.Unlock()
	e.squareOffLegs(ctx, snap, orphans, "PARTIAL_RECOVERY_ROLLBACK")

	e.mu.Lock()
	defer e.mu.Unlock()
	if left := openInGroup(); len(left) > 0 {
		for i := range sess.openLegs {
			if leg := &sess.openLegs[i]; leg.GroupID == groupID && leg.Status == "OPEN" {
				leg.Status, leg.ExitReason = "EXIT_PENDING_MANUAL", "Half-filled recovery unwind failed"
				if err := e.store.UpsertPosition(*leg); err != nil {
					e.emitEventLocked("ERROR", "ENGINE", fmt.Sprintf("Persisting %s failed: %v", leg.Tradingsymbol, err), "")
				}
			}
		}
		e.emitEventLocked("CRITICAL", "PHOENIX", fmt.Sprintf("[%s] UNHEDGED half-recovery %s: unwind failed, close %d leg(s) manually on Kite now!", e.mode, groupID, len(left)), "")
		sess.riskGuard.TripManually("Half-filled Phoenix recovery could not be unwound — manual action required on Kite", sess.realizedPnL+sess.unrealizedPnL, cfg.MaxDailyLossINR)
		return
	}
	// The unwind is already in realized P&L and CumulativeLoss; a retry must not inherit it as group P&L.
	delete(sess.groupRealizedPnL, groupID)
	cyc, ok := sess.phoenixCycles[before.CycleID]
	if !ok {
		return
	}
	cyc.RoundCurrent, cyc.LastExpiry = before.RoundCurrent, before.LastExpiry
	if cyc.CumulativeLoss > 0 {
		cyc.Status = "WAITING_NEXT_DTE"
	}
	if err := e.store.UpsertPhoenixCycle(*cyc); err != nil {
		e.emitEventLocked("ERROR", "ENGINE", fmt.Sprintf("Persisting Phoenix cycle %s failed: %v", cyc.CycleID, err), "")
	}
}
