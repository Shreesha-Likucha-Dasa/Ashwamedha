package engine

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/kite"
	"kite-edge/internal/models"
)

// orderTag is role + strategy + underlying + option type + identity hash + attempt (at most 16 chars, under Kite's 20).
func (e *Engine) orderTag(intent models.OrderIntent, now time.Time) string {
	e.mu.RLock()
	guard := e.sessLocked().riskGuard
	e.mu.RUnlock()
	role := "E"
	if intent.IsExit {
		role = "X"
	}
	und := ""
	if intent.Underlying != "" {
		und = kite.SanitizeTag(intent.Underlying)
		und = und[:min(4, len(und))]
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "%s|%s|%s|%s|%d|%s|%s", clock.TradingDateIST(now), intent.Strategy, intent.GroupID,
		intent.CycleID, intent.PhoenixRound, intent.Tradingsymbol, intent.TransactionType)
	const space = 36 * 36 * 36 * 36 * 36 * 36
	hash := strconv.FormatUint(space+h.Sum64()%space, 36)[1:]
	base := strings.ToUpper(role + string(intent.Strategy) + und + intent.OptionType + hash)

	tag := base
	for attempt := int64(0); attempt < 36; attempt++ {
		tag = base + strings.ToUpper(strconv.FormatInt(attempt, 36))
		// A base entry only moves on after a rejection, so a filled one stays deduplicated. Exits and
		// recovery legs are guarded by leg state, and must never reuse an earlier order's tag.
		var used bool
		var err error
		if intent.IsExit || intent.PhoenixRound > 0 {
			used, err = e.store.HasOrderTag(tag)
			used = used || guard.HasSeenTag(tag)
		} else {
			used, err = e.store.HasRejectedOrderTag(tag)
		}
		if err != nil || !used {
			break
		}
	}
	return tag
}
