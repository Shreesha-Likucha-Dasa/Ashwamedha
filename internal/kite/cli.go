package kite

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/models"
)

const (
	MaxQuoteBatchSize  = 450
	MaxOrderModifies   = 25
	minQuotePaceWindow = time.Second
)

// OrderStatusResult captures the parsed response of `kite --json orders get <order_id>` or `orders list`.
type OrderStatusResult struct {
	OrderID         string  `json:"order_id"`
	Tradingsymbol   string  `json:"tradingsymbol,omitempty"`
	TransactionType string  `json:"transaction_type,omitempty"`
	Tag             string  `json:"tag,omitempty"`
	Status          string  `json:"status"` // OPEN, COMPLETE, REJECTED, CANCELLED, TRIGGER PENDING
	FilledQty       int     `json:"filled_quantity"`
	PendingQty      int     `json:"pending_quantity"`
	AveragePrice    float64 `json:"average_price"`
	StatusMessage   string  `json:"status_message"`
	Raw             string  `json:"-"`
}

// GTTListEntry captures one trigger from `kite --json gtt list`.
type GTTListEntry struct {
	ID             string `json:"id"`
	Status         string `json:"status"` // active, triggered, disabled, rejected, cancelled
	Tradingsymbol  string `json:"tradingsymbol"`
	TriggerOrderID string `json:"trigger_order_id,omitempty"`
	Raw            string `json:"-"`
}

// Client wraps the official statically linked Zerodha `kite` CLI binary via subprocess.
// Hard Safety Lock: `--confirm` is NEVER appended unless unsafeLiveFlag AND allowLive() are BOTH true.
type Client struct {
	mu              sync.RWMutex
	binaryPath      string
	configPath      string
	proxyURL        string
	unsafeLiveFlag  bool
	allowLiveFn     func() bool
	expiredReason   string
	expiredAtModTS  time.Time
	quoteMu         sync.Mutex
	lastQuoteCallAt time.Time
}

func (c *Client) SetProxyURL(proxyURL string) {
	c.mu.Lock()
	c.proxyURL = strings.TrimSpace(proxyURL)
	c.mu.Unlock()
}

func NewClient(binaryPath, configPath string, unsafeLiveFlag bool, allowLiveFn func() bool) *Client {
	if allowLiveFn == nil {
		allowLiveFn = func() bool { return false }
	}
	if binaryPath == "" {
		binaryPath = FindKiteBinary(filepath.Dir(configPath))
	}
	return &Client{
		binaryPath:     binaryPath,
		configPath:     configPath,
		unsafeLiveFlag: unsafeLiveFlag,
		allowLiveFn:    allowLiveFn,
	}
}

// SanitizeTag guarantees every Kite `--tag` is strictly 1-20 ASCII alphanumeric characters (no hyphens).
func SanitizeTag(raw string) string {
	var b strings.Builder
	b.Grow(20)
	for i := 0; i < len(raw) && b.Len() < 20; i++ {
		ch := raw[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			b.WriteByte(ch)
		}
	}
	if b.Len() == 0 {
		return "KITEEDGE"
	}
	return b.String()
}

// FindKiteBinary searches next to the running binary, inside dataDir, then PATH.
func FindKiteBinary(dataDir string) string {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "kite"), filepath.Join(dir, "bin", "kite"))
	}
	if dataDir != "" {
		candidates = append(candidates, filepath.Join(dataDir, "kite"), filepath.Join(filepath.Dir(dataDir), "kite"))
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath("kite"); err == nil {
		return p
	}
	return "kite"
}

func (c *Client) BinaryPath() string { return c.binaryPath }
func (c *Client) ConfigPath() string { return c.configPath }

func (c *Client) BinaryExists() bool {
	if filepath.IsAbs(c.binaryPath) {
		info, err := os.Stat(c.binaryPath)
		return err == nil && !info.IsDir()
	}
	_, err := exec.LookPath(c.binaryPath)
	return err == nil
}

// EffectiveDryRun returns true unless BOTH the CLI --unsafe-live flag and runtime allow_live=true are enabled.
func (c *Client) EffectiveDryRun() bool {
	return !(c.unsafeLiveFlag && c.allowLiveFn())
}

// MarkSessionExpired flags the current token as expired until kite_config.json is refreshed.
func (c *Client) MarkSessionExpired(reason string) {
	var mod time.Time
	if info, err := os.Stat(c.configPath); err == nil {
		mod = info.ModTime()
	}
	c.mu.Lock()
	c.expiredReason = strings.TrimSpace(reason)
	c.expiredAtModTS = mod
	c.mu.Unlock()
}

// ClearSessionExpired clears an expiry flag (called after fresh login or passing Doctor).
func (c *Client) ClearSessionExpired() {
	c.mu.Lock()
	c.expiredReason = ""
	c.expiredAtModTS = time.Time{}
	c.mu.Unlock()
}

// SessionExpiredAlert returns the non-empty expiry alert if a TokenException / MissingSession occurred.
func (c *Client) SessionExpiredAlert() string {
	c.mu.RLock()
	reason := c.expiredReason
	modAt := c.expiredAtModTS
	c.mu.RUnlock()
	if reason == "" {
		return ""
	}
	if info, err := os.Stat(c.configPath); err == nil && !modAt.IsZero() && info.ModTime().After(modAt) {
		c.ClearSessionExpired()
		return ""
	}
	return reason
}

// IsTokenAuthError reports whether a Kite CLI error indicates an expired or missing session.
func IsTokenAuthError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "tokenexception") ||
		strings.Contains(lower, "missingsession") ||
		strings.Contains(lower, "invalid token") ||
		strings.Contains(lower, "incorrect `api_key` or `access_token`") ||
		strings.Contains(lower, "session expired; run `kite auth login`") ||
		strings.Contains(lower, "session expired") ||
		strings.Contains(lower, "not logged in")
}

func isTokenAuthError(err error) bool {
	return IsTokenAuthError(err)
}

// BuildPlaceOrderArgs constructs the exact `kite orders place` invocation.
// Exported for strict unit testing of the Dry-Run Hard Safety Lock.
func (c *Client) BuildPlaceOrderArgs(intent models.OrderIntent) []string {
	orderType := intent.OrderType
	if orderType == "" {
		orderType = "LIMIT"
	}
	args := []string{
		"--json",
		"orders", "place",
		"--exchange", intent.Exchange,
		"--tradingsymbol", intent.Tradingsymbol,
		"--transaction-type", intent.TransactionType,
		"--order-type", orderType,
		"--quantity", strconv.Itoa(intent.Quantity),
		"--product", string(intent.Product),
		"--validity", "DAY",
	}
	if orderType == "LIMIT" && intent.LimitPrice > 0 {
		args = append(args, "--price", fmt.Sprintf("%.2f", intent.LimitPrice))
	}
	if orderType == "MARKET" || orderType == "SL-M" {
		args = append(args, "--market-protection", "-1")
	}
	if intent.Tag != "" {
		args = append(args, "--tag", SanitizeTag(intent.Tag))
	}
	if c.EffectiveDryRun() {
		args = append(args, "--dry-run")
	} else {
		args = append(args, "--confirm")
	}
	return args
}

// GTTLimitPrice computes a marketable limit buffer around triggerPrice snapped to NSE's 0.05 tick:
//   - BUY exit (covering a short leg SL): trigger * 1.015
//   - SELL exit (closing a long leg SL):  trigger * 0.985
func GTTLimitPrice(exitSide string, triggerPrice float64) float64 {
	buf := 0.985
	if strings.EqualFold(exitSide, "BUY") {
		buf = 1.015
	}
	v := math.Max(0.05, triggerPrice*buf)
	return math.Round(v*20) / 20
}

// BuildGTTPlaceArgs builds the `kite gtt place` invocation for NRML server-side protection previews
// with a marketable limit buffer so triggered GTTs fill promptly instead of sitting open.
func (c *Client) BuildGTTPlaceArgs(intent models.OrderIntent, triggerPrice, lastPrice float64) []string {
	condJSON, _ := json.Marshal(map[string]any{
		"exchange":       intent.Exchange,
		"tradingsymbol":  intent.Tradingsymbol,
		"trigger_values": []float64{triggerPrice},
		"last_price":     lastPrice,
	})
	exitSide := "BUY"
	if intent.TransactionType == "BUY" {
		exitSide = "SELL"
	}
	limitPrice := GTTLimitPrice(exitSide, triggerPrice)
	ordersJSON, _ := json.Marshal([]map[string]any{{
		"exchange":         intent.Exchange,
		"tradingsymbol":    intent.Tradingsymbol,
		"transaction_type": exitSide,
		"quantity":         intent.Quantity,
		"order_type":       "LIMIT",
		"product":          string(intent.Product),
		"price":            limitPrice,
	}})
	args := []string{
		"--json",
		"gtt", "place",
		"--type", "single",
		"--condition-json", string(condJSON),
		"--orders-json", string(ordersJSON),
	}
	if c.EffectiveDryRun() {
		args = append(args, "--dry-run")
	} else {
		args = append(args, "--confirm")
	}
	return args
}

// BuildGTTModifyArgs builds the `kite gtt modify` invocation to update a standing NRML GTT stop-loss
// (for example, when P2 MFE Profit-Floor Lock raises the surviving leg's stop-loss or rec_mtc moves SL to cost).
func (c *Client) BuildGTTModifyArgs(triggerID, exchange, tradingsymbol, exitSide, product string, qty int, triggerPrice, lastPrice float64) []string {
	condJSON, _ := json.Marshal(map[string]any{
		"exchange":       exchange,
		"tradingsymbol":  tradingsymbol,
		"trigger_values": []float64{triggerPrice},
		"last_price":     lastPrice,
	})
	limitPrice := GTTLimitPrice(exitSide, triggerPrice)
	ordersJSON, _ := json.Marshal([]map[string]any{{
		"exchange":         exchange,
		"tradingsymbol":    tradingsymbol,
		"transaction_type": exitSide,
		"quantity":         qty,
		"order_type":       "LIMIT",
		"product":          product,
		"price":            limitPrice,
	}})
	args := []string{
		"--json",
		"gtt", "modify",
		"--trigger-id", triggerID,
		"--type", "single",
		"--condition-json", string(condJSON),
		"--orders-json", string(ordersJSON),
	}
	if c.EffectiveDryRun() {
		args = append(args, "--dry-run")
	} else {
		args = append(args, "--confirm")
	}
	return args
}

func (c *Client) BuildModifyOrderArgs(orderID string, price float64, qty int) []string {
	args := []string{"--json", "orders", "modify", "--order-id", orderID}
	if qty > 0 {
		args = append(args, "--quantity", strconv.Itoa(qty))
	}
	if price > 0 {
		args = append(args, "--price", fmt.Sprintf("%.2f", price))
	}
	if c.EffectiveDryRun() {
		args = append(args, "--dry-run")
	} else {
		args = append(args, "--confirm")
	}
	return args
}

func (c *Client) BuildCancelOrderArgs(orderID string) []string {
	args := []string{"--json", "orders", "cancel", "--order-id", orderID}
	if c.EffectiveDryRun() {
		args = append(args, "--dry-run")
	} else {
		args = append(args, "--confirm")
	}
	return args
}

func (c *Client) Env() []string {
	c.mu.RLock()
	proxy := c.proxyURL
	c.mu.RUnlock()

	dataDir := filepath.Dir(c.configPath)
	cacheDir := filepath.Join(dataDir, "kite_cache")
	cfgHome := filepath.Join(dataDir, "kite_xdg_config")
	_ = os.MkdirAll(cacheDir, 0o755)
	_ = os.MkdirAll(cfgHome, 0o755)

	env := append(os.Environ(),
		"KITE_CONFIG="+c.configPath,
		"XDG_CACHE_HOME="+cacheDir,
		"XDG_CONFIG_HOME="+cfgHome,
	)
	if proxy != "" {
		env = append(env,
			"HTTPS_PROXY="+proxy,
			"https_proxy="+proxy,
			"HTTP_PROXY="+proxy,
			"http_proxy="+proxy,
			"ALL_PROXY="+proxy,
			"all_proxy="+proxy,
			"NO_PROXY=127.0.0.1,localhost",
			"no_proxy=127.0.0.1,localhost",
		)
	}
	return env
}

func (c *Client) run(ctx context.Context, args ...string) ([]byte, error) {
	if !c.BinaryExists() {
		return nil, fmt.Errorf("kite binary not found at %s", c.binaryPath)
	}
	cmd := exec.CommandContext(ctx, c.binaryPath, args...)
	cmd.Env = c.Env()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		outErr := fmt.Errorf("kite %s: %s", strings.Join(args[:min(3, len(args))], " "), msg)
		if isTokenAuthError(outErr) {
			c.MarkSessionExpired("Kite token expired — click Login / Refresh Token")
		}
		return stdout.Bytes(), outErr
	}
	return stdout.Bytes(), nil
}

// ReadLocalConfigInfo inspects kite_config.json safely without returning access_token.
func (c *Client) ReadLocalConfigInfo() (userID string, tokenPresent bool) {
	raw, err := os.ReadFile(c.configPath)
	if err != nil {
		return "", false
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", false
	}
	if uid, ok := obj["user_id"].(string); ok {
		userID = uid
	}
	if tok, ok := obj["access_token"].(string); ok && strings.TrimSpace(tok) != "" {
		tokenPresent = true
	}
	return userID, tokenPresent
}

// IsConfigStaleBefore6AMIST returns true if kite_config.json was last modified before today's 06:00 IST.
// Zerodha Kite expires all access tokens daily around 06:00 IST.
func IsConfigStaleBefore6AMIST(modTime, now time.Time) bool {
	istNow := now.In(clock.IST)
	cutoff := time.Date(istNow.Year(), istNow.Month(), istNow.Day(), 6, 0, 0, 0, clock.IST)
	// Before 06:00 IST today, the previous reset happened at yesterday's 06:00 IST.
	if istNow.Before(cutoff) {
		cutoff = cutoff.AddDate(0, 0, -1)
	}
	return modTime.In(clock.IST).Before(cutoff)
}

func (c *Client) SessionStatus(ctx context.Context, now time.Time, runDoctor bool) models.KiteSessionStatus {
	uid, tokPresent := c.ReadLocalConfigInfo()
	st := models.KiteSessionStatus{
		BinaryFound:   c.BinaryExists(),
		BinaryPath:    c.binaryPath,
		ConfigPath:    c.configPath,
		UserID:        uid,
		TokenPresent:  tokPresent,
		LastCheckedAt: now.UTC().Format(time.RFC3339),
	}
	if !st.BinaryFound {
		st.StatusMessage = "Kite CLI binary not installed yet"
		return st
	}
	if !tokPresent {
		st.StatusMessage = "Session expired or not logged in"
		return st
	}
	if runDoctor {
		dctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		out, err := c.run(dctx, "--json", "doctor")
		st.DoctorRaw = string(out)
		if err != nil {
			st.Connected = false
			st.StatusMessage = "Doctor reported issue — refresh token"
			return st
		}
		c.ClearSessionExpired()
		st.Connected = true
		st.StatusMessage = "Connected and verified"
		return st
	}

	if alert := c.SessionExpiredAlert(); alert != "" {
		st.Connected = false
		st.StatusMessage = alert
		return st
	}
	if info, err := os.Stat(c.configPath); err == nil {
		if IsConfigStaleBefore6AMIST(info.ModTime(), now) {
			st.Connected = false
			st.StatusMessage = "Likely expired (pre-06:00 IST) — Refresh Token"
			return st
		}
	}
	st.Connected = true
	st.StatusMessage = "Token present locally (click Doctor to verify live)"
	return st
}

func (c *Client) Doctor(ctx context.Context) (map[string]any, string, error) {
	out, err := c.run(ctx, "--json", "doctor")
	raw := string(out)
	var parsed map[string]any
	_ = json.Unmarshal(out, &parsed)
	if err == nil {
		c.ClearSessionExpired()
	}
	return parsed, raw, err
}

func (c *Client) MarketQuote(ctx context.Context, instruments ...string) (map[string]models.Quote, error) {
	return c.MarketQuoteBatched(ctx, instruments...)
}

// MarketQuoteBatched chunks instruments into <= 450 per CLI invocation and paces calls <= 1 req/sec.
func (c *Client) MarketQuoteBatched(ctx context.Context, instruments ...string) (map[string]models.Quote, error) {
	if len(instruments) == 0 {
		return map[string]models.Quote{}, nil
	}
	merged := make(map[string]models.Quote, len(instruments))
	for start := 0; start < len(instruments); start += MaxQuoteBatchSize {
		end := min(len(instruments), start+MaxQuoteBatchSize)
		batch := instruments[start:end]

		c.quoteMu.Lock()
		wait := minQuotePaceWindow - time.Since(c.lastQuoteCallAt)
		if wait > 0 && !c.lastQuoteCallAt.IsZero() {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				c.quoteMu.Unlock()
				return merged, ctx.Err()
			case <-timer.C:
			}
		}
		c.lastQuoteCallAt = time.Now()
		c.quoteMu.Unlock()

		args := append([]string{"--json", "market", "quote"}, batch...)
		out, err := c.run(ctx, args...)
		if err != nil {
			return merged, err
		}
		parsed, perr := parseMarketQuotes(out, batch)
		if perr != nil {
			return merged, perr
		}
		for k, v := range parsed {
			merged[k] = v
		}
	}
	return merged, nil
}

func parseMarketQuotes(raw []byte, instruments []string) (map[string]models.Quote, error) {
	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	rawMap := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &envelope); err == nil && len(envelope.Data) > 0 {
		rawMap = envelope.Data
	} else if err := json.Unmarshal(raw, &rawMap); err != nil {
		return nil, fmt.Errorf("parse kite quote json: %w", err)
	}

	res := make(map[string]models.Quote, len(rawMap))
	for k, v := range rawMap {
		var item struct {
			LastPrice float64 `json:"last_price"`
			Volume    int64   `json:"volume"`
			OI        int64   `json:"oi"`
			OHLC      struct {
				Open  float64 `json:"open"`
				High  float64 `json:"high"`
				Low   float64 `json:"low"`
				Close float64 `json:"close"`
			} `json:"ohlc"`
			Depth struct {
				Buy  []models.DepthLevel `json:"buy"`
				Sell []models.DepthLevel `json:"sell"`
			} `json:"depth"`
		}
		if err := json.Unmarshal(v, &item); err != nil {
			continue
		}
		bid := item.LastPrice
		ask := item.LastPrice
		if len(item.Depth.Buy) > 0 && item.Depth.Buy[0].Price > 0 {
			bid = item.Depth.Buy[0].Price
		}
		if len(item.Depth.Sell) > 0 && item.Depth.Sell[0].Price > 0 {
			ask = item.Depth.Sell[0].Price
		}
		buyDepth := item.Depth.Buy
		if len(buyDepth) > 5 {
			buyDepth = buyDepth[:5]
		}
		sellDepth := item.Depth.Sell
		if len(sellDepth) > 5 {
			sellDepth = sellDepth[:5]
		}
		exch, sym, _ := strings.Cut(k, ":")
		res[k] = models.Quote{
			Instrument: k,
			Exchange:   exch,
			Symbol:     sym,
			LTP:        item.LastPrice,
			Bid:        bid,
			Ask:        ask,
			Open:       item.OHLC.Open,
			High:       item.OHLC.High,
			Low:        item.OHLC.Low,
			Close:      item.OHLC.Close,
			Volume:     item.Volume,
			OI:         item.OI,
			BuyDepth:   buyDepth,
			SellDepth:  sellDepth,
		}
	}
	return res, nil
}

// StreamTicks runs `kite --json stream ticks` and delivers parsed quote lines until ctx is cancelled.
func (c *Client) StreamTicks(ctx context.Context, instruments []string, onTick func(line string)) error {
	if !c.BinaryExists() || len(instruments) == 0 {
		return fmt.Errorf("cannot stream ticks: kite binary or instruments missing")
	}
	args := []string{"--json", "stream", "ticks", "--mode", "quote", "--limit", "0", "--timeout-seconds", "0"}
	args = append(args, instruments...)
	cmd := exec.CommandContext(ctx, c.binaryPath, args...)
	cmd.Env = c.Env()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		onTick(scanner.Text())
	}
	_ = cmd.Wait()
	return scanner.Err()
}

func (c *Client) BasketMargins(ctx context.Context, orders []map[string]any) (string, error) {
	payload, _ := json.Marshal(orders)
	out, err := c.run(ctx, "--json", "margins", "basket", "--input-json", string(payload), "--consider-positions")
	return string(out), err
}

// BasketMarginsTotal returns Zerodha's real hedged basket margin requirement (final.total).
func (c *Client) BasketMarginsTotal(ctx context.Context, orders []map[string]any) (float64, string, error) {
	raw, err := c.BasketMargins(ctx, orders)
	if err != nil {
		return 0, "", err
	}
	var resp struct {
		Final struct {
			Total    float64 `json:"total"`
			Span     float64 `json:"span"`
			Exposure float64 `json:"exposure"`
		} `json:"final"`
		Initial struct {
			Total float64 `json:"total"`
		} `json:"initial"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return 0, "", fmt.Errorf("parse basket margins: %w", err)
	}
	if resp.Final.Total > 0 {
		return math.Round(resp.Final.Total*100) / 100, "kite-basket-api", nil
	}
	if resp.Initial.Total > 0 {
		return math.Round(resp.Initial.Total*100) / 100, "kite-basket-initial", nil
	}
	return 0, "", fmt.Errorf("basket margin response missing total")
}

func (c *Client) OrderCharges(ctx context.Context, orders []map[string]any) (models.ChargesBreakdown, error) {
	payload, _ := json.Marshal(orders)
	out, err := c.run(ctx, "--json", "margins", "charges", "--input-json", string(payload))
	if err != nil {
		return models.ChargesBreakdown{}, err
	}
	var parsed []struct {
		Charges struct {
			TransactionTax   float64 `json:"transaction_tax"`
			ExchangeTurnover float64 `json:"exchange_turnover_charge"`
			SEBITurnover     float64 `json:"sebi_turnover_charge"`
			StampDuty        float64 `json:"stamp_duty"`
			Brokerage        float64 `json:"brokerage"`
			GST              struct {
				Total float64 `json:"total"`
			} `json:"gst"`
			Total float64 `json:"total"`
		} `json:"charges"`
	}
	if err := json.Unmarshal(out, &parsed); err == nil && len(parsed) > 0 {
		ch := parsed[0].Charges
		return models.ChargesBreakdown{
			Brokerage:   ch.Brokerage,
			STT:         ch.TransactionTax,
			ExchangeTxn: ch.ExchangeTurnover,
			SEBI:        ch.SEBITurnover,
			StampDuty:   ch.StampDuty,
			GST:         ch.GST.Total,
			Total:       ch.Total,
			Source:      "kite-cli",
		}, nil
	}
	return models.ChargesBreakdown{}, fmt.Errorf("unexpected charges response")
}

func (c *Client) PortfolioPositions(ctx context.Context) (string, error) {
	out, err := c.run(ctx, "--json", "portfolio", "positions")
	return string(out), err
}

// InstrumentMatch represents one record from `kite --json market search`.
type InstrumentMatch struct {
	Exchange        string  `json:"exchange"`
	Tradingsymbol   string  `json:"tradingsymbol"`
	Name            string  `json:"name"`
	Expiry          string  `json:"expiry"`
	Strike          float64 `json:"strike"`
	InstrumentType  string  `json:"instrument_type"` // CE, PE, FUT
	Segment         string  `json:"segment"`
	LotSize         int     `json:"lot_size"`
	InstrumentToken int64   `json:"instrument_token"`
}

func (c *Client) SearchInstruments(ctx context.Context, query, exchange string, limit int) ([]InstrumentMatch, error) {
	if limit < 0 {
		limit = 0
	}
	args := []string{"--json", "market", "search", query, "--limit", strconv.Itoa(limit)}
	if exchange != "" {
		args = append(args, "--exchange", exchange)
	}
	out, err := c.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var env struct {
		Matches []InstrumentMatch `json:"matches"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		return nil, fmt.Errorf("parse market search: %w", err)
	}
	return env.Matches, nil
}

func (c *Client) HistoricalCandles(ctx context.Context, instrumentToken, interval, fromTS, toTS string) ([]models.Candle, error) {
	out, err := c.run(ctx, "--json", "historical", "candles",
		"--instrument-token", instrumentToken,
		"--interval", interval,
		"--from", fromTS,
		"--to", toTS,
		"--oi",
	)
	if err != nil {
		return nil, err
	}
	var rawRows []json.RawMessage
	var topEnv struct {
		Candles []json.RawMessage `json:"candles"`
	}
	var dataEnv struct {
		Data struct {
			Candles []json.RawMessage `json:"candles"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &topEnv); err == nil && len(topEnv.Candles) > 0 {
		rawRows = topEnv.Candles
	} else if err := json.Unmarshal(out, &dataEnv); err == nil && len(dataEnv.Data.Candles) > 0 {
		rawRows = dataEnv.Data.Candles
	} else if err := json.Unmarshal(out, &rawRows); err != nil {
		return nil, fmt.Errorf("unexpected historical candles JSON format")
	}
	candles := make([]models.Candle, 0, len(rawRows))
	for _, row := range rawRows {
		var arr []any
		if err := json.Unmarshal(row, &arr); err == nil && len(arr) >= 5 {
			tsStr, _ := arr[0].(string)
			ts, err := parseKiteTimestamp(tsStr)
			if err != nil {
				continue
			}
			o, _ := arr[1].(float64)
			h, _ := arr[2].(float64)
			l, _ := arr[3].(float64)
			cl, _ := arr[4].(float64)
			var vol, oi float64
			if len(arr) > 5 {
				vol, _ = arr[5].(float64)
			}
			if len(arr) > 6 {
				oi, _ = arr[6].(float64)
			}
			candles = append(candles, models.Candle{Timestamp: ts, Open: o, High: h, Low: l, Close: cl, Volume: int64(vol), OI: int64(oi)})
			continue
		}
		var obj struct {
			Date   string  `json:"date"`
			Open   float64 `json:"open"`
			High   float64 `json:"high"`
			Low    float64 `json:"low"`
			Close  float64 `json:"close"`
			Volume int64   `json:"volume"`
			OI     int64   `json:"oi"`
		}
		if err := json.Unmarshal(row, &obj); err == nil && obj.Close > 0 {
			ts, err := parseKiteTimestamp(obj.Date)
			if err != nil {
				continue
			}
			candles = append(candles, models.Candle{Timestamp: ts, Open: obj.Open, High: obj.High, Low: obj.Low, Close: obj.Close, Volume: obj.Volume, OI: obj.OI})
		}
	}
	return candles, nil
}

func parseKiteTimestamp(s string) (time.Time, error) {
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05-0700",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized kite timestamp %q", s)
}

func parseOrderID(raw []byte) string {
	var env struct {
		OrderID string `json:"order_id"`
		Data    struct {
			OrderID string `json:"order_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err == nil {
		if env.OrderID != "" {
			return env.OrderID
		}
		if env.Data.OrderID != "" {
			return env.Data.OrderID
		}
	}
	return ""
}

// PlaceOrder executes `kite --json orders place` (dry-run preview unless both safety gates are enabled).
func (c *Client) PlaceOrder(ctx context.Context, intent models.OrderIntent) (orderID, preview string, dryRun bool, err error) {
	dryRun = c.EffectiveDryRun()
	args := c.BuildPlaceOrderArgs(intent)
	out, err := c.run(ctx, args...)
	if err != nil {
		return "", string(out), dryRun, err
	}
	return parseOrderID(out), string(out), dryRun, nil
}

// GetOrderStatus calls `kite --json orders get <order_id>` to verify actual fill completion/rejection.
func (c *Client) GetOrderStatus(ctx context.Context, orderID string) (OrderStatusResult, error) {
	out, err := c.run(ctx, "--json", "orders", "get", orderID)
	res := OrderStatusResult{OrderID: orderID, Raw: string(out)}
	if err != nil {
		return res, err
	}
	var env struct {
		Data   OrderStatusResult   `json:"data"`
		Orders []OrderStatusResult `json:"orders"`
		Status string              `json:"status"`
	}
	if jerr := json.Unmarshal(out, &env); jerr == nil {
		if env.Data.Status != "" {
			res = env.Data
			res.Raw = string(out)
			return res, nil
		}
		if len(env.Orders) > 0 {
			res = env.Orders[len(env.Orders)-1]
			res.Raw = string(out)
			return res, nil
		}
	}
	var direct OrderStatusResult
	if jerr := json.Unmarshal(out, &direct); jerr == nil && direct.Status != "" {
		direct.Raw = string(out)
		return direct, nil
	}
	var arr []OrderStatusResult
	if jerr := json.Unmarshal(out, &arr); jerr == nil && len(arr) > 0 {
		last := arr[len(arr)-1]
		last.Raw = string(out)
		return last, nil
	}
	return res, fmt.Errorf("unexpected orders get response for %s", orderID)
}

// ListOrders wraps `kite --json orders list` (strictly read-only).
func (c *Client) ListOrders(ctx context.Context) ([]OrderStatusResult, error) {
	out, err := c.run(ctx, "--json", "orders", "list")
	if err != nil {
		return nil, err
	}
	var direct []OrderStatusResult
	if json.Unmarshal(out, &direct) == nil {
		return direct, nil
	}
	var env struct {
		Data   []OrderStatusResult `json:"data"`
		Orders []OrderStatusResult `json:"orders"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		return nil, fmt.Errorf("parse orders list: %w", err)
	}
	if env.Orders != nil {
		return env.Orders, nil
	}
	return env.Data, nil
}

// ListGTTs wraps `kite --json gtt list` (strictly read-only).
func (c *Client) ListGTTs(ctx context.Context) ([]GTTListEntry, error) {
	out, err := c.run(ctx, "--json", "gtt", "list")
	if err != nil {
		return nil, err
	}
	type rawGTT struct {
		ID            any    `json:"id"`
		TriggerID     any    `json:"trigger_id"`
		Status        string `json:"status"`
		Tradingsymbol string `json:"tradingsymbol"`
		Condition     struct {
			Tradingsymbol string `json:"tradingsymbol"`
		} `json:"condition"`
		Orders []struct {
			Tradingsymbol string `json:"tradingsymbol"`
			Result        struct {
				OrderResult struct {
					OrderID string `json:"order_id"`
				} `json:"order_result"`
				OrderID string `json:"order_id"`
			} `json:"result"`
		} `json:"orders"`
	}
	parseSlice := func(items []rawGTT) []GTTListEntry {
		res := make([]GTTListEntry, 0, len(items))
		for _, it := range items {
			idVal := it.ID
			if idVal == nil {
				idVal = it.TriggerID
			}
			idStr := ""
			switch v := idVal.(type) {
			case string:
				idStr = strings.TrimSpace(v)
			case float64:
				if v > 0 {
					idStr = strconv.FormatInt(int64(v), 10)
				}
			}
			tsym := strings.TrimSpace(it.Tradingsymbol)
			if tsym == "" {
				tsym = strings.TrimSpace(it.Condition.Tradingsymbol)
			}
			trigOID := ""
			for _, ord := range it.Orders {
				if tsym == "" && ord.Tradingsymbol != "" {
					tsym = strings.TrimSpace(ord.Tradingsymbol)
				}
				if ord.Result.OrderResult.OrderID != "" {
					trigOID = strings.TrimSpace(ord.Result.OrderResult.OrderID)
				} else if ord.Result.OrderID != "" {
					trigOID = strings.TrimSpace(ord.Result.OrderID)
				}
			}
			res = append(res, GTTListEntry{
				ID: idStr, Status: strings.ToLower(strings.TrimSpace(it.Status)),
				Tradingsymbol: tsym, TriggerOrderID: trigOID,
			})
		}
		return res
	}
	var direct []rawGTT
	if json.Unmarshal(out, &direct) == nil {
		return parseSlice(direct), nil
	}
	var env struct {
		Data     []rawGTT `json:"data"`
		Triggers []rawGTT `json:"triggers"`
		GTTs     []rawGTT `json:"gtts"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		return nil, fmt.Errorf("parse gtt list: %w", err)
	}
	if env.Triggers != nil {
		return parseSlice(env.Triggers), nil
	}
	if env.GTTs != nil {
		return parseSlice(env.GTTs), nil
	}
	return parseSlice(env.Data), nil
}

// ModifyOrder wraps `kite --json orders modify` (respecting the Dry-Run double lock).
func (c *Client) ModifyOrder(ctx context.Context, orderID string, price float64, qty int) (string, error) {
	args := c.BuildModifyOrderArgs(orderID, price, qty)
	out, err := c.run(ctx, args...)
	return string(out), err
}

// CancelOrder wraps `kite --json orders cancel` (respecting the Dry-Run double lock).
func (c *Client) CancelOrder(ctx context.Context, orderID string) (string, error) {
	args := c.BuildCancelOrderArgs(orderID)
	out, err := c.run(ctx, args...)
	return string(out), err
}

// PlaceGTTPreview executes `kite --json gtt place` (dry-run unless both safety gates are enabled).
func (c *Client) PlaceGTTPreview(ctx context.Context, intent models.OrderIntent, triggerPrice, lastPrice float64) (string, error) {
	args := c.BuildGTTPlaceArgs(intent, triggerPrice, lastPrice)
	out, err := c.run(ctx, args...)
	return string(out), err
}

// ParseGTTTriggerID extracts trigger_id from `kite --json gtt place` output when present.
func ParseGTTTriggerID(raw string) string {
	var env struct {
		TriggerID any `json:"trigger_id"`
		Data      struct {
			TriggerID any `json:"trigger_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return ""
	}
	id := env.TriggerID
	if id == nil {
		id = env.Data.TriggerID
	}
	switch v := id.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		if v > 0 {
			return strconv.FormatInt(int64(v), 10)
		}
	}
	return ""
}

// ModifyGTTPreview executes `kite --json gtt modify` (dry-run unless both safety gates are enabled).
func (c *Client) ModifyGTTPreview(ctx context.Context, triggerID, exchange, tradingsymbol, exitSide, product string, qty int, triggerPrice, lastPrice float64) (string, error) {
	args := c.BuildGTTModifyArgs(triggerID, exchange, tradingsymbol, exitSide, product, qty, triggerPrice, lastPrice)
	out, err := c.run(ctx, args...)
	return string(out), err
}

func (c *Client) ResolveSymbol(ctx context.Context, symbol string) (string, error) {
	out, err := c.run(ctx, "--json", "market", "resolve", symbol, "--limit", "5")
	return string(out), err
}

func (c *Client) ResolveMatches(ctx context.Context, symbol string, limit int) ([]InstrumentMatch, error) {
	if limit <= 0 {
		limit = 5
	}
	out, err := c.run(ctx, "--json", "market", "resolve", symbol, "--limit", strconv.Itoa(limit))
	if err != nil {
		return nil, err
	}
	var env struct {
		Matches []InstrumentMatch `json:"matches"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		return nil, err
	}
	return env.Matches, nil
}

func (c *Client) Logout(ctx context.Context) error {
	_, err := c.run(ctx, "--json", "auth", "logout")
	c.ClearSessionExpired()
	return err
}
