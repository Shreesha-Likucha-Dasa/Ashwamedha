package engine

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"kite-edge/internal/kite"
	"kite-edge/internal/models"
	"kite-edge/internal/risk"
)

// chaseLadder defines the chasing Marketable LIMIT steps relative to BestAsk/BestBid.
// Attempt 1 (t=0s): ±1%, Attempt 2 (t=3s): ±3%, Attempt 3 (t=6s): ±6%, Attempt 4 (t=10s): ±10%.
var chaseLadder = []struct {
	pct   float64
	delay time.Duration
}{
	{pct: 0.01, delay: 0},
	{pct: 0.03, delay: 3 * time.Second},
	{pct: 0.06, delay: 3 * time.Second},
	{pct: 0.10, delay: 4 * time.Second},
}

// SequenceExitLegs sorts exit legs so SHORT legs (buybacks: exit TransactionType == "BUY")
// ALWAYS execute and complete BEFORE LONG protective wings (exit TransactionType == "SELL").
func SequenceExitLegs(legs []models.PositionLeg) []models.PositionLeg {
	sorted := append([]models.PositionLeg(nil), legs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		iBuyback := sorted[i].Side == "SELL"
		jBuyback := sorted[j].Side == "SELL"
		if iBuyback != jBuyback {
			return iBuyback
		}
		return sorted[i].Tradingsymbol < sorted[j].Tradingsymbol
	})
	return sorted
}

// SequenceExitIntents sorts OrderIntents so buybacks (TransactionType == "BUY") always precede sells.
func SequenceExitIntents(intents []models.OrderIntent) []models.OrderIntent {
	sorted := append([]models.OrderIntent(nil), intents...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].IsExit && sorted[j].IsExit {
			if (sorted[i].TransactionType == "BUY") != (sorted[j].TransactionType == "BUY") {
				return sorted[i].TransactionType == "BUY"
			}
		}
		return false
	})
	return sorted
}

// ComputeChasingLimit computes a Marketable LIMIT exit price snapped to 0.05 tick
// and clamped within NSE Limit Price Protection bounds (±25% of LTP).
func ComputeChasingLimit(side string, refBid, refAsk, ltp float64, chasePct float64) float64 {
	if ltp <= 0 {
		if side == "BUY" {
			ltp = math.Max(0.05, refAsk)
		} else {
			ltp = math.Max(0.05, refBid)
		}
	}
	var raw float64
	if side == "BUY" {
		base := math.Max(ltp, refAsk)
		raw = base * (1.0 + chasePct)
		upper := ltp * 1.25
		if raw > upper {
			raw = upper
		}
	} else {
		base := refBid
		if base <= 0 {
			base = ltp
		}
		base = math.Min(ltp, base)
		raw = base * (1.0 - chasePct)
		lower := ltp * 0.75
		if raw < lower {
			raw = lower
		}
	}
	return risk.SnapTick05(raw)
}

// isZeroLiquidity checks the specific side of the order book needed to execute exitSide:
//   - exitSide == "BUY" (buying back a short leg) requires sellers on SellDepth (Ask side).
//   - exitSide == "SELL" (selling a long leg) requires buyers on BuyDepth (Bid side).
func isZeroLiquidity(q models.OptionQuote, exitSide string, hasQuote bool, snap *models.MarketSnapshot) bool {
	if snap != nil && snap.IlliquidExit {
		return true
	}
	if !hasQuote {
		return false
	}
	if strings.EqualFold(exitSide, "BUY") {
		return len(q.SellDepth) == 0
	}
	return len(q.BuyDepth) == 0
}

// executeSmartExit runs the dedicated Chasing Marketable Limit Exit State Machine for one leg.
// Returns closed=true only after confirmed fill (or dry-run fill with side-appropriate liquidity).
// Never swallows PlaceOrder errors (dry-run or live), refreshes quotes on chase attempts 2-4,
// and marks true failures EXIT_PENDING_MANUAL.
func (e *Engine) executeSmartExit(ctx context.Context, snap *models.MarketSnapshot, cfg models.Settings, intent models.OrderIntent) (closed bool) {
	e.mu.RLock()
	sess := e.sessLocked()
	mode := e.mode
	isVirt := e.activeClk.IsVirtual()
	now := e.activeClk.Now()
	runSeq := e.runSeq
	openCopy := append([]models.PositionLeg(nil), sess.openLegs...)
	e.mu.RUnlock()

	if err := sess.riskGuard.ValidateIntent(intent, cfg, openCopy); err != nil {
		e.mu.Lock()
		e.emitEventLocked("WARN", "EXIT", fmt.Sprintf("[%s] Blocked exit %s %s: %s", mode, intent.TransactionType, intent.Tradingsymbol, err.Error()), "")
		e.mu.Unlock()
		return false
	}

	var q models.OptionQuote
	hasQ := false
	if snap != nil {
		q, hasQ = snap.Quotes[intent.Tradingsymbol]
	}

	isStock := snap != nil && snap.IsStock
	if intent.Underlying != "" && intent.Underlying != "NIFTY" && intent.Underlying != "BANKNIFTY" {
		isStock = true
	}

	// Never send MARKET orders on stock options (Zerodha blocks them).
	orderType := "LIMIT"
	if cfg.UseMarketOrderLiquidExit && !isStock && snap != nil && snap.DTE <= 14 {
		orderType = "MARKET"
	}
	intent.OrderType = orderType
	intent.Tag = kite.SanitizeTag(intent.Tag)

	gttFillBase := intent.LimitPrice
	refBid, refAsk, ltp := intent.LimitPrice, intent.LimitPrice, intent.LimitPrice
	if hasQ {
		if q.Bid > 0 {
			refBid = q.Bid
		}
		if q.Ask > 0 {
			refAsk = q.Ask
		}
		if q.LTP > 0 {
			ltp = q.LTP
		}
	}
	initialLimit := ComputeChasingLimit(intent.TransactionType, refBid, refAsk, ltp, chaseLadder[0].pct)
	intent.LimitPrice = initialLimit

	dryRun := e.kiteClient.EffectiveDryRun()
	kiteOrderID := ""
	kitePreview := ""
	modifyCount := 0
	attempts := 0
	zeroLiq := isZeroLiquidity(q, intent.TransactionType, hasQ, snap)

	// Initial order placement — NEVER swallow errors in either dry-run OR live mode!
	if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() {
		oid, preview, dr, err := e.kiteClient.PlaceOrder(ctx, intent)
		kiteOrderID = oid
		kitePreview = preview
		dryRun = dr
		if err != nil {
			e.recordRejectedOrder(now, mode, isVirt, runSeq, intent, err.Error(), preview, dryRun)
			e.markExitPendingManual(intent, 1, kiteOrderID, fmt.Sprintf("Exit PlaceOrder rejected: %s", err.Error()))
			return false
		}
	} else {
		kitePreview = fmt.Sprintf("dry-run exit preview: kite --json orders place --exchange %s --tradingsymbol %s --transaction-type %s --order-type %s --quantity %d --product %s --price %.2f --dry-run",
			intent.Exchange, intent.Tradingsymbol, intent.TransactionType, intent.OrderType, intent.Quantity, intent.Product, initialLimit)
	}

	filled := false
	fillPrice := initialLimit
	if snap != nil && snap.Source == "bhavcopy" && gttFillBase > 0 && (intent.Reason == "LEG_SL" || !hasQ) {
		// LEG_SL keeps the GTT trigger/Open-gap price instead of the EOD Close; a leg with
		// no bar today exits at its last recorded mark.
		if intent.TransactionType == "BUY" {
			fillPrice = risk.SnapTick05(gttFillBase + cfg.SlippagePts)
		} else {
			fillPrice = risk.SnapTick05(math.Max(0.05, gttFillBase-cfg.SlippagePts))
		}
	} else if hasQ {
		if intent.TransactionType == "BUY" {
			fillPrice = risk.SnapTick05(q.Ask + cfg.SlippagePts)
		} else {
			fillPrice = risk.SnapTick05(math.Max(0.05, q.Bid-cfg.SlippagePts))
		}
	}

	for i, step := range chaseLadder {
		attempts = i + 1
		if i > 0 {
			if step.delay > 0 && !isVirt && !dryRun {
				timer := time.NewTimer(step.delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					e.markExitPendingManual(intent, attempts, kiteOrderID, "Context cancelled while chasing exit order")
					return false
				case <-timer.C:
				}
			}
			// Refresh live quote depth before every chase modify (attempts 2, 3, 4).
			if mode == models.ModeLiveDry && e.kiteClient.BinaryExists() {
				full := intent.Exchange + ":" + intent.Tradingsymbol
				if freshMap, qerr := e.kiteClient.MarketQuoteBatched(ctx, full); qerr == nil {
					if fq, ok := freshMap[full]; ok {
						if fq.Bid > 0 {
							refBid = fq.Bid
						}
						if fq.Ask > 0 {
							refAsk = fq.Ask
						}
						if fq.LTP > 0 {
							ltp = fq.LTP
						}
						q.BuyDepth = fq.BuyDepth
						q.SellDepth = fq.SellDepth
						hasQ = true
						zeroLiq = isZeroLiquidity(q, intent.TransactionType, true, snap)
					}
				}
			}
		}

		if !dryRun && kiteOrderID != "" {
			st, err := e.kiteClient.GetOrderStatus(ctx, kiteOrderID)
			if err == nil {
				upper := strings.ToUpper(st.Status)
				if upper == "COMPLETE" {
					filled = true
					if st.AveragePrice > 0 {
						fillPrice = risk.SnapTick05(st.AveragePrice)
					}
					break
				}
				if upper == "REJECTED" || upper == "CANCELLED" {
					e.markExitPendingManual(intent, attempts, kiteOrderID, fmt.Sprintf("Exit order %s: %s", upper, st.StatusMessage))
					return false
				}
			}
			if i < len(chaseLadder)-1 && modifyCount < kite.MaxOrderModifies {
				nextLimit := ComputeChasingLimit(intent.TransactionType, refBid, refAsk, ltp, chaseLadder[i+1].pct)
				if _, merr := e.kiteClient.ModifyOrder(ctx, kiteOrderID, nextLimit, intent.Quantity); merr == nil {
					modifyCount++
					e.mu.Lock()
					e.emitEventLocked("WARN", "EXIT", fmt.Sprintf("[%s] Chasing exit %s attempt %d/%d via modify → ₹%.2f (order %s)", mode, intent.Tradingsymbol, i+2, len(chaseLadder), nextLimit, kiteOrderID), "")
					e.mu.Unlock()
				}
			}
			continue
		}

		if zeroLiq {
			nextLimit := ComputeChasingLimit(intent.TransactionType, refBid, refAsk, ltp, step.pct)
			e.mu.Lock()
			e.emitEventLocked("WARN", "EXIT", fmt.Sprintf("[%s] Zero-depth exit chase %d/%d for %s (%s side) @ ₹%.2f (±%.0f%%) — no liquidity", mode, attempts, len(chaseLadder), intent.Tradingsymbol, intent.TransactionType, nextLimit, step.pct*100), "")
			e.mu.Unlock()
			if i < len(chaseLadder)-1 {
				modifyCount++
			}
			continue
		}
		filled = true
		break
	}

	if !filled {
		reason := fmt.Sprintf("Exit unfilled after %d chasing Marketable LIMIT attempts (zero/frozen liquidity on %s side) — manual intervention required on Kite mobile!", attempts, intent.TransactionType)
		e.markExitPendingManual(intent, attempts, kiteOrderID, reason)
		e.mu.Lock()
		if !sess.riskGuard.IsTripped() {
			sess.riskGuard.TripManually("Unfilled zero-liquidity exit — manual action required on Kite mobile", sess.realizedPnL+sess.unrealizedPnL, cfg.MaxDailyLossINR)
		}
		e.mu.Unlock()
		return false
	}

	e.finalizeFilledOrder(ctx, now, mode, isVirt, runSeq, cfg, intent, fillPrice, kiteOrderID, kitePreview, "", modifyCount, dryRun)
	return true
}

func (e *Engine) markExitPendingManual(intent models.OrderIntent, attempts int, orderID, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	sess := e.sessLocked()
	for i := range sess.openLegs {
		leg := &sess.openLegs[i]
		if (leg.Status == "OPEN" || leg.Status == "EXIT_PENDING_MANUAL") &&
			leg.Tradingsymbol == intent.Tradingsymbol && leg.GroupID == intent.GroupID {
			leg.Status = "EXIT_PENDING_MANUAL"
			leg.ExitAttempts = attempts
			leg.ExitOrderID = orderID
			leg.ExitReason = reason
			_ = e.store.UpsertPosition(*leg)
			break
		}
	}
	e.emitEventLocked("CRITICAL", "EXIT", fmt.Sprintf("[%s] EXIT_PENDING_MANUAL %s: %s", e.mode, intent.Tradingsymbol, reason), orderID)
}

// chaseExistingExitOrder walks an already-triggered, unfilled/partial broker exit order
// (e.g. a gap-through GTT limit order left OPEN at 09:15 IST) across the live spread via
// `orders modify` — NEVER placing a duplicate exit order!
// In Dry-Run mode it logs read-only and never modifies a broker order.
func (e *Engine) chaseExistingExitOrder(ctx context.Context, snap *models.MarketSnapshot, cfg models.Settings, leg models.PositionLeg, existingOrderID, reason string) bool {
	exitSide := "BUY"
	if leg.Side == "BUY" {
		exitSide = "SELL"
	}
	intent := models.OrderIntent{
		Tag: kite.SanitizeTag("XG" + leg.Tradingsymbol), Strategy: leg.Strategy, GroupID: leg.GroupID,
		Underlying: leg.Underlying, CycleID: leg.CycleID, PhoenixRound: leg.PhoenixRound,
		Exchange: leg.Exchange, Tradingsymbol: leg.Tradingsymbol, Strike: leg.Strike,
		OptionType: leg.OptionType, Expiry: leg.Expiry, TransactionType: exitSide,
		OrderType: "LIMIT", Product: leg.Product, Quantity: leg.Quantity, Lots: leg.Lots,
		LimitPrice: leg.CurrentPrice, Reason: reason, IsExit: true,
	}
	e.mu.RLock()
	sess := e.sessLocked()
	mode := e.mode
	isVirt := e.activeClk.IsVirtual()
	now := e.activeClk.Now()
	runSeq := e.runSeq
	e.mu.RUnlock()

	dryRun := e.kiteClient.EffectiveDryRun()
	if dryRun {
		e.mu.Lock()
		e.emitEventLocked("WARN", "EXIT", fmt.Sprintf("[%s] Dry-Run: detected unfilled GTT exit order %s for %s (%s) — would chase via orders modify (no duplicate PlaceOrder, read-only in Dry-Run).", mode, existingOrderID, leg.Tradingsymbol, reason), "")
		e.mu.Unlock()
		return false
	}

	var q models.OptionQuote
	hasQ := false
	if snap != nil {
		q, hasQ = snap.Quotes[leg.Tradingsymbol]
	}
	refBid, refAsk, ltp := leg.CurrentPrice, leg.CurrentPrice, leg.CurrentPrice
	if hasQ {
		if q.Bid > 0 {
			refBid = q.Bid
		}
		if q.Ask > 0 {
			refAsk = q.Ask
		}
		if q.LTP > 0 {
			ltp = q.LTP
		}
	}

	modifyCount := 0
	fillPrice := ltp
	filled := false
	attempts := 0
	for i, step := range chaseLadder {
		attempts = i + 1
		if i > 0 && step.delay > 0 && !isVirt {
			timer := time.NewTimer(step.delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				e.markExitPendingManual(intent, attempts, existingOrderID, "Context cancelled while chasing GTT exit order")
				return false
			case <-timer.C:
			}
		}
		// Refresh live quote depth before each modify attempt.
		if e.kiteClient.BinaryExists() {
			full := leg.Exchange + ":" + leg.Tradingsymbol
			if freshMap, qerr := e.kiteClient.MarketQuoteBatched(ctx, full); qerr == nil {
				if fq, ok := freshMap[full]; ok {
					if fq.Bid > 0 {
						refBid = fq.Bid
					}
					if fq.Ask > 0 {
						refAsk = fq.Ask
					}
					if fq.LTP > 0 {
						ltp = fq.LTP
					}
				}
			}
		}

		// Step 1: check if already COMPLETE / REJECTED / CANCELLED before modifying.
		st, err := e.kiteClient.GetOrderStatus(ctx, existingOrderID)
		if err == nil {
			upper := strings.ToUpper(st.Status)
			if upper == "COMPLETE" {
				filled = true
				if st.AveragePrice > 0 {
					fillPrice = risk.SnapTick05(st.AveragePrice)
				}
				break
			}
			if upper == "REJECTED" || upper == "CANCELLED" {
				e.markExitPendingManual(intent, attempts, existingOrderID, fmt.Sprintf("GTT exit order %s: %s", upper, st.StatusMessage))
				e.mu.Lock()
				if !sess.riskGuard.IsTripped() {
					sess.riskGuard.TripManually("GTT exit order "+upper+" — manual action required on Kite mobile", sess.realizedPnL+sess.unrealizedPnL, cfg.MaxDailyLossINR)
				}
				e.mu.Unlock()
				return false
			}
		}
		if modifyCount < kite.MaxOrderModifies {
			nextLimit := ComputeChasingLimit(exitSide, refBid, refAsk, ltp, step.pct)
			if _, merr := e.kiteClient.ModifyOrder(ctx, existingOrderID, nextLimit, leg.Quantity); merr == nil {
				modifyCount++
				e.mu.Lock()
				e.emitEventLocked("WARN", "EXIT", fmt.Sprintf("[%s] Chasing gap-through GTT exit %s attempt %d/%d via modify → ₹%.2f (order %s)", mode, leg.Tradingsymbol, attempts, len(chaseLadder), nextLimit, existingOrderID), "")
				e.mu.Unlock()
			}
		}
	}

	if !filled {
		msg := fmt.Sprintf("Gap-through GTT exit %s unfilled after %d modify attempts — manual action required on Kite mobile!", existingOrderID, attempts)
		e.markExitPendingManual(intent, attempts, existingOrderID, msg)
		e.mu.Lock()
		if !sess.riskGuard.IsTripped() {
			sess.riskGuard.TripManually("Unfilled gap-through GTT exit — manual action required on Kite mobile", sess.realizedPnL+sess.unrealizedPnL, cfg.MaxDailyLossINR)
		}
		e.mu.Unlock()
		return false
	}

	intent.LimitPrice = fillPrice
	e.finalizeFilledOrder(ctx, now, mode, isVirt, runSeq, cfg, intent, fillPrice, existingOrderID, "gtt-gap-chase", "", modifyCount, dryRun)
	return true
}
