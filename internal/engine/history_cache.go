package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kite-edge/internal/clock"
	"kite-edge/internal/feed"
	"kite-edge/internal/instruments"
	"kite-edge/internal/models"
)

type dateChunk struct {
	from string
	to   string
}

// splitDateChunks divides [fromDate, toDate] into inclusive calendar-day chunks <= maxDays
// so 1-minute historical requests stay safely under Zerodha's 60-day per-request cap.
func splitDateChunks(fromDate, toDate string, maxDays int) []dateChunk {
	if maxDays <= 0 {
		maxDays = 55
	}
	start, err1 := time.ParseInLocation("2006-01-02", fromDate, clock.IST)
	end, err2 := time.ParseInLocation("2006-01-02", toDate, clock.IST)
	if err1 != nil || err2 != nil || end.Before(start) {
		return []dateChunk{{from: fromDate, to: toDate}}
	}
	chunks := make([]dateChunk, 0)
	curr := start
	for !curr.After(end) {
		cEnd := curr.AddDate(0, 0, maxDays-1)
		if cEnd.After(end) {
			cEnd = end
		}
		chunks = append(chunks, dateChunk{
			from: curr.Format("2006-01-02"),
			to:   cEnd.Format("2006-01-02"),
		})
		curr = cEnd.AddDate(0, 0, 1)
	}
	return chunks
}

// tryLoadSupersetCache scans data/candles_cache/ for any cached file covering [fromDate, toDate]
// and slices it locally with ZERO API calls.
func tryLoadSupersetCache(cacheDir, symbol, fromDate, toDate string) ([]models.Candle, string, bool) {
	prefix := strings.ReplaceAll(strings.ToUpper(symbol), " ", "") + "_"
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return nil, "", false
	}
	type cand struct {
		name string
		from string
		to   string
	}
	matches := make([]cand, 0)
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		trim := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json")
		parts := strings.Split(trim, "_")
		if len(parts) != 2 {
			continue
		}
		cFrom, cTo := parts[0], parts[1]
		if cFrom <= fromDate && cTo >= toDate {
			matches = append(matches, cand{name: name, from: cFrom, to: cTo})
		}
	}
	// Prefer exact match first, then smallest superset file.
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].from == fromDate && matches[i].to == toDate {
			return true
		}
		if matches[j].from == fromDate && matches[j].to == toDate {
			return false
		}
		return matches[i].name < matches[j].name
	})

	for _, m := range matches {
		path := filepath.Join(cacheDir, m.name)
		all, err := feed.LoadCandlesFile(path)
		if err != nil || len(all) == 0 {
			continue
		}
		sliced := make([]models.Candle, 0, len(all))
		for _, c := range all {
			d := clock.TradingDateIST(c.Timestamp)
			if d >= fromDate && d <= toDate {
				sliced = append(sliced, c)
			}
		}
		if len(sliced) >= 10 {
			return sliced, m.name, true
		}
	}
	return nil, "", false
}

func (e *Engine) loadHistoricalRange(ctx context.Context, underlying, fromDate, toDate string) ([]models.Candle, string, string) {
	info := instruments.Lookup(underlying)

	// Step 1 & 2: Exact cache OR local slice from any wider superset cache file (0 API calls!).
	if sliced, fileName, ok := tryLoadSupersetCache(e.paths.CandlesDir, info.Symbol, fromDate, toDate); ok {
		return sliced, "KITE_HISTORICAL", fmt.Sprintf("Loaded %d real cached %s 1-min candles from %s (0 API calls, %s → %s).", len(sliced), info.Symbol, fileName, fromDate, toDate)
	}

	idxToken := info.InstrumentToken
	if idxToken == "" && e.kiteClient.BinaryExists() {
		if matches, err := e.kiteClient.ResolveMatches(ctx, info.SpotInstrument, 1); err == nil && len(matches) > 0 && matches[0].InstrumentToken > 0 {
			idxToken = fmt.Sprintf("%d", matches[0].InstrumentToken)
		}
	}

	var fetchErr string
	if e.kiteClient.BinaryExists() && idxToken != "" {
		if _, tok := e.kiteClient.ReadLocalConfigInfo(); tok {
			chunks := splitDateChunks(fromDate, toDate, 55)
			mergedIdx := make([]models.Candle, 0)
			vixMap := make(map[string]float64)
			seenTS := make(map[int64]bool)

			for ci, ch := range chunks {
				if ci > 0 {
					// Polite pause to stay well under Zerodha's 3 req/s historical rate limit.
					select {
					case <-ctx.Done():
						break
					case <-time.After(350 * time.Millisecond):
					}
				}
				cFrom := ch.from + " 09:15:00"
				cTo := ch.to + " 15:30:00"
				bars, err := e.kiteClient.HistoricalCandles(ctx, idxToken, "minute", cFrom, cTo)
				if err != nil {
					fetchErr = err.Error()
					continue
				}
				for _, b := range bars {
					key := b.Timestamp.Unix()
					if !seenTS[key] {
						seenTS[key] = true
						mergedIdx = append(mergedIdx, b)
					}
				}
				if vixBars, verr := e.kiteClient.HistoricalCandles(ctx, "264969", "minute", cFrom, cTo); verr == nil {
					for _, vb := range vixBars {
						vixMap[vb.Timestamp.UTC().Format("2006-01-02T15:04")] = vb.Close
					}
				}
			}

			if len(mergedIdx) >= 10 {
				sort.Slice(mergedIdx, func(i, j int) bool {
					return mergedIdx[i].Timestamp.Before(mergedIdx[j].Timestamp)
				})
				lastVIX := 13.8
				for _, v := range vixMap {
					lastVIX = v
					break
				}
				// Seed lastVIX from earliest matching candle if present.
				for _, b := range mergedIdx {
					k := b.Timestamp.UTC().Format("2006-01-02T15:04")
					if v, ok := vixMap[k]; ok && v > 0 {
						lastVIX = v
						break
					}
				}
				for i := range mergedIdx {
					k := mergedIdx[i].Timestamp.UTC().Format("2006-01-02T15:04")
					if v, ok := vixMap[k]; ok && v > 0 {
						lastVIX = v
					}
					mergedIdx[i].VIX = lastVIX
				}

				cacheFile := filepath.Join(e.paths.CandlesDir, fmt.Sprintf("%s_%s_%s.json", strings.ReplaceAll(info.Symbol, " ", ""), fromDate, toDate))
				if raw, merr := json.Marshal(mergedIdx); merr == nil {
					_ = os.WriteFile(cacheFile, raw, 0o644)
				}
				return mergedIdx, "KITE_HISTORICAL", fmt.Sprintf("REAL Zerodha historical 1-min %s + VIX candles (%d bars across %d chunk(s), cached locally for %s → %s).", info.Symbol, len(mergedIdx), len(chunks), fromDate, toDate)
			}
			if fetchErr == "" {
				fetchErr = fmt.Sprintf("Kite returned %d candles (holiday/weekend/future date?)", len(mergedIdx))
			}
		} else {
			fetchErr = "Kite session not logged in"
		}
	} else {
		fetchErr = "kite CLI binary or instrument token not available"
	}

	sample := feed.BuildSampleRangeCandles(fromDate, toDate, info.FallbackSpot, 13.4)
	note := fmt.Sprintf("SYNTHETIC FALLBACK (%s, not real Kite prices): %s.", info.Symbol, fetchErr)
	return sample, "SYNTHETIC_SAMPLE", note
}

// discoverCachedSymbols returns every known catalog symbol that has a superset cache file covering [fromDate, toDate].
func discoverCachedSymbols(cacheDir, fromDate, toDate string) []string {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	out := make([]string, 0)
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		parts := strings.Split(strings.TrimSuffix(ent.Name(), ".json"), "_")
		if len(parts) != 3 {
			continue
		}
		sym, cFrom, cTo := strings.ToUpper(parts[0]), parts[1], parts[2]
		if cFrom <= fromDate && cTo >= toDate && !seen[sym] {
			seen[sym] = true
			out = append(out, sym)
		}
	}
	sort.Strings(out)
	return out
}

// loadUniverseHistorical loads candles for universe replay:
//   - Discovers cached symbols covering [fromDate, toDate] + DefaultUniverseReplayBasket (or explicit requested symbols).
//   - Reuses local cache (0 API calls) or fetches missing symbols in paced 55-day chunks when logged into Kite.
//   - Falls back deterministically per symbol to BuildSampleRangeCandlesForSymbol if offline.
func (e *Engine) loadUniverseHistorical(ctx context.Context, requested []string, fromDate, toDate string) []feed.UniverseSymbolSeries {
	symSet := make(map[string]bool)
	order := make([]string, 0, len(feed.DefaultUniverseReplayBasket))
	add := func(raw string) {
		info := instruments.Lookup(raw)
		if info.Symbol != "" && !symSet[info.Symbol] {
			symSet[info.Symbol] = true
			order = append(order, info.Symbol)
		}
	}
	if len(requested) > 0 {
		for _, r := range requested {
			if strings.TrimSpace(r) != "" {
				add(r)
			}
		}
	} else {
		for _, s := range discoverCachedSymbols(e.paths.CandlesDir, fromDate, toDate) {
			add(s)
		}
		for _, s := range feed.DefaultUniverseReplayBasket {
			add(s)
		}
	}
	if len(order) == 0 {
		for _, s := range feed.DefaultUniverseReplayBasket {
			add(s)
		}
	}

	out := make([]feed.UniverseSymbolSeries, 0, len(order))
	for _, sym := range order {
		info := instruments.Lookup(sym)
		if sliced, _, ok := tryLoadSupersetCache(e.paths.CandlesDir, info.Symbol, fromDate, toDate); ok {
			out = append(out, feed.UniverseSymbolSeries{Symbol: info.Symbol, Candles: sliced, Source: "KITE_HISTORICAL"})
			continue
		}
		fetched, q, _ := e.loadHistoricalRange(ctx, info.Symbol, fromDate, toDate)
		if q == "KITE_HISTORICAL" && len(fetched) >= 10 {
			out = append(out, feed.UniverseSymbolSeries{Symbol: info.Symbol, Candles: fetched, Source: "KITE_HISTORICAL"})
		} else {
			sample := feed.BuildSampleRangeCandlesForSymbol(info.Symbol, fromDate, toDate, info.FallbackSpot, 13.4)
			out = append(out, feed.UniverseSymbolSeries{Symbol: info.Symbol, Candles: sample, Source: "SYNTHETIC_SAMPLE"})
		}
	}
	return out
}
