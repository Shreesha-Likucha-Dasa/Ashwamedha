package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
)

// Supervisor runs Gemini or Claude asynchronously to classify market regime into strict JSON.
// It NEVER invokes kite write commands or places orders.
type Supervisor struct {
	httpClient *http.Client
	regimePath string
	reportsDir string
}

func NewSupervisor(regimePath, reportsDir string) *Supervisor {
	return &Supervisor{
		httpClient: &http.Client{Timeout: 20 * time.Second},
		regimePath: regimePath,
		reportsDir: reportsDir,
	}
}

func (s *Supervisor) Classify(ctx context.Context, snap *models.MarketSnapshot, cfg models.Settings, mode models.AIMode, now time.Time) models.RegimeDecision {
	// Deterministic simulated HTTP 503 outage for Stress Test `ai_outage`.
	if snap != nil && snap.SimulateAIOutage {
		dec := SafeFallback(now, cfg.AIProvider, activeModel(cfg), "simulated HTTP 503 Service Unavailable / malformed JSON")
		s.persistRegimeFile(dec)
		return dec
	}

	if mode == models.AIModeMock {
		dec := EvaluateMockWithEnabled(snap, cfg.EnabledStrategies, now)
		s.persistRegimeFile(dec)
		return dec
	}

	start := time.Now()
	var dec models.RegimeDecision
	var err error
	switch cfg.AIProvider {
	case "claude":
		if strings.TrimSpace(cfg.ClaudeAPIKey) == "" {
			err = fmt.Errorf("Claude API key not configured in Settings")
		} else {
			dec, err = s.callClaude(ctx, snap, cfg, now)
		}
	default:
		if strings.TrimSpace(cfg.GeminiAPIKey) == "" {
			err = fmt.Errorf("Gemini API key not configured in Settings")
		} else {
			dec, err = s.callGemini(ctx, snap, cfg, now)
		}
	}

	if err != nil {
		dec = SafeFallback(now, cfg.AIProvider, activeModel(cfg), err.Error())
		dec.LatencyMs = time.Since(start).Milliseconds()
		s.persistRegimeFile(dec)
		return dec
	}

	dec.ID = fmt.Sprintf("reg-%d", now.UnixNano())
	dec.Timestamp = now
	dec.LatencyMs = time.Since(start).Milliseconds()
	s.persistRegimeFile(dec)
	return dec
}

func activeModel(cfg models.Settings) string {
	if cfg.AIProvider == "claude" {
		return cfg.ClaudeModel
	}
	return cfg.GeminiModel
}

func buildPrompt(snap *models.MarketSnapshot, enabled map[string]bool) string {
	if snap == nil {
		return "No market data is available yet. Return NO_TRADE_HAZARD with strategy S0 and allow_new_entries false."
	}
	enabledList := make([]string, 0, len(models.AllStrategyIDs))
	for _, id := range models.AllStrategyIDs {
		if enabled == nil || enabled[string(id)] || id == models.StrategyS0 {
			enabledList = append(enabledList, string(id))
		}
	}
	payload := map[string]any{
		"timestamp_ist":      clock.FormatIST(snap.Timestamp),
		"underlying":         snap.Underlying,
		"spot":               snap.Spot,
		"spot_open":          snap.SpotOpen,
		"spot_high":          snap.SpotHigh,
		"spot_low":           snap.SpotLow,
		"vwap":               snap.VWAP,
		"orb_high":           snap.ORBHigh,
		"orb_low":            snap.ORBLow,
		"india_vix":          snap.VIX,
		"vix_open":           snap.VIXOpen,
		"atr15":              snap.ATR15,
		"trend_7d_pct":       snap.Trend7DPct,
		"trading_dte":        snap.TradingDTE,
		"enabled_strategies": enabledList,
		"source":             snap.Source,
	}
	raw, _ := json.MarshalIndent(payload, "", "  ")
	return fmt.Sprintf(`You are an asynchronous macro regime & risk supervisor for an Indian options engine (KiteEdge v2).
You NEVER place orders. Your job is strictly to classify the macro market regime, set allow_new_entries & risk_multiplier, and suggest the best enabled strategy from the primary playbook (P1-P5) first (fall back to enabled S1-S3 only if no primary strategy fits, or S0 on hazard).

Return a single strict JSON object matching this schema:
{
  "regime": "RANGE_BOUND" | "VOLATILITY_EXPANSION" | "TRENDING" | "NO_TRADE_HAZARD",
  "strategy": "P1" | "P2" | "P3" | "P4" | "P5" | "S0" | "S1" | "S2" | "S3",
  "direction": "NEUTRAL" | "BULLISH" | "BEARISH",
  "conviction": 0-100 integer,
  "risk_multiplier": 0.0 | 0.5 | 1.0,
  "allow_new_entries": boolean,
  "reasoning": "1-2 concise plain-English sentences explaining the choice",
  "key_risks": ["short risk 1", "short risk 2"]
}
Primary playbook guide (prefer enabled P1-P5 over legacy S1-S3):
- RANGE_BOUND -> P1 (7-DTE short ATM +40%% PT) or P5 (CFG_120251 DTE-20 cheap vol), else S1
- VOLATILITY_EXPANSION -> P2 (Long Phoenix-8) or P5 / P3, else S2
- TRENDING -> P3 (bullish CE long 7-DTE) / P4 (bearish CE short 7-DTE) / P2, else S3
- NO_TRADE_HAZARD -> S0 (Cash, allow_new_entries=false, risk_multiplier=0.0)
Return ONLY valid JSON with no markdown fences.

Market Snapshot:
%s`, string(raw))
}

func (s *Supervisor) callGemini(ctx context.Context, snap *models.MarketSnapshot, cfg models.Settings, now time.Time) (models.RegimeDecision, error) {
	model := cfg.GeminiModel
	if model == "" {
		model = "gemini-2.5-flash"
	}
	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", model, cfg.GeminiAPIKey)
	body := map[string]any{
		"contents": []map[string]any{{
			"parts": []map[string]string{{"text": buildPrompt(snap, cfg.EnabledStrategies)}},
		}},
		"generationConfig": map[string]any{
			"temperature":      0.1,
			"responseMimeType": "application/json",
		},
	}
	rawBody, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawBody))
	if err != nil {
		return models.RegimeDecision{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return models.RegimeDecision{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode >= 300 {
		return models.RegimeDecision{}, fmt.Errorf("gemini HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil || len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
		return models.RegimeDecision{}, fmt.Errorf("gemini returned empty/invalid envelope")
	}
	dec, err := parseStrictDecision(parsed.Candidates[0].Content.Parts[0].Text)
	if err != nil {
		return models.RegimeDecision{}, err
	}
	dec.Provider = "gemini"
	dec.Model = model
	dec.Timestamp = now
	return dec, nil
}

func (s *Supervisor) callClaude(ctx context.Context, snap *models.MarketSnapshot, cfg models.Settings, now time.Time) (models.RegimeDecision, error) {
	model := cfg.ClaudeModel
	if model == "" {
		model = "claude-sonnet-4-20250514"
	}
	body := map[string]any{
		"model":      model,
		"max_tokens": 512,
		"messages": []map[string]string{
			{"role": "user", "content": buildPrompt(snap, cfg.EnabledStrategies)},
		},
	}
	rawBody, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.anthropic.com/v1/messages", bytes.NewReader(rawBody))
	if err != nil {
		return models.RegimeDecision{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", cfg.ClaudeAPIKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return models.RegimeDecision{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode >= 300 {
		return models.RegimeDecision{}, fmt.Errorf("claude HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil || len(parsed.Content) == 0 {
		return models.RegimeDecision{}, fmt.Errorf("claude returned empty/invalid envelope")
	}
	dec, err := parseStrictDecision(parsed.Content[0].Text)
	if err != nil {
		return models.RegimeDecision{}, err
	}
	dec.Provider = "claude"
	dec.Model = model
	dec.Timestamp = now
	return dec, nil
}

func parseStrictDecision(text string) (models.RegimeDecision, error) {
	clean := strings.TrimSpace(text)
	clean = strings.TrimPrefix(clean, "```json")
	clean = strings.TrimPrefix(clean, "```")
	clean = strings.TrimSuffix(clean, "```")
	clean = strings.TrimSpace(clean)

	var dec models.RegimeDecision
	if err := json.Unmarshal([]byte(clean), &dec); err != nil {
		return models.RegimeDecision{}, fmt.Errorf("invalid RegimeDecision JSON: %w", err)
	}
	switch dec.Regime {
	case models.RegimeRangeBound, models.RegimeVolExpansion, models.RegimeTrending, models.RegimeNoTradeHazard:
	default:
		return models.RegimeDecision{}, fmt.Errorf("unknown regime %q", dec.Regime)
	}
	if !models.IsValidStrategyID(dec.Strategy) {
		return models.RegimeDecision{}, fmt.Errorf("unknown strategy %q", dec.Strategy)
	}
	if dec.Conviction < 0 || dec.Conviction > 100 {
		dec.Conviction = max(0, min(100, dec.Conviction))
	}
	if dec.RiskMultiplier != 0.0 && dec.RiskMultiplier != 0.5 && dec.RiskMultiplier != 1.0 {
		if dec.RiskMultiplier > 0.75 {
			dec.RiskMultiplier = 1.0
		} else if dec.RiskMultiplier > 0.2 {
			dec.RiskMultiplier = 0.5
		} else {
			dec.RiskMultiplier = 0.0
		}
	}
	if dec.Regime == models.RegimeNoTradeHazard || dec.Strategy == models.StrategyS0 {
		dec.AllowNewEntries = false
		dec.RiskMultiplier = 0.0
	}
	if dec.Direction != "BULLISH" && dec.Direction != "BEARISH" && dec.Direction != "NEUTRAL" {
		dec.Direction = "NEUTRAL"
	}
	if dec.KeyRisks == nil {
		dec.KeyRisks = []string{}
	}
	if strings.TrimSpace(dec.Reasoning) == "" {
		return models.RegimeDecision{}, fmt.Errorf("missing reasoning in RegimeDecision")
	}
	return dec, nil
}

func (s *Supervisor) persistRegimeFile(dec models.RegimeDecision) {
	if s.regimePath == "" {
		return
	}
	raw, err := json.MarshalIndent(dec, "", "  ")
	if err != nil {
		return
	}
	tmp := s.regimePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, s.regimePath)
	}
}

// GenerateAuditReport creates a clean Markdown daily post-market report (and saves to data/reports/).
func (s *Supervisor) GenerateAuditReport(now time.Time, cfg models.Settings, trades []models.ClosedTrade, regimes []models.RegimeDecision, bench models.BenchmarkSummary, killTripped bool) models.AuditReport {
	dateStr := clock.TradingDateIST(now)
	wins := 0
	for _, t := range trades {
		if t.NetPnL > 0 {
			wins++
		}
	}
	winRate := 0.0
	if len(trades) > 0 {
		winRate = float64(wins) / float64(len(trades)) * 100.0
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# KiteEdge Daily Audit — %s\n\n", dateStr)
	fmt.Fprintf(&b, "**Generated:** %s  \n", clock.FormatIST(now))
	fmt.Fprintf(&b, "**Execution Safety:** Dry-Run (`allow_live=%v`)  \n", cfg.AllowLive)
	fmt.Fprintf(&b, "**Kill Switch Status:** %s\n\n", map[bool]string{true: "TRIPPED (Locked)", false: "Healthy (Armed)"}[killTripped])

	fmt.Fprintf(&b, "## Performance vs Raw Baseline (A/B)\n\n")
	fmt.Fprintf(&b, "| Metric | AI-Supervised Engine | Raw S1 Baseline |\n")
	fmt.Fprintf(&b, "| :--- | ---: | ---: |\n")
	fmt.Fprintf(&b, "| Net P&L (after charges) | ₹%.2f | ₹%.2f |\n", bench.AIFilteredPnL, bench.RawBaselinePnL)
	fmt.Fprintf(&b, "| AI Filter Alpha | ₹%.2f | — |\n", bench.AlphaINR)
	fmt.Fprintf(&b, "| Closed Legs | %d | — |\n", len(trades))
	fmt.Fprintf(&b, "| Win Rate | %.1f%% | — |\n", winRate)
	fmt.Fprintf(&b, "| Total Charges | ₹%.2f | — |\n", bench.TotalChargesINR)
	fmt.Fprintf(&b, "| Max Drawdown | ₹%.2f | — |\n\n", bench.MaxDrawdownINR)

	fmt.Fprintf(&b, "## Regime Timeline Summary\n\n")
	if len(regimes) == 0 {
		fmt.Fprintf(&b, "_No regime decisions recorded yet._\n\n")
	} else {
		limit := min(8, len(regimes))
		for i := 0; i < limit; i++ {
			r := regimes[i]
			fmt.Fprintf(&b, "- **%s** · `%s` → **%s** (Conviction %d%%, Risk %.1fx) — %s\n",
				clock.FormatIST(r.Timestamp), r.Regime, r.Strategy, r.Conviction, r.RiskMultiplier, r.Reasoning)
		}
		fmt.Fprintf(&b, "\n")
	}

	fmt.Fprintf(&b, "## Risk & Execution Notes\n\n")
	fmt.Fprintf(&b, "- Every order validated through Kite CLI dry-run guard before local simulation.\n")
	fmt.Fprintf(&b, "- Fills modeled conservatively using live/synthetic **Ask** for buys and **Bid** for sells, plus ₹%.2f slippage buffer.\n", cfg.SlippagePts)
	fmt.Fprintf(&b, "- Intraday MIS mandatory exit set to `%s IST`; Positional NRML DTE exit at `<= %d`.\n", cfg.IntradayExitHHMM, cfg.NRMLMinDTEExit)

	report := models.AuditReport{
		ID:          fmt.Sprintf("rep-%d", now.UnixNano()),
		TradingDate: dateStr,
		Title:       fmt.Sprintf("Daily Audit — %s", dateStr),
		Provider:    cfg.AIProvider,
		Markdown:    b.String(),
		NetPnL:      bench.AIFilteredPnL,
		BaselinePnL: bench.RawBaselinePnL,
		TradeCount:  len(trades),
		CreatedAt:   now,
	}

	if s.reportsDir != "" {
		path := filepath.Join(s.reportsDir, fmt.Sprintf("audit-%s.md", dateStr))
		_ = os.WriteFile(path, []byte(report.Markdown), 0o644)
	}
	return report
}
