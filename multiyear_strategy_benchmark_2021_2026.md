# Multi-Year Strategy Benchmark, 2021-01-01 to 2026-12-23

## Verdict

**No mix convincingly beats parking ₹12.5L in a ~6.5%/yr Liquid ETF over 2021–2026; the playbook needs hedged wings or volatility filters before it is funded.**

- The most consistent mix is **B** (P1, NIFTY + BANKNIFTY): ₹2,37,776 realized, **3.2%/yr** against a 6.5% hurdle (₹4,87,500), 5/6 green, 4.3% max drawdown.
- The unmodified `Engine.Step()` on daily bars makes only **₹73,931 (1.0%/yr)** on Mix B, because it opens one new basket per bar (Section C).
- **One standalone run is above the hurdle: P3 index-only** (Section A), ₹5,27,464, 7.0%/yr, 5/6 green, 7.1% drawdown. I do not count it as convincing: it is only ₹39,964 above the hurdle over six years; 2025 alone is ₹2,82,089; peak margin of ₹14.80L exceeds the ₹12.5L capital (7 days over equity); it needs the unapplied replay fix (committed engine: ₹1,38,627, 1.8%/yr); and P3 does not reconcile with the earlier baseline (see Bridge).
- Mix G totals ₹7.38L (9.8%/yr), but 2026 alone is ₹8.07L, so 2021–2025 combined is negative. It also depends on a replay fix that is **not applied** to the repo.

## Read this first: two replay bugs found during this benchmark

Both affect **Bhavcopy daily-bar replay only**. Live option quotes carry no Open/High/Low (`internal/feed/live_dry.go:317-325`), so live falls back to the last price.

1. **Recovery legs are stopped out on their entry day.** `maybeTriggerPhoenixRecovery` (`engine.go:1699`) opens at today's close, then the exit pass tests the new stop against today's High.
2. **The P2 profit-lock stop is applied to the bar that set it.** `engine.go:1577-1597` raises the stop from today's close, then tests it against today's Open/Low. `backtester_v3.py:1022` applies it from the next bar.

Tables below use a **patched copy built with `go test -overlay`** (next-bar rule for both). Repository source is unchanged. The last column of each P&L table is the committed engine, `2b3d733`. P1 and P5 are identical in both. The patch is in the appendix and needs your approval.

## Rules and method

- One continuous stream, 1,474 Bhavcopy dates, no resets. ₹12,50,000 non-compounded, 1 base lot, `max_lots` 4, reserve 30%, delivery cutoffs on, ₹0.50/unit adverse slippage, standing GTT OHLC stops, Go `charges` package.
- P&L is realized, by exit date. Simple %/yr is total ÷ 6 ÷ ₹12.5L.
- A runner drives the real `Engine.Step()` for MTM, stops, exits and Phoenix, and places base entries itself so that priority order, symbol set and basket count can be chosen.
- **`max_entries_per_day` is set to 6 (not binding).** At the live default of 2, NIFTY and BANKNIFTY take both slots and "All 10" equals "Index". The 2/day results are in the sensitivity table.
- The daily kill switch is off in the main runs (see sensitivities).
- The engine reserves ₹0 margin for P2/P3 recovery shorts. The runner adds an estimated notional margin after each recovery opens.
- Peak memory was under 1 GB. No Python was used.

## Section A: standalone strategies under live rules (4 baskets)

| Run | 2021 | 2022 | 2023 | 2024 | 2025 | 2026 | 6-yr total | Simple %/yr | Green | Committed-engine total |
|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|
| P1 All | -98,558 | 44,424 | 88,517 | 32,092 | 58,700 | 91,137 | **2,16,312** | 2.9 | 5/6 | 2,16,312 |
| P1 Index | -17,736 | 42,717 | 26,122 | 33,889 | 72,484 | 80,301 | **2,37,776** | 3.2 | 5/6 | 2,37,776 |
| P1 Stocks | -83,663 | 41,950 | 61,024 | -6,289 | 54,252 | 64,596 | **1,31,871** | 1.8 | 4/6 | 1,31,871 |
| P2 All | -1,83,226 | 23,376 | -41,988 | -10,977 | -28,860 | 4,10,877 | **1,69,202** | 2.3 | 2/6 | -2,21,904 |
| P2 Index | -1,49,265 | 74,593 | -9,559 | -1,05,807 | 67,994 | 5,85,503 | **4,63,458** | 6.2 | 3/6 | -12,797 |
| P2 Stocks | -1,16,389 | -4,11,696 | -1,26,403 | -24,706 | -1,41,167 | 1,06,485 | **-7,13,876** | -9.5 | 1/6 | -9,20,490 |
| P3 All | -2,79,339 | 75,487 | 13,453 | 1,28,597 | 1,80,111 | -16,050 | **1,02,257** | 1.4 | 4/6 | -3,46,751 |
| P3 Index | -19,253 | 1,13,057 | 46,655 | 3,511 | 2,82,089 | 1,01,404 | **5,27,464** | 7 | 5/6 | 1,38,627 |
| P3 Stocks | -92,563 | -95,040 | 6,465 | -33,839 | 1,44,276 | -1,77,521 | **-2,48,222** | -3.3 | 2/6 | -10,35,273 |
| P4 All | 2,27,828 | 4,912 | 67,858 | 988 | -1,40,229 | 1,82,128 | **3,43,485** | 4.6 | 5/6 | -5,79,307 |
| P4 Index | 92,356 | 1,40,542 | 40,055 | 57,172 | -1,37,277 | 2,61,114 | **4,53,962** | 6.1 | 5/6 | 2,54,931 |
| P4 Stocks | 78,550 | 1,46,292 | 71,597 | 531 | -1,29,173 | 1,42,655 | **3,10,453** | 4.1 | 5/6 | -8,59,013 |
| P5 All | 13,145 | -11,675 | 64,457 | -14,595 | -1,11,537 | 35,582 | **-24,623** | -0.3 | 3/6 | -24,623 |
| P5 Index | 6,941 | 4,104 | 14,097 | -31,246 | -79,214 | 7,504 | **-77,814** | -1 | 4/6 | -77,814 |
| P5 Stocks | 6,204 | -11,391 | 44,540 | 16,651 | -64,192 | 56,010 | **47,822** | 0.6 | 4/6 | 47,822 |

| Run | Max DD ₹ | Max DD % | Worst single basket | Peak margin | Open unrealized at end | Skipped recoveries (cycle-days blocked) |
|---|--:|--:|--:|--:|--:|---|
| P1 All | 1,78,174 | 14.3 | -54,313 | 8,44,584 | 48,019 | none |
| P1 Index | 53,958 | 4.3 | -23,256 | 5,59,736 | 32,161 | none |
| P1 Stocks | 2,40,672 | 19.3 | -54,313 | 7,78,874 | 26,954 | none |
| P2 All | 3,94,737 | 31.6 | -40,772 | 12,98,914 | 6,952 | combined_open_lots 13, margin 24, max_concurrent_baskets 9, max_lots 409 |
| P2 Index | 3,11,099 | 24.9 | -40,772 | 12,00,907 | 6,952 | combined_open_lots 4, margin 3, max_lots 439 |
| P2 Stocks | 9,10,888 | 72.9 | -54,567 | 10,74,955 | 0 | combined_open_lots 17, delivery 70, liquidity 9, margin 42, max_concurrent_baskets 8, max_lots 281 |
| P3 All | 3,09,156 | 24.7 | -90,965 | 14,84,745 | 2,331 | combined_open_lots 22, delivery 24, liquidity 1, margin 3, max_concurrent_baskets 89 |
| P3 Index | 89,091 | 7.1 | -28,192 | 14,79,883 | 2,847 | none |
| P3 Stocks | 3,00,353 | 24 | -48,211 | 11,88,981 | 0 | combined_open_lots 20, delivery 67, margin 3, max_concurrent_baskets 96 |
| P4 All | 3,26,404 | 26.1 | -47,026 | 12,18,291 | 38,831 | combined_open_lots 12, delivery 23, margin 20, max_concurrent_baskets 90 |
| P4 Index | 1,85,696 | 14.9 | -42,445 | 12,21,930 | 0 | margin 1 |
| P4 Stocks | 2,63,698 | 21.1 | -56,216 | 12,43,710 | 15,785 | combined_open_lots 18, delivery 46, liquidity 2, margin 12, max_concurrent_baskets 123 |
| P5 All | 1,88,467 | 15.1 | -22,192 | 1,81,337 | 0 | none |
| P5 Index | 1,60,669 | 12.9 | -22,192 | 1,25,962 | 0 | none |
| P5 Stocks | 88,914 | 7.1 | -13,625 | 1,40,218 | 0 | none |

### P1 naked-short tail risk

| Universe | Worst one-day portfolio MTM drop | Date | Worst one-day loss on a single basket (close to close, includes the gap) | Basket |
|---|--:|---|--:|---|
| All | -62,186 | 2021-09-28 | -62,457 | P1-2021-09-21-177-BHARTIARTL on 2021-09-28 |
| Index | -27,551 | 2021-01-27 | -18,195 | P1-2021-01-18-12-NIFTY on 2021-01-27 |
| Stocks | -79,988 | 2021-09-28 | -62,457 | P1-2021-09-21-177-BHARTIARTL on 2021-09-28 |

These are daily-bar figures at 1 base lot. Intraday excursions are not visible, and a larger gap than any in this sample is possible.

## Section B: portfolio mixes

| Run | 2021 | 2022 | 2023 | 2024 | 2025 | 2026 | 6-yr total | Simple %/yr | Green | Committed-engine total |
|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|
| A: P1, all 10, 4 baskets | -98,558 | 44,424 | 88,517 | 32,092 | 58,700 | 91,137 | **2,16,312** | 2.9 | 5/6 | 2,16,312 |
| B: P1, index only, 2 baskets | -17,736 | 42,717 | 26,122 | 33,889 | 72,484 | 80,301 | **2,37,776** | 3.2 | 5/6 | 2,37,776 |
| C: P1+P2, index, 2 baskets | -1,15,273 | 75,714 | -3,859 | -99,994 | 29,766 | 6,09,904 | **4,96,258** | 6.6 | 3/6 | -54,222 |
| D: P1>P4>P3>P2, all, 4 | -2,09,113 | 20,381 | -29,895 | -58,176 | -89,746 | 4,17,436 | **50,886** | 0.7 | 2/6 | -1,24,794 |
| E: P1>P3>P2, all, 4 | -1,93,869 | 1,36,636 | -56,535 | -74,359 | 19,488 | 5,60,122 | **3,91,483** | 5.2 | 3/6 | -1,24,794 |
| F-All: P1+P2 no Phoenix, all, 4 | -4,63,955 | -2,20,128 | -53,540 | -1,64,005 | -2,60,429 | -12,790 | **-11,74,847** | -15.7 | 0/6 | -11,05,397 |
| F-Index: P1+P2 no Phoenix, index, 2 | -88,618 | 39,602 | 41,612 | -81,288 | -1,01,722 | 8,04,403 | **6,13,989** | 8.2 | 3/6 | 5,74,972 |
| G: Mix C, P2 max 2 rounds | -91,564 | 75,714 | -3,859 | -99,994 | 51,070 | 8,06,772 | **7,38,140** | 9.8 | 3/6 | 32,251 |
| H: Current Mix 1 (P2+P4+P3+P1+P5) | -1,69,787 | -29,755 | -77,521 | -1,05,596 | -1,48,652 | 1,62,969 | **-3,68,342** | -4.9 | 1/6 | -6,24,387 |

| Run | Max DD ₹ | Max DD % | Worst single basket | Peak margin | Open unrealized at end | Skipped recoveries (cycle-days blocked) |
|---|--:|--:|--:|--:|--:|---|
| A: P1, all 10, 4 baskets | 1,78,174 | 14.3 | -54,313 | 8,44,584 | 48,019 | none |
| B: P1, index only, 2 baskets | 53,958 | 4.3 | -23,256 | 5,59,736 | 32,161 | none |
| C: P1+P2, index, 2 baskets | 2,77,107 | 22.2 | -40,041 | 14,98,599 | 6,952 | combined_open_lots 7, max_concurrent_baskets 250, max_lots 186 |
| D: P1>P4>P3>P2, all, 4 | 4,30,849 | 34.5 | -40,772 | 12,13,681 | 6,952 | combined_open_lots 13, margin 20, max_concurrent_baskets 38, max_lots 385 |
| E: P1>P3>P2, all, 4 | 3,61,528 | 28.9 | -40,772 | 12,13,681 | 6,952 | combined_open_lots 14, margin 11, max_concurrent_baskets 43, max_lots 389 |
| F-All: P1+P2 no Phoenix, all, 4 | 13,04,650 | 104.4 | -54,567 | 4,95,553 | 0 | none |
| F-Index: P1+P2 no Phoenix, index, 2 | 3,04,616 | 24.4 | -36,211 | 5,58,792 | 16,622 | none |
| G: Mix C, P2 max 2 rounds | 2,53,397 | 20.3 | -40,041 | 14,98,599 | 6,952 | combined_open_lots 7, max_concurrent_baskets 244, max_lots 194 |
| H: Current Mix 1 (P2+P4+P3+P1+P5) | 6,08,413 | 48.7 | -40,772 | 10,91,884 | 0 | combined_open_lots 9, margin 31, max_concurrent_baskets 37, max_lots 377 |

- **Does Mix C's 2-basket limit stop recovery skipping? No.** It makes the basket cap the largest single block (250 cycle-days), followed by `max_lots` (186).
- **Mix G (2 recovery rounds)** beats Mix C by ₹2.42L, mostly from 2026 (+₹1.97L). The 2021 loss shrinks only from -₹1.15L to -₹92k.
- **Mix F** depends heavily on the daily entry limit: all-symbols is -₹11.75L at 6/day and +₹5.67L at 2/day.
- **Mix H vs the old method.** Old stacked-margin simulator (late 15:05 cutoff): 2021 -3,42,963; 2022 -67,496; 2023 +85,530; 2024 -1,32,852; 2025 -1,25,310; 2026 +9,98,005; total **+4,14,915**. Day-by-day margin on the engine: **-3,68,342** patched, **-6,24,387** committed. P1 gets 0 trades in both.

### `max_lots` 4 vs uncapped (50)

| Mix | Engine | Cap | Total | Green | Max DD | Peak margin | Recoveries opened | Days margin > equity |
|---|---|---|--:|--:|--:|--:|--:|--:|
| C | patched | 4 | 4,96,258 | 3/6 | 2,77,107 | 14,98,599 | 30 | 10 |
| C | patched | 50 | 8,15,917 | 4/6 | 3,11,045 | 21,88,630 | 119 | 66 |
| C | committed | 4 | -54,222 | 2/6 | 5,01,505 | 11,84,718 | 30 | 2 |
| C | committed | 50 | -10,36,852 | 2/6 | 11,75,674 | 11,62,992 | 79 | 220 |
| D | patched | 4 | 50,886 | 2/6 | 4,30,849 | 12,13,681 | 34 | 11 |
| D | patched | 50 | -8,139 | 3/6 | 5,33,649 | 19,81,544 | 177 | 293 |
| D | committed | 4 | -1,24,794 | 2/6 | 5,47,164 | 12,00,907 | 34 | 14 |
| D | committed | 50 | -12,46,665 | 0/6 | 12,69,874 | 13,01,456 | 49 | 112 |
| E | patched | 4 | 3,91,483 | 3/6 | 3,61,528 | 12,13,681 | 36 | 4 |
| E | patched | 50 | -8,139 | 3/6 | 5,33,649 | 19,81,544 | 177 | 293 |
| E | committed | 4 | -1,24,794 | 2/6 | 5,47,164 | 12,00,907 | 34 | 14 |
| E | committed | 50 | -12,46,665 | 0/6 | 12,69,874 | 13,01,456 | 49 | 112 |
| G | patched | 4 | 7,38,140 | 3/6 | 2,53,397 | 14,98,599 | 28 | 10 |
| G | patched | 50 | 9,20,374 | 4/6 | 3,97,546 | 20,90,618 | 112 | 50 |
| G | committed | 4 | 32,251 | 2/6 | 4,09,997 | 12,87,298 | 26 | 1 |
| G | committed | 50 | -6,76,703 | 2/6 | 9,72,541 | 13,04,804 | 71 | 131 |
| H | patched | 4 | -3,68,342 | 1/6 | 6,08,413 | 10,91,884 | 32 | 15 |
| H | patched | 50 | 1,65,675 | 3/6 | 5,06,362 | 19,37,827 | 194 | 229 |
| H | committed | 4 | -6,24,387 | 1/6 | 6,63,362 | 12,00,907 | 29 | 18 |
| H | committed | 50 | -12,42,085 | 0/6 | 12,65,293 | 13,01,456 | 43 | 87 |

Uncapped runs need up to ~₹22L of margin on ₹12.5L of capital, so they are not fundable as configured.

### Recovery backlog still open at 2026-12-23

The loss shown is the cycle's cumulative loss that recovery never won back. It is **already included** in the totals above.

| Mix | Engine | Cap | WAITING_NEXT_DTE | Unrecovered ₹ | EXHAUSTED | Exhausted ₹ | RECOVERY_OPEN |
|---|---|---|--:|--:|--:|--:|--:|
| C | patched | 4 | 59 | 10,32,294 | 1 | 25,795 | 0 |
| C | patched | 50 | 33 | 4,82,405 | 11 | 4,46,283 | 1 |
| C | committed | 4 | 56 | 11,83,303 | 1 | 82,276 | 0 |
| C | committed | 50 | 0 | 0 | 20 | 13,55,811 | 0 |
| D | patched | 4 | 104 | 14,98,209 | 0 | 0 | 0 |
| D | patched | 50 | 31 | 5,23,662 | 26 | 11,77,560 | 1 |
| D | committed | 4 | 94 | 16,61,591 | 0 | 0 | 0 |
| D | committed | 50 | 7 | 1,74,183 | 12 | 12,38,802 | 0 |
| E | patched | 4 | 107 | 15,91,691 | 0 | 0 | 0 |
| E | patched | 50 | 31 | 5,23,662 | 26 | 11,77,560 | 1 |
| E | committed | 4 | 94 | 16,61,591 | 0 | 0 | 0 |
| E | committed | 50 | 7 | 1,74,183 | 12 | 12,38,802 | 0 |
| G | patched | 4 | 58 | 9,98,600 | 1 | 3,832 | 0 |
| G | patched | 50 | 1 | 12,888 | 39 | 9,10,009 | 1 |
| G | committed | 4 | 57 | 11,85,975 | 1 | 4,237 | 0 |
| G | committed | 50 | 0 | 0 | 34 | 13,09,956 | 0 |
| H | patched | 4 | 136 | 15,62,665 | 0 | 0 | 0 |
| H | patched | 50 | 38 | 6,07,236 | 23 | 8,64,328 | 2 |
| H | committed | 4 | 133 | 17,78,099 | 0 | 0 | 0 |
| H | committed | 50 | 10 | 2,86,187 | 11 | 11,59,686 | 0 |

Skip and margin events other than recovery skips, patched engine, main runs:

| Mix | `phoenix_margin` / `phoenix_max_cycle_loss_inr` entry skips | margin entry skips | exits blocked by duplicate tag |
|---|--:|--:|--:|
| A | 0 / 0 | 8 | 3 |
| B | 0 / 0 | 0 | 2 |
| C | 17 / 0 | 8 | 3 |
| D | 1201 / 0 | 353 | 5 |
| E | 826 / 0 | 329 | 6 |
| F-All | 0 / 0 | 247 | 8 |
| F-Index | 0 / 0 | 0 | 3 |
| G | 17 / 0 | 10 | 3 |
| H | 1003 / 0 | 315 | 10 |

### Sensitivities (patched engine, total ₹ and green years)

| Mix | Main (6 entries/day) | 2 entries/day (live default) | Cooldown 0 | ₹45k daily kill switch on |
|---|--:|--:|--:|--:|
| A | 2,16,312 (5/6) | 2,32,995 (5/6) | 2,19,945 (5/6) | 1,41,785 (5/6) |
| B | 2,37,776 (5/6) | 2,37,776 (5/6) | 2,40,604 (5/6) | 2,37,776 (5/6) |
| C | 4,96,258 (3/6) | 4,96,258 (3/6) | 5,11,450 (4/6) | 4,96,258 (3/6) |
| D | 50,886 (2/6) | 4,32,105 (3/6) | 71,341 (2/6) | 50,886 (2/6) |
| E | 3,91,483 (3/6) | 4,34,686 (3/6) | 1,66,026 (3/6) | 3,91,483 (3/6) |
| F-All | -11,74,847 (0/6) | 5,66,832 (3/6) | -11,62,105 (0/6) | -11,74,847 (0/6) |
| F-Index | 6,13,989 (3/6) | 6,13,989 (3/6) | 6,11,995 (3/6) | 6,13,989 (3/6) |
| G | 7,38,140 (3/6) | 7,38,140 (3/6) | 7,50,523 (4/6) | 7,38,140 (3/6) |
| H | -3,68,342 (1/6) | -3,54,931 (2/6) | -18,515 (3/6) | -3,68,342 (1/6) |

## Section C: verdict and `Engine.Step()` check

### Ranking by consistency

1. **Mix B** (P1, index only): 5/6 green, max DD ₹54k (4.3%), worst basket -₹23k, 3.2%/yr.
2. **Mix A** (P1, all 10): 5/6 green, max DD ₹1.78L (14.2%), worst basket -₹54k, 2.9%/yr.

Both are below the 6.5% hurdle. In the main runs, the mixes with larger totals are green in only 3 of 6 years or fewer and lose money over 2021–2025. The ranking covers the Section B mixes; for standalone P3 index-only see the verdict.

### Unmodified `Engine.Step()` on Mix B (committed code, no overlay)

| Run | 2021 | 2022 | 2023 | 2024 | 2025 | 2026 | Total | Trades |
|---|--:|--:|--:|--:|--:|--:|--:|--:|
| Benchmark runner | -17,736 | 42,717 | 26,122 | 33,889 | 72,484 | 80,301 | 237776.07 | 282 |
| Runner, 1 entry/day | -21,938 | 24,229 | 102 | 32,130 | 16,961 | 19,620 | 71103.92 | 163 |
| Runner, 1 entry/day via engine scanner | -21,938 | 24,229 | 102 | 32,130 | 16,961 | 19,620 | 71103.92 | 163 |
| Engine.Step() end to end | -21,938 | 24,229 | 102 | 34,958 | 16,961 | 19,620 | 73931.37 | 167 |

**Reconciliation to the rupee** (runner ₹2,37,776.07 vs `Engine.Step()` ₹73,931.37):

| Step | Trades | ₹ |
|---|--:|--:|
| Benchmark runner | 282 | 2,37,776.07 |
| One new basket per day: NIFTY and BANKNIFTY often signal on the same bar and `Step()` takes one | -119 | -1,66,672.15 |
| Choose entries with the engine scanner instead of list order | 0 | 0.00 |
| `Step()` checks re-entry cooldown (`engine.go:1761`) before that step's exits, so a same-bar exit does not block a new entry; the runner does block it | +4 | +2,827.45 |
| `Engine.Step()` | 167 | 73,931.37 |

- All 163 shared trades match exactly. The 4 extra trades are NIFTY straddle legs entered 2024-08-20 and 2024-10-22, the days a BANKNIFTY leg stopped out. Re-running the runner with cooldown 0 gives exactly ₹73,931.37 and 167 trades.
- **Ghost Black-Scholes trades: 0.**
- **GTT stop fills: 81 of 81 at `max(Open, SL) + ₹0.50`** for these short legs.
- Live mode polls several times a day, so it could open the second index later the same day. Daily bars cannot show that, so the live result should lie nearer the runner than `Step()`, but this is **not verified**.

## Bridge to the earlier standalone baseline

The earlier figures came from a scratch simulator (`cmd/_bench_tmp`), not from `Engine.Step()`. "Old rules" means unlimited capital and baskets, no cutoffs, zero slippage.

| Strategy | Old simulator | Engine, old rules, committed | Engine, old rules, patched | Patched + same-close recovery | Patched, unlimited capital, live cutoffs and slippage | Patched, live rules, ₹12.5L |
|---|--:|--:|--:|--:|--:|--:|
| P1 | 14,18,350 | 13,69,262 | 13,69,262 | 13,69,262 | 6,56,170 | 2,16,312 |
| P2 | 45,96,533 | -51,29,749 | 41,80,917 | 55,21,307 | 3,91,174 | 1,69,202 |
| P3 | 31,46,381 | -15,82,096 | 5,57,272 | 16,13,988 | -5,47,478 | 1,02,257 |
| P4 | 27,42,823 | -2,22,568 | 24,34,642 | 21,93,987 | 7,42,606 | 3,43,485 |
| P5 | -20,194 | 50,685 | 50,685 | 50,685 | -31,899 | -24,623 |

- P1, P2 and P4 under old rules land within about 3–11% of the old simulator once patched.
- **P3 does not reconcile.** The engine enters recovery one bar after the stop; the old simulator and Python enter at the same close. Allowing that moves P3 from ₹5.57L to ₹16.14L, still far from ₹31.46L. The remainder is unexplained, so do not rely on the old P3 figure. The same-close runs also report implausible peak margins and are indicative only.
- Delivery cutoffs, slippage and the ₹12.5L limit remove most of the old edge.

## Other engine findings (not fixed)

- Only the oldest ready Phoenix cycle is tried per step. If it keeps being refused, newer ready cycles wait behind it.
- Cycle and group IDs do not include the underlying.
- Exit and entry order tags do not include the symbol, so same-day collisions can **block exits** (counts above). This code path is shared with live.
- P2/P3 recovery shorts reserve ₹0 margin, and their pre-trade margin check uses premium only.
- A two-leg recovery can half-fill with no rollback.
- Exit orders count towards `MaxDailyOrders`.
- Same-step re-entry after an exit skips the cooldown (reconciliation above).
- The live-rules sections of `parity_gap_report.md` predate the 15:15 cutoff change and are stale.

## Limits of this benchmark

- Daily bars: entries fill at the close with synthetic depth, and intraday order of High and Low is unknown.
- 2021-03-30 is a weekday with no Bhavcopy and is not in the holiday table.
- `charges.EstimateOptionCharges` lacks the expired-worthless brokerage waiver (negligible).
- The harness is `internal/engine/multiyear_benchmark_test.go` (build tag `benchmark`, untracked).

## Appendix: proposed replay fix (not applied)

```diff
--- a/internal/strategy/strategy.go
+++ b/internal/strategy/strategy.go
@@ -229,6 +229,9 @@
 		}
 
 		stopExit := func() bool {
+			if ctx.Snapshot.Source == "bhavcopy" && !leg.OpenedAt.IsZero() && clock.TradingDateIST(leg.OpenedAt) == clock.TradingDateIST(ctx.Now) {
+				return false
+			}
 			if ctx.SuppressLegSL || leg.StopLossPrice <= 0 {
 				return false
 			}
--- a/internal/engine/engine.go
+++ b/internal/engine/engine.go
@@ -1584,7 +1584,7 @@
 				entryBasePts := initDebit / float64(leg.Quantity)
 				otherLegExitPts := (entryBasePts - leg.EntryPrice) + (grpReal / float64(leg.Quantity))
 				lockPrice := strategy.ComputeP2MFELockPrice(entryBasePts, otherLegExitPts)
-				if lockPrice > leg.StopLossPrice {
+				if lockPrice > leg.StopLossPrice && snap.Source != "bhavcopy" {
 					leg.StopLossPrice = lockPrice
 					leg.GTTTriggerPrice = lockPrice
 					if leg.Product == models.ProductNRML {
@@ -1845,6 +1845,10 @@
 		}
 	}
 
+	if snap.Source == "bhavcopy" {
+		e.applyP2LockNextBar()
+	}
+
 	// 6. Entry Selection:
 	//    Path A: AUTO + ScannerEnabled -> run 2-stage scanner on cadence & iterate #1 -> #2 -> #3 fallback!
 	//    Path B: SINGLE SYMBOL (or MANUAL override) -> evaluate active strategy directly.
--- /dev/null
+++ b/internal/engine/replay_nextbar.go
@@ -0,0 +1,44 @@
+package engine
+
+import (
+	"fmt"
+
+	"kite-edge/internal/models"
+	"kite-edge/internal/strategy"
+)
+
+// applyP2LockNextBar raises the P2 profit-lock stop after the day's stop checks, so it applies from the next daily bar.
+func (e *Engine) applyP2LockNextBar() {
+	e.mu.Lock()
+	defer e.mu.Unlock()
+	sess := e.sessLocked()
+	count := map[string]int{}
+	unreal := map[string]float64{}
+	for _, l := range sess.openLegs {
+		if l.Status == "OPEN" {
+			count[l.GroupID]++
+			unreal[l.GroupID] += l.UnrealizedPnL
+		}
+	}
+	for i := range sess.openLegs {
+		leg := &sess.openLegs[i]
+		debit := leg.GroupInitialDebit
+		if leg.Status != "OPEN" || leg.Strategy != models.StrategyP2 || leg.PhoenixRound != 0 || debit <= 0 || leg.Quantity <= 0 {
+			continue
+		}
+		realized := sess.groupRealizedPnL[leg.GroupID]
+		if realized+unreal[leg.GroupID] >= debit*0.45 {
+			leg.MFEActivated = true
+		}
+		if !leg.MFEActivated || count[leg.GroupID] != 1 {
+			continue
+		}
+		base := debit / float64(leg.Quantity)
+		lock := strategy.ComputeP2MFELockPrice(base, (base-leg.EntryPrice)+realized/float64(leg.Quantity))
+		if lock > leg.StopLossPrice {
+			leg.StopLossPrice, leg.GTTTriggerPrice = lock, lock
+			_ = e.store.UpsertPosition(*leg)
+			e.emitEventLocked("INFO", "ENGINE", fmt.Sprintf("P2 MFE Lock raised %s SL to %.2f from next bar", leg.Tradingsymbol, lock), "")
+		}
+	}
+}
```
