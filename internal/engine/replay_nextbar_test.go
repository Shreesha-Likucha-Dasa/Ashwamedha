package engine

import (
	"context"
	"testing"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/feed"
	"kite-edge/internal/models"
)

const (
	nextBarDayT  = "2026-12-17"
	nextBarDayT1 = "2026-12-18"
)

func bhavTwoDayDataset(open, high float64) *feed.BhavcopyDataset {
	ds := bhavTestDataset(nextBarDayT, open, high)
	next := bhavTestDataset(nextBarDayT1, open, high)
	ds.Dates = append(ds.Dates, nextBarDayT1)
	ds.ByDaySym[nextBarDayT1] = next.ByDaySym[nextBarDayT1]
	return ds
}

func stepAndListTrades(t *testing.T, eng *Engine) []models.ClosedTrade {
	t.Helper()
	if _, err := eng.Step(context.Background()); err != nil {
		t.Fatalf("step: %v", err)
	}
	trades, err := eng.store.ListClosedTradesByMode(models.ModeReplay, 10)
	if err != nil {
		t.Fatalf("list trades: %v", err)
	}
	return trades
}

func TestBhavcopyRecoveryLegStopStartsNextBar(t *testing.T) {
	leg := bhavTestLeg("ICICIBANK", bhavTestSym, "2026-12-29")
	leg.PhoenixRound = 1
	leg.OpenedAt = time.Date(2026, 12, 17, 15, 5, 0, 0, clock.IST)
	eng := bhavTestEngine(t, 0, bhavTwoDayDataset(20, 40), nil, leg)

	if trades := stepAndListTrades(t, eng); len(trades) != 0 {
		t.Fatalf("stopped on its own entry day: %+v", trades)
	}
	trades := stepAndListTrades(t, eng)
	if len(trades) != 1 || trades[0].ExitPrice != 32.25 {
		t.Fatalf("want stop fill 32.25 on the next bar, got %+v", trades)
	}
}

func TestBhavcopyP2LockAppliesFromNextBar(t *testing.T) {
	leg := bhavTestLeg("ICICIBANK", bhavTestSym, "2026-12-29")
	leg.Strategy, leg.Side, leg.EntryPrice, leg.StopLossPrice = models.StrategyP2, "BUY", 30, 15
	leg.GroupInitialDebit = 42000
	ds := bhavTwoDayDataset(20, 52)
	ds.ByDaySym[nextBarDayT]["ICICIBANK"].ByExpiry["2026-12-29"][0].Close = 50
	eng := bhavTestEngine(t, 0, ds, nil, leg)
	// The CE leg already closed +8/unit, so Day T's close crosses the 45% MFE trigger and locks at 23.20.
	eng.sessLocked().groupRealizedPnL = map[string]float64{"GRP1": 5600}

	if trades := stepAndListTrades(t, eng); len(trades) != 0 {
		t.Fatalf("lock fired against Day T's own bar: %+v", trades)
	}
	if got := eng.sessLocked().openLegs[0].StopLossPrice; got != 23.2 {
		t.Fatalf("stop after Day T = %.2f, want 23.20", got)
	}
	trades := stepAndListTrades(t, eng)
	if len(trades) != 1 || trades[0].ExitPrice != 20 {
		t.Fatalf("want gap fill at Day T+1 open 20, got %+v", trades)
	}
}
