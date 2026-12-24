# Index-only v3 benchmark, 2021-01-01 to 2026-12-23

## Conclusion

**Wings, P1+P4 and the VIX gate did not produce a tradeable, repeatable edge over a ~6.5%/yr Liquid ETF at both slippages: wings removed most of the profit, the VIX gate reduced P2 in all four cases, and the few runs that clear the hurdle depend on 2026 (without it P2 Max-2R makes about ₹38k, and through the unmodified engine P1+P4 falls to ₹56k).** Stay paper/dry-run until a structurally different idea passes an out-of-sample test.

## Setup

- NSE Bhavcopy daily bars (15:05), pure Go, NIFTY and BANKNIFTY only, committed engine at `50d4abf`.
- ₹12,50,000 non-compounded, base lots 1, max lots 4, Phoenix reserve 30%, delivery cutoffs on (index 1 DTE), standing GTT OHLC stops, exact Go charges, kill switch off, re-entry cooldown 15 min.
- Max entries/day 2 (4 for P1+P4). Slippage ₹0.50/unit (primary) and ₹0.25 (sensitivity).
- Hurdle: Liquid ETF at 6.5%/yr = ₹4,87,500 simple, ₹5,73,928 compounded. "Beats both" means it clears both figures at both slippages.
- Unless marked "(Step)", entries are placed by the benchmark runner (every eligible signal, per index); exits, stops, recovery and charges are the engine's.
- Yearly and 6-year figures are realised P&L by close date; open positions are shown separately. Drawdown and worst day are mark-to-market.
- Year, green-year and risk columns are at ₹0.50. Where green years differ by slippage, both are shown.
- Backlog: **W** = recovery cycles waiting for a next round, **X** = exhausted cycles, **R-open** = recovery open. The amounts are cycle losses still unrecovered (already counted in P&L).

## 1. Baselines with real recovery margin

| Candidate | 2021 | 2022 | 2023 | 2024 | 2025 | 2026 | 6-yr ₹0.50 | %/yr | 6-yr ₹0.25 | %/yr | Green | vs hurdle |
|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|
| P1 Index | −17,736 | 44,302 | 26,122 | 33,889 | 72,484 | 80,301 | **2,39,362** | 3.2 | 2,44,515 | 3.3 | 5/6 | fail |
| P3 Index | −68,783 | 56,006 | 22,766 | 14 | 3,02,446 | 1,36,547 | **4,48,996** | 6.0 | 4,08,537 | 5.4 | 5/6 | fail |
| P4 Index | 66,734 | 1,38,809 | 40,055 | 56,993 | −1,44,484 | 2,32,540 | **3,90,646** | 5.2 | 3,92,013 | 5.2 | 5/6 | fail |

| Candidate | Max DD ₹ (% of 12.5L) | Worst day | Worst 1-day basket gap | Worst basket total | Peak margin | Days margin > equity | Open at end (unrealised) | Charges | Backlog at 2026-12-23 |
|---|--:|--:|--:|--:|--:|--:|--:|--:|---|
| P1 Index | 53,958 (4.3%) | −27,551 | −18,195 | −23,256 | 5,59,736 | 0 | 32,160 | 20,919 | none |
| P3 Index | 98,894 (7.9%) | −27,159 | −30,267 | −33,253 | 9,62,803 | 0 | 2,847 | 19,079 | X 10 (₹2,00,971), R-open 1 (₹7,043) |
| P4 Index | 1,92,903 (15.4%) | −57,112 | −38,384 | −42,445 | 11,69,625 | 0 | 0 | 16,262 | X 6 (₹3,27,969) |

- P1 is the control: ₹2,39,362 against the earlier ₹2,37,776. The ₹1,586 difference is one BANKNIFTY Dec-2022 basket whose two legs now each exit a day earlier.
- P3 does not breach ₹12.5L (peak ₹9.63L).

## 2. P1 Iron Fly (real Bhavcopy wing quotes only)

Wings are the listed same-expiry strike nearest to spot × (1 ± width), with LTP > 0 and volume > 0. Profit target is 40% of net credit after wing cost. "Pair" closes a wing with its stopped short; "hold" keeps it until no short remains. No trade was skipped for a missing wing.

Margin per fly is an **estimate, not Zerodha SPAN + Exposure**:

`max(0, wider wing distance × qty − net credit) + 2% × spot × qty`

| Candidate | 2021 | 2022 | 2023 | 2024 | 2025 | 2026 | 6-yr ₹0.50 | %/yr | 6-yr ₹0.25 | %/yr | Green | vs hurdle |
|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|
| Fly Narrow ±1.5%, wing pair | −23,912 | −2,330 | −7,024 | 14,191 | −16,320 | 40,021 | **4,626** | 0.1 | 14,214 | 0.2 | 2/6 | fail |
| Fly Narrow ±1.5%, wing hold | −11,889 | −15,710 | −2,703 | 48,849 | −32,548 | 75,467 | **61,467** | 0.8 | 57,088 | 0.8 | 2/6 | fail |
| Fly Medium ±2.0%, wing pair | −26,318 | 8,097 | −7,376 | 14,778 | −9,812 | 35,926 | **15,296** | 0.2 | 26,523 | 0.4 | 3/6 | fail |
| Fly Medium ±2.0%, wing hold | 490 | −22,618 | −880 | 34,384 | −11,801 | 62,413 | **61,989** | 0.8 | 73,173 | 1.0 | 3/6, 4/6 | fail |
| Fly Wide ±3.0%, wing pair | −35,799 | 21,822 | −1,424 | 23,239 | 11,486 | 30,441 | **49,764** | 0.7 | 60,999 | 0.8 | 4/6, 5/6 | fail |
| Fly Wide ±3.0%, wing hold | −12,121 | −3,967 | 4,498 | 44,864 | 79,283 | 65,389 | **1,77,946** | 2.4 | 1,89,140 | 2.5 | 4/6 | fail |

| Candidate | Max DD ₹ (% of 12.5L) | Worst day | Worst 1-day basket gap | Worst basket total | Peak margin | Days margin > equity | Open at end (unrealised) | Charges | Backlog at 2026-12-23 |
|---|--:|--:|--:|--:|--:|--:|--:|--:|---|
| Fly Narrow ±1.5%, wing pair | 60,099 (4.8%) | −14,232 | −13,243 | −17,451 | 1,03,703 | 0 | 14,458 | 37,123 | none |
| Fly Narrow ±1.5%, wing hold | 96,590 (7.7%) | −32,748 | −16,530 | −32,673 | 1,03,703 | 0 | 11,756 | 37,141 | none |
| Fly Medium ±2.0%, wing pair | 52,785 (4.2%) | −15,059 | −14,851 | −19,879 | 1,20,623 | 0 | 18,851 | 36,321 | none |
| Fly Medium ±2.0%, wing hold | 93,005 (7.4%) | −32,311 | −16,290 | −32,930 | 1,20,623 | 0 | 15,512 | 36,328 | none |
| Fly Wide ±3.0%, wing pair | 55,549 (4.4%) | −21,238 | −17,471 | −23,852 | 1,53,317 | 0 | 25,133 | 35,534 | none |
| Fly Wide ±3.0%, wing hold | 84,731 (6.8%) | −29,024 | −17,783 | −31,165 | 1,53,317 | 0 | 22,144 | 35,681 | none |

### How much the wings cut the tail, and what they cost

| Variant | 6-yr ₹ | Δ vs naked | Worst day | Cut | Worst basket | Cut | Max DD | Charges | Peak margin (+2%) | Peak margin (no buffer) |
|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|
| Naked P1 | 2,39,362 | — | −27,551 | — | −23,256 | — | 53,958 | 20,919 | 5,59,736 (engine) | — |
| Fly Narrow ±1.5%, wing pair | 4,626 | −2,34,736 | −14,232 | 48% | −17,451 | 25% | 60,099 | 37,123 | 1,03,703 | 26,891 |
| Fly Narrow ±1.5%, wing hold | 61,467 | −1,77,895 | −32,748 | −19% | −32,673 | −40% | 96,590 | 37,141 | 1,03,703 | 26,891 |
| Fly Medium ±2.0%, wing pair | 15,296 | −2,24,066 | −15,059 | 45% | −19,879 | 15% | 52,785 | 36,321 | 1,20,623 | 43,811 |
| Fly Medium ±2.0%, wing hold | 61,989 | −1,77,373 | −32,311 | −17% | −32,930 | −42% | 93,005 | 36,328 | 1,20,623 | 43,811 |
| Fly Wide ±3.0%, wing pair | 49,764 | −1,89,597 | −21,238 | 23% | −23,852 | −3% | 55,549 | 35,534 | 1,53,317 | 76,408 |
| Fly Wide ±3.0%, wing hold | 1,77,946 | −61,416 | −29,024 | −5% | −31,165 | −34% | 84,731 | 35,681 | 1,53,317 | 76,408 |

- Only pair-close cuts the worst day. Narrow pair takes it from −₹27,551 to −₹14,232, but profit falls from ₹2.39L to ₹5k and charges rise 77%.
- Holding the wing makes the worst day and worst basket **worse** than naked P1.
- Removing the 2% buffer changes only peak margin, not standalone P&L.

## 3. P1+P4 and Iron Fly + P4 (no P2/P5)

One basket per index per strategy. P4 has priority for slots, so with 2 baskets P1 gets only 25 trade legs (282 on its own).

| Candidate | 2021 | 2022 | 2023 | 2024 | 2025 | 2026 | 6-yr ₹0.50 | %/yr | 6-yr ₹0.25 | %/yr | Green | vs hurdle |
|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|
| P1+P4, 2 baskets | 66,734 | 1,38,809 | 40,055 | 44,568 | −1,39,300 | 2,22,365 | **3,73,230** | 5.0 | 3,74,717 | 5.0 | 5/6 | fail |
| P1+P4, 4 baskets | 34,568 | 1,93,558 | 66,177 | 88,064 | −1,36,918 | 2,74,550 | **5,19,998** | 6.9 | 5,19,289 | 6.9 | 5/6 | beats simple only |

| Candidate | Max DD ₹ (% of 12.5L) | Worst day | Worst 1-day basket gap | Worst basket total | Peak margin | Days margin > equity | Open at end (unrealised) | Charges | Backlog at 2026-12-23 |
|---|--:|--:|--:|--:|--:|--:|--:|--:|---|
| P1+P4, 2 baskets | 1,87,718 (15.0%) | −57,112 | −38,384 | −42,445 | 11,69,625 | 0 | 12,701 | 17,375 | X 6 (₹3,29,127) |
| P1+P4, 4 baskets | 1,93,813 (15.5%) | −64,083 | −38,384 | −42,445 | 12,21,930 | 0 | 12,701 | 30,525 | X 6 (₹3,20,546) |

### Iron Fly + P4, all widths

| Combo | Baskets | ₹0.50 buf | ₹0.25 buf | ₹0.50 no-buf | ₹0.25 no-buf | Green (buf) | Max DD (buf) | Worst day | Worst basket | Peak margin buf / no-buf | 2026 share (buf) | vs hurdle (buf) |
|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|
| Fly Narrow ±1.5%, pair + P4 | 2 | 3,58,247 | 3,60,333 | 3,58,247 | 3,60,333 | 5/6 | 1,89,738 | −57,112 | −42,445 | 11,69,625 / 11,69,625 | 2,21,467 | fail |
| Fly Narrow ±1.5%, hold + P4 | 2 | 3,94,945 | 3,97,149 | 3,94,945 | 3,97,149 | 5/6 | 1,70,520 | −57,112 | −42,445 | 11,69,625 / 11,69,625 | 2,22,365 | fail |
| Fly Medium ±2.0%, pair + P4 | 2 | 3,58,637 | 3,60,723 | 3,58,637 | 3,60,723 | 5/6 | 1,90,077 | −57,112 | −42,445 | 11,69,625 / 11,69,625 | 2,21,235 | fail |
| Fly Medium ±2.0%, hold + P4 | 2 | 3,85,478 | 3,87,681 | 3,85,478 | 3,87,681 | 5/6 | 1,69,138 | −57,112 | −42,445 | 11,69,625 / 11,69,625 | 2,22,365 | fail |
| Fly Wide ±3.0%, pair + P4 | 2 | 3,69,566 | 3,71,652 | 3,69,566 | 3,71,652 | 5/6 | 1,91,061 | −57,112 | −42,445 | 11,69,625 / 11,69,625 | 2,21,389 | fail |
| Fly Wide ±3.0%, hold + P4 | 2 | 4,39,713 | 4,41,924 | 4,39,713 | 4,41,924 | 5/6 | 1,40,848 | −57,112 | −42,445 | 11,69,625 / 11,69,625 | 2,22,365 | fail |
| Fly Narrow ±1.5%, pair + P4 | 4 | 3,93,177 | 3,98,592 | 4,18,562 | 4,24,160 | 5/6 | 1,93,506 | −66,574 | −42,445 | 12,47,509 / 11,78,285 | 2,72,656 | fail |
| Fly Narrow ±1.5%, hold + P4 | 4 | 4,36,611 | 4,28,060 | 4,79,637 | 4,71,267 | 5/6 | 1,90,127 | −66,482 | −42,445 | 12,16,595 / 11,68,850 | 2,75,454 | fail |
| Fly Medium ±2.0%, pair + P4 | 4 | 3,76,393 | 3,83,219 | 4,29,200 | 4,36,436 | 5/6 | 1,89,168 | −66,271 | −42,445 | 12,20,510 / 11,91,413 | 2,41,243 | fail |
| Fly Medium ±2.0%, hold + P4 | 4 | 3,98,652 | 4,05,437 | 4,79,777 | 4,86,971 | 5/6 | 1,76,373 | −66,182 | −42,445 | 12,20,510 / 11,91,413 | 2,27,441 | fail |
| Fly Wide ±3.0%, pair + P4 | 4 | 4,17,905 | 4,24,587 | 4,72,457 | 4,79,709 | 5/6 | 1,88,498 | −64,035 | −42,445 | 12,27,998 / 12,19,825 | 2,43,940 | fail |
| Fly Wide ±3.0%, hold + P4 | 4 | 5,35,303 | 5,41,945 | 6,02,927 | 6,10,138 | 5/6 | 1,48,341 | −63,970 | −42,445 | 12,27,998 / 12,19,825 | 2,58,917 | beats simple only |

- Smoothing: yes in 2021 (P1 −₹17,736, P4 +₹66,734, 4-basket combined +₹34,568), no in 2025 (P1 +₹72,484, P4 −₹1,44,484, combined −₹1,36,918). P4's 2021 is +₹66,734 under real recovery margin, not the +₹92k quoted earlier.
- The best row, Wide-hold fly + P4 with 4 baskets, is the best of many variants picked after seeing all six years. Treat it as in-sample.
- Without 2026: P1+P4 (4 baskets) ₹2.45L; Wide-hold + P4 ₹2.76L (₹3.06L without the margin buffer).
- P1+P3 was not run: the earlier P3 reconciliation still left 4.8% unexplained.

## 4. Volatility gate on P2 Index

Real India VIX exists in `../trading-strategies/india_vix.parquet` (the replay snapshot's VIX is a fixed 13.8 and was not used). P2 entries were gated on the **previous trading day's** VIX close, at 14 and 16 only. 2026-12-23 uses the 12-21 close because 12-22 is missing.

| Candidate | 2021 | 2022 | 2023 | 2024 | 2025 | 2026 | 6-yr ₹0.50 | %/yr | 6-yr ₹0.25 | %/yr | Green | vs hurdle |
|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|
| P2 No-Phoenix | −98,577 | 19,822 | 13,896 | −88,793 | −1,46,557 | 7,61,255 | **4,61,046** | 6.1 | 4,66,183 | 6.2 | 3/6 | fail |
| P2 No-Phoenix, VIX≥14 | −51,384 | 13,149 | −84,243 | −63,227 | −1,54,796 | 4,33,828 | **93,328** | 1.2 | 96,103 | 1.3 | 2/6 | fail |
| P2 No-Phoenix, VIX≥16 | −67,658 | 26,029 | −36,059 | −26,679 | −1,31,192 | 27,718 | **−2,07,840** | −2.8 | −2,05,843 | −2.7 | 2/6 | fail |
| P2 Max-2R | −1,03,546 | 82,427 | 17,402 | −1,02,500 | 1,44,525 | 7,04,329 | **7,42,636** | 9.9 | 7,61,130 | 10.1 | 4/6 | beats both |
| P2 Max-2R, VIX≥14 | −76,075 | 97,972 | −1,54,318 | −46,280 | 30,704 | 1,90,247 | **42,249** | 0.6 | 3,75,837 | 5.0 | 3/6 | fail |
| P2 Max-2R, VIX≥16 | −71,846 | 1,17,383 | −36,059 | −19,232 | 86,523 | 1,16,915 | **1,93,685** | 2.6 | 2,00,946 | 2.7 | 3/6 | fail |

| Candidate | Max DD ₹ (% of 12.5L) | Worst day | Worst 1-day basket gap | Worst basket total | Peak margin | Days margin > equity | Open at end (unrealised) | Charges | Backlog at 2026-12-23 |
|---|--:|--:|--:|--:|--:|--:|--:|--:|---|
| P2 No-Phoenix | 4,10,708 (32.9%) | −62,053 | −36,651 | −36,211 | 1,81,234 | 0 | 16,622 | 27,272 | none |
| P2 No-Phoenix, VIX≥14 | 4,49,127 (35.9%) | −60,280 | −34,600 | −36,211 | 1,81,234 | 0 | 16,622 | 15,109 | none |
| P2 No-Phoenix, VIX≥16 | 3,46,340 (27.7%) | −60,280 | −34,600 | −36,211 | 1,81,234 | 0 | 16,622 | 10,429 | none |
| P2 Max-2R | 2,72,450 (21.8%) | −62,053 | −36,651 | −35,079 | 12,41,073 | 0 | 43,927 | 39,375 | W 28 (₹7,45,726), X 17 (₹2,28,963), R-open 1 (₹44,977) |
| P2 Max-2R, VIX≥14 | 3,30,221 (26.4%) | −60,280 | −37,546 | −37,546 | 10,88,222 | 1 | 6,952 | 26,216 | W 9 (₹3,88,452), X 16 (₹2,50,949) |
| P2 Max-2R, VIX≥16 | 2,87,729 (23.0%) | −47,762 | −27,811 | −35,079 | 12,35,188 | 0 | 6,952 | 19,193 | W 3 (₹1,31,748), X 14 (₹2,07,068) |

- The gate lowered the total in all four cases.
- P2 Max-2R beats both hurdles in the runner, but ₹7.04L of its ₹7.43L is 2026; without 2026 it makes about ₹38k. It also carries a ₹10.2L unrecovered backlog and a 21.8% drawdown.
- The gated Max-2R totals swing widely with slippage (VIX≥14: ₹42k at ₹0.50, ₹3.76L at ₹0.25), so they are path-dependent.

## 5. Unmodified `Engine.Step()`

| Candidate | 2021 | 2022 | 2023 | 2024 | 2025 | 2026 | 6-yr ₹0.50 | %/yr | 6-yr ₹0.25 | %/yr | Green | vs hurdle |
|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|
| P1 (Step) | −21,938 | 24,229 | 102 | 32,130 | 16,961 | 19,620 | **71,104** | 0.9 | 74,713 | 1.0 | 5/6 | fail |
| P3 (Step) | 0 | 0 | 0 | 0 | 0 | 0 | **0** | 0.0 | 0 | 0.0 | 0/6 | fail |
| P4 (Step) | 34,580 | 90,262 | 35,793 | 36,119 | −91,708 | 1,49,873 | **2,54,918** | 3.4 | 2,56,265 | 3.4 | 5/6 | fail |
| P1+P4, 2 baskets (Step) | 41,674 | 56,503 | 11,841 | 14,152 | −1,21,366 | 52,865 | **55,668** | 0.7 | 59,585 | 0.8 | 5/6 | fail |
| P1+P4, 4 baskets (Step) | 41,674 | 56,503 | 11,841 | 14,152 | −1,21,366 | 52,865 | **55,668** | 0.7 | 59,585 | 0.8 | 5/6 | fail |
| P2 Max-2R (Step) | −10,152 | 15,000 | −28,734 | −47,617 | 36,369 | 5,82,455 | **5,47,320** | 7.3 | 6,09,860 | 8.1 | 3/6 | beats simple only |

| Candidate | Max DD ₹ (% of 12.5L) | Worst day | Worst 1-day basket gap | Worst basket total | Peak margin | Days margin > equity | Open at end (unrealised) | Charges | Backlog at 2026-12-23 |
|---|--:|--:|--:|--:|--:|--:|--:|--:|---|
| P1 (Step) | 43,897 (3.5%) | −18,195 | −18,195 | −23,256 | 4,67,528 | 0 | 12,701 | 11,614 | none |
| P3 (Step) | 0 (0.0%) | 0 | 0 | 0 | 0 | 0 | 0 | 0 | none |
| P4 (Step) | 2,05,208 (16.4%) | −57,112 | −38,384 | −42,445 | 11,69,625 | 0 | 0 | 10,667 | X 4 (₹2,64,991) |
| P1+P4, 2 baskets (Step) | 1,94,010 (15.5%) | −57,112 | −34,213 | −42,445 | 11,69,625 | 0 | 12,701 | 11,620 | X 3 (₹1,90,457) |
| P1+P4, 4 baskets (Step) | 1,94,010 (15.5%) | −57,112 | −34,213 | −42,445 | 11,69,625 | 0 | 12,701 | 11,620 | X 3 (₹1,90,457) |
| P2 Max-2R (Step) | 1,75,579 (14.0%) | −81,210 | −60,930 | −48,657 | 11,79,354 | 0 | 46,646 | 27,680 | W 10 (₹3,72,307), X 16 (₹2,71,607), R-open 1 (₹45,154) |

- **One new basket per step.** On daily bars `Step()` runs once a day and stops after the first successful entry, so the second index loses that day's signal (or takes it a day later if still eligible). P1+P4 with 2 and 4 baskets is therefore identical.
- **Live checkpoints (09:25 / 12:30 / 15:05 IST), from reading the code:** if both indices signal at 09:25, the higher-ranked one enters and the other can enter at 12:30, at 12:30 prices, if still eligible and within basket, entry and margin limits. So live P1 should sit nearer the runner than the daily-bar `Step()` figure, but daily data cannot test it.
- **P3 never trades in replay Auto mode.** Replay sets ORB high, ORB low and VWAP equal to spot and VIX to 13.8, so the mock AI always reads "range-bound"; with only P3 enabled it returns S0 and blocks entries. This is a replay limitation, not evidence about P3.
- P2 Max-2R through `Step()` makes ₹5.47L / ₹6.10L, again only because of 2026 (−₹35k / −₹9k without it).

## 6. Collateral stacking (illustrative)

Top two by consistency (green years, then drawdown, peak margin ≤ ₹12.5L) are **P1** (5/6, 4.3% drawdown) and **P3** (5/6, 7.9%). On pure return both fail the hurdle: P1 ₹2.39L and P3 ₹4.49L against ₹4.88L simple / ₹5.74L compounded.

**Illustrative only:** keep ₹2.5L as free cash and ₹10L in a pledged Liquid ETF (10% haircut, ₹9L collateral) while the strategy uses that margin. Excess over parking the whole ₹12.5L in the ETF:

| Strategy | Excess, simple (P&L − ₹97,500) | Excess, compounded (P&L − ₹1,14,786) |
|---|--:|--:|
| P1 | ₹1.42L | ₹1.25L |
| P3 | ₹3.51L | ₹3.34L |

Pre-tax and before pledge fees. Option premiums (P3 buys options) and MTM losses need cash, not collateral. P3's ₹9.63L peak exceeds ₹9L collateral by ₹0.63L. Margins are estimates.

## Caveats

- The Iron Fly exists only in the benchmark harness; it is not a production strategy.
- Marks and wing exits use raw daily closes. Thinly traded deep in-the-money options can be stale; this mattered for the Part 3 spreads and was not re-checked here.
- The monthly-income exploration is in `monthly_income_ideas_2021_2026.md`.
- A wing closed with a stopped short fills at that day's close, although the short's stop triggers intraday. Daily bars cannot resolve this.
- "Worst basket total" is per basket; a multi-round recovery cycle can lose more.
- Diagnostic only, not committed: evaluating exits per basket instead of pooled by strategy and index changes P3 by −₹10k, P4 by +₹14k and P2 Max-2R by −₹51k.
- P2 Max-2R VIX≥14 had one day with margin above equity. No run exceeded ₹12.5L peak margin.
- Stop-fill check across the 94 runner runs: 13,438 exact, 0 bad, 0 ghost trades.
