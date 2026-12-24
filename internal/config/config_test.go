package config

import (
	"reflect"
	"testing"

	"kite-edge/internal/models"
)

func TestDefaultSettingsMatchMix1PresetBNC(t *testing.T) {
	cfg := DefaultSettings()

	if cfg.AllowLive {
		t.Fatalf("expected AllowLive=false by default")
	}
	if cfg.DefaultMode != models.ModeLiveDry || cfg.DefaultProduct != models.ProductNRML {
		t.Fatalf("expected ModeLiveDry + ProductNRML, got mode=%s product=%s", cfg.DefaultMode, cfg.DefaultProduct)
	}
	if cfg.SelectionMode != models.SelectAutoAI || cfg.ManualStrategy != models.StrategyS0 || !cfg.ScannerEnabled || cfg.AIMode != models.AIModeMock {
		t.Fatalf("unexpected selection/scanner/AI defaults: sel=%s manual=%s scanner=%v ai=%s", cfg.SelectionMode, cfg.ManualStrategy, cfg.ScannerEnabled, cfg.AIMode)
	}

	wantStrategies := map[string]bool{
		"P1": true, "P2": true, "P3": true, "P4": true, "P5": true,
		"S0": true,
		"S1": false, "S2": false, "S3": false,
	}
	if !reflect.DeepEqual(cfg.EnabledStrategies, wantStrategies) {
		t.Fatalf("unexpected EnabledStrategies: got %+v want %+v", cfg.EnabledStrategies, wantStrategies)
	}

	if !cfg.UseMonthlyExpiryForP1P4 || cfg.P5CombSLPct != 0.0 || cfg.P5CostPctMin != 2.0 || cfg.P5CostPctMax != 4.0 || cfg.P5MinLegVolume != 20 {
		t.Fatalf("unexpected P1-P5 defaults: monthly=%v p5sl=%.1f band=[%.1f,%.1f] vol=%d",
			cfg.UseMonthlyExpiryForP1P4, cfg.P5CombSLPct, cfg.P5CostPctMin, cfg.P5CostPctMax, cfg.P5MinLegVolume)
	}

	if cfg.MarginCapitalINR != 1250000 || cfg.CompoundProfitsForMargin || cfg.MaxConcurrentBaskets != 4 ||
		cfg.BaseLots != 1 || cfg.MaxLots != 4 || cfg.PhoenixReservePct != 30.0 || cfg.MaxSingleDebitPct != 20.0 {
		t.Fatalf("unexpected capital/margin defaults: cap=%.0f compound=%v baskets=%d lots=%d/%d reserve=%.1f debit=%.1f",
			cfg.MarginCapitalINR, cfg.CompoundProfitsForMargin, cfg.MaxConcurrentBaskets, cfg.BaseLots, cfg.MaxLots, cfg.PhoenixReservePct, cfg.MaxSingleDebitPct)
	}

	if cfg.NRMLMaxDailyLossINR != 45000 || cfg.MaxDailyLossINR != 15000 || cfg.PhoenixMaxCycleLossINR != 100000 ||
		cfg.PhoenixMinRounds != 2 || cfg.PhoenixMinTriggerLossINR != 500 || !cfg.DeliveryCutoffsEnabled ||
		cfg.StockLongExitEDay != 4 || cfg.StockShortExitEDay != 1 || cfg.IndexMinDTEExit != 1 || cfg.NRMLMinDTEExit != 1 ||
		cfg.ExpiryMode != "auto_roll" || cfg.SlippagePts != 0.5 {
		t.Fatalf("unexpected risk/delivery/phoenix defaults: %+v", cfg)
	}

	wantCPs := []string{"09:25", "12:30", "15:05"}
	if cfg.LiveCadenceMode != "scheduled" || !reflect.DeepEqual(cfg.ScheduledCheckpointsIST, wantCPs) ||
		cfg.EODDecisionHHMM != "15:05" || !cfg.EvalSLEODOnly || cfg.EntryStartHHMM != "09:20" {
		t.Fatalf("unexpected cadence defaults: mode=%s cps=%v eod=%s evalSL=%v start=%s",
			cfg.LiveCadenceMode, cfg.ScheduledCheckpointsIST, cfg.EODDecisionHHMM, cfg.EvalSLEODOnly, cfg.EntryStartHHMM)
	}

	if !cfg.BhavcopyAutoSync || cfg.BhavcopySyncHHMM != "19:00" || cfg.BhavcopySyncLookbackDays != 7 ||
		!cfg.BhavcopySyncFOBan || cfg.BhavcopySyncURLTemplate != models.DefaultBhavcopySyncURLTemplate {
		t.Fatalf("unexpected bhavcopy sync defaults: auto=%v hhmm=%s lb=%d ban=%v tmpl=%s",
			cfg.BhavcopyAutoSync, cfg.BhavcopySyncHHMM, cfg.BhavcopySyncLookbackDays, cfg.BhavcopySyncFOBan, cfg.BhavcopySyncURLTemplate)
	}

	// Verify sanitize() restores Mix 1 + Preset B-NC fallbacks for invalid/out-of-range fields.
	bad := models.Settings{
		MaxConcurrentBaskets:     99,
		P5CombSLPct:              -5,
		PhoenixMaxCycleLossINR:   -1,
		MaxDailyLossINR:          0,
		NRMLMaxDailyLossINR:      0,
		MarginCapitalINR:         0,
		DefaultProduct:           "INVALID",
		BhavcopySyncLookbackDays: 999,
	}
	sanitize(&bad)
	if bad.MaxConcurrentBaskets != 4 || bad.P5CombSLPct != 0.0 || bad.PhoenixMaxCycleLossINR != 100000 ||
		bad.MaxDailyLossINR != 15000 || bad.NRMLMaxDailyLossINR != 45000 || bad.MarginCapitalINR != 1250000 ||
		bad.DefaultProduct != models.ProductNRML || bad.BhavcopySyncLookbackDays != 7 ||
		bad.BhavcopySyncHHMM != "19:00" || bad.BhavcopySyncURLTemplate != models.DefaultBhavcopySyncURLTemplate {
		t.Fatalf("unexpected sanitize fallbacks: %+v", bad)
	}
	if !reflect.DeepEqual(bad.EnabledStrategies, wantStrategies) {
		t.Fatalf("expected sanitize to fill Mix 1 EnabledStrategies, got %+v", bad.EnabledStrategies)
	}
}
