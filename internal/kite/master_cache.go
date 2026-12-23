package kite

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type dailyMasterState struct {
	mu          sync.RWMutex
	date        string
	fileLoaded  bool
	bySymbol    map[string][]InstrumentMatch
	allByLookup map[string]InstrumentMatch // key: "NAME|EXPIRY|STRIKE|TYPE"
}

var (
	clientMastersMu sync.Mutex
	clientMasters   = make(map[*Client]*dailyMasterState)
)

func (c *Client) masterState() *dailyMasterState {
	clientMastersMu.Lock()
	defer clientMastersMu.Unlock()
	ms, ok := clientMasters[c]
	if !ok {
		ms = &dailyMasterState{
			bySymbol:    make(map[string][]InstrumentMatch),
			allByLookup: make(map[string]InstrumentMatch),
		}
		clientMasters[c] = ms
	}
	return ms
}

func masterKey(name, expiry string, strike int, optType string) string {
	return strings.ToUpper(name) + "|" + expiry + "|" + stringInt(strike) + "|" + strings.ToUpper(optType)
}

func stringInt(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// GetNFOInstrumentsForDay returns cached NFO option contracts for underlying on trading day `today`.
// Reads `<data_dir>/kite_cache/kite/instruments.json` once per day if present, otherwise calls
// `kite market search <underlying> --exchange NFO --limit 0` once per day per underlying.
func (c *Client) GetNFOInstrumentsForDay(ctx context.Context, today, underlying string) []InstrumentMatch {
	u := strings.ToUpper(strings.TrimSpace(underlying))
	ms := c.masterState()

	ms.mu.Lock()
	if ms.date != today {
		ms.date = today
		ms.fileLoaded = false
		ms.bySymbol = make(map[string][]InstrumentMatch)
		ms.allByLookup = make(map[string]InstrumentMatch)
	}
	if !ms.fileLoaded {
		ms.fileLoaded = true
		c.loadLocalInstrumentsJSONLocked(ms)
	}
	if cached, ok := ms.bySymbol[u]; ok {
		out := append([]InstrumentMatch(nil), cached...)
		ms.mu.Unlock()
		return out
	}
	ms.mu.Unlock()

	if !c.BinaryExists() {
		return nil
	}
	matches, err := c.SearchInstruments(ctx, u, "NFO", 0)
	if err != nil || len(matches) == 0 {
		return nil
	}
	filtered := make([]InstrumentMatch, 0, len(matches))
	ms.mu.Lock()
	for _, m := range matches {
		if strings.ToUpper(m.Name) != u || (m.InstrumentType != "CE" && m.InstrumentType != "PE") {
			continue
		}
		filtered = append(filtered, m)
		ms.allByLookup[masterKey(u, m.Expiry, int(math.Round(m.Strike)), m.InstrumentType)] = m
	}
	ms.bySymbol[u] = filtered
	ms.mu.Unlock()
	return append([]InstrumentMatch(nil), filtered...)
}

func (c *Client) loadLocalInstrumentsJSONLocked(ms *dailyMasterState) {
	dataDir := filepath.Dir(c.configPath)
	candidates := []string{
		filepath.Join(dataDir, "kite_cache", "kite", "instruments.json"),
		filepath.Join(dataDir, "instruments.json"),
	}
	for _, path := range candidates {
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) == 0 {
			continue
		}
		var list []InstrumentMatch
		if err := json.Unmarshal(raw, &list); err != nil {
			var env struct {
				Matches     []InstrumentMatch `json:"matches"`
				Instruments []InstrumentMatch `json:"instruments"`
			}
			if jerr := json.Unmarshal(raw, &env); jerr != nil {
				continue
			}
			if len(env.Matches) > 0 {
				list = env.Matches
			} else {
				list = env.Instruments
			}
		}
		for _, m := range list {
			if m.Exchange != "NFO" && m.Exchange != "" {
				continue
			}
			if m.InstrumentType != "CE" && m.InstrumentType != "PE" {
				continue
			}
			u := strings.ToUpper(strings.TrimSpace(m.Name))
			if u == "" {
				continue
			}
			ms.bySymbol[u] = append(ms.bySymbol[u], m)
			ms.allByLookup[masterKey(u, m.Expiry, int(math.Round(m.Strike)), m.InstrumentType)] = m
		}
		if len(ms.allByLookup) > 0 {
			return
		}
	}
}

// ResolveOptionSymbol looks up the exact official Zerodha NFO tradingsymbol and lot size
// from the shared daily cache. Returns found=false when offline or missing so caller falls back.
func (c *Client) ResolveOptionSymbol(ctx context.Context, today, underlying, expiry string, strike int, optType string) (tradingsymbol string, lotSize int, found bool) {
	u := strings.ToUpper(strings.TrimSpace(underlying))
	ot := strings.ToUpper(strings.TrimSpace(optType))
	ms := c.masterState()

	ms.mu.RLock()
	if ms.date == today {
		if m, ok := ms.allByLookup[masterKey(u, expiry, strike, ot)]; ok && m.Tradingsymbol != "" {
			ms.mu.RUnlock()
			return m.Tradingsymbol, m.LotSize, true
		}
	}
	ms.mu.RUnlock()

	_ = c.GetNFOInstrumentsForDay(ctx, today, u)

	ms.mu.RLock()
	defer ms.mu.RUnlock()
	if m, ok := ms.allByLookup[masterKey(u, expiry, strike, ot)]; ok && m.Tradingsymbol != "" {
		return m.Tradingsymbol, m.LotSize, true
	}
	return "", 0, false
}
