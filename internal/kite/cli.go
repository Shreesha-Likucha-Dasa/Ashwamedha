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
	"time"

	"kite-edge/internal/models"
)

// Client wraps the official statically linked Zerodha `kite` CLI binary via subprocess.
// Hard Safety Lock: `--confirm` is NEVER appended unless unsafeLiveFlag AND allowLive() are BOTH true.
type Client struct {
	binaryPath     string
	configPath     string
	proxyURL       string
	unsafeLiveFlag bool
	allowLiveFn    func() bool
}

func (c *Client) SetProxyURL(proxyURL string) {
	c.proxyURL = strings.TrimSpace(proxyURL)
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
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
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
		tag := intent.Tag
		if len(tag) > 20 {
			tag = tag[:20]
		}
		args = append(args, "--tag", tag)
	}
	if c.EffectiveDryRun() {
		args = append(args, "--dry-run")
	} else {
		args = append(args, "--confirm")
	}
	return args
}

// BuildGTTPlaceArgs builds the `kite gtt place` invocation for NRML server-side protection previews.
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
	ordersJSON, _ := json.Marshal([]map[string]any{{
		"exchange":         intent.Exchange,
		"tradingsymbol":    intent.Tradingsymbol,
		"transaction_type": exitSide,
		"quantity":         intent.Quantity,
		"order_type":       "LIMIT",
		"product":          string(intent.Product),
		"price":            triggerPrice,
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
	if c.proxyURL != "" {
		env = append(env,
			"HTTPS_PROXY="+c.proxyURL,
			"https_proxy="+c.proxyURL,
			"HTTP_PROXY="+c.proxyURL,
			"http_proxy="+c.proxyURL,
			"ALL_PROXY="+c.proxyURL,
			"all_proxy="+c.proxyURL,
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
		return stdout.Bytes(), fmt.Errorf("kite %s: %s", strings.Join(args[:min(3, len(args))], " "), msg)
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
			st.StatusMessage = "Doctor reported issue — refresh token"
			return st
		}
		st.Connected = true
		st.StatusMessage = "Connected and verified"
		return st
	}
	st.Connected = tokPresent
	st.StatusMessage = "Token present locally (click Doctor to verify live)"
	return st
}

func (c *Client) Doctor(ctx context.Context) (map[string]any, string, error) {
	out, err := c.run(ctx, "--json", "doctor")
	raw := string(out)
	var parsed map[string]any
	_ = json.Unmarshal(out, &parsed)
	return parsed, raw, err
}

func (c *Client) MarketQuote(ctx context.Context, instruments ...string) (map[string]models.Quote, error) {
	if len(instruments) == 0 {
		return map[string]models.Quote{}, nil
	}
	args := append([]string{"--json", "market", "quote"}, instruments...)
	out, err := c.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	return parseMarketQuotes(out, instruments)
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
			LastPrice  float64 `json:"last_price"`
			Volume     int64   `json:"volume"`
			OI         int64   `json:"oi"`
			OHLC       struct {
				Open  float64 `json:"open"`
				High  float64 `json:"high"`
				Low   float64 `json:"low"`
				Close float64 `json:"close"`
			} `json:"ohlc"`
			Depth struct {
				Buy  []struct{ Price float64 `json:"price"` } `json:"buy"`
				Sell []struct{ Price float64 `json:"price"` } `json:"sell"`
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
			TransactionTax     float64 `json:"transaction_tax"`
			ExchangeTurnover   float64 `json:"exchange_turnover_charge"`
			SEBITurnover       float64 `json:"sebi_turnover_charge"`
			StampDuty          float64 `json:"stamp_duty"`
			Brokerage          float64 `json:"brokerage"`
			GST                struct{ Total float64 `json:"total"` } `json:"gst"`
			Total              float64 `json:"total"`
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
		limit = 0 // 0 means "return all matches" in kite-cli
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
		"2006-01-02T15:04:05-0700", // Official kite-cli format: 2026-12-22T09:15:00+0530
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

// PlaceOrder executes `kite --json orders place` (dry-run preview unless both safety gates are enabled).
func (c *Client) PlaceOrder(ctx context.Context, intent models.OrderIntent) (preview string, dryRun bool, err error) {
	dryRun = c.EffectiveDryRun()
	args := c.BuildPlaceOrderArgs(intent)
	out, err := c.run(ctx, args...)
	return string(out), dryRun, err
}

// PlaceGTTPreview executes `kite --json gtt place` (dry-run unless both safety gates are enabled).
func (c *Client) PlaceGTTPreview(ctx context.Context, intent models.OrderIntent, triggerPrice, lastPrice float64) (string, error) {
	args := c.BuildGTTPlaceArgs(intent, triggerPrice, lastPrice)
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
	return err
}
