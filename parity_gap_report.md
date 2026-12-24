# Straddle Lab vs. Ashwamedha — Complete 2026 `P1–P5` Parity & ₹10L–₹15L Portfolio Report

> **Stale note (2026-12-24):** generated on data through `2026-12-21`. A re-run through `2026-12-23` gives completed-month parity of P1 99.98%, P2 98.34%, P3 99.63%, P4 98.93%, P5 100.00%, identical between commit `2b3d733` and the live-safety fixes. Jan–Dec "full" rows and the live-rules / portfolio sections (3–5) moved with the new data and have not been regenerated here.

Generated: `2026-12-24 12:28:59 IST` • Dataset: **Real 2026 UDiFF NSE F&O Bhavcopy** (`2026-01-01` → `2026-12-21`, `238` trading dates) • Universe: `NIFTY, BANKNIFTY, RELIANCE, HDFCBANK, ICICIBANK, INFY, TCS, SBIN, LT, BHARTIARTL` • **`P1`, `P2`, and Dry-Run double safety lock untouched**

## 1. Side-by-Side 2026 Parity Table (`P1–P5`, Pure Parity Mode)

| Strategy | Engine | Trades | Win Rate % | Gross P&L | Charges | Net P&L | Phx Rounds | Phx Rec % | Max DD | Parity % |
| :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| **P1** (Jan–Nov completed) | Straddle Lab (Py) | 110 | 83.6% | ₹414743.45 | ₹15655.11 | ₹399088.34 | 0 | — | ₹29792.53 | baseline |
| **P1** (Jan–Nov completed) | Ashwamedha Pure (Go) | 110 | 83.6% | ₹414644.00 | ₹15655.18 | ₹398988.82 | 0 | — | ₹29797.28 | **99.98%** |
| **P1** (Jan–Dec full) | Straddle Lab (Py) | 120 | 83.3% | ₹461165.05 | ₹17380.68 | ₹443784.37 | 0 | — | ₹29792.53 | baseline |
| **P1** (Jan–Dec full) | Ashwamedha Pure (Go) | 120 | 82.5% | ₹434616.00 | ₹17180.47 | ₹417435.53 | 0 | — | ₹29797.28 | **94.06%** |
| **P2** (Jan–Dec full) | Straddle Lab (Py) | 120 | 89.2% | ₹2591534.70 | ₹51067.75 | ₹2540466.95 | 145 | 81.0% (47/58) | ₹86154.39 | baseline |
| **P2** (Jan–Dec full) | Ashwamedha Pure (Go) | 120 | 90.8% | ₹2659718.55 | ₹52894.99 | ₹2606823.56 | 153 | 84.5% (49/58) | ₹86260.68 | **97.39%** |
| **P3** (Jan–Nov completed) | Straddle Lab (Py) | 110 | 94.5% | ₹554655.11 | ₹22125.58 | ₹532529.52 | 150 | 94.1% (96/102) | ₹41268.42 | baseline |
| **P3** (Jan–Nov completed) | Ashwamedha Pure (Go) | 110 | 94.5% | ₹552666.25 | ₹22296.41 | ₹530369.84 | 152 | 94.1% (96/102) | ₹41277.71 | **99.59%** |
| **P3** (Jan–Dec full) | Straddle Lab (Py) | 120 | 92.5% | ₹581695.76 | ₹23773.08 | ₹557922.67 | 157 | 92.7% (101/109) | ₹41268.42 | baseline |
| **P3** (Jan–Dec full) | Ashwamedha Pure (Go) | 120 | 86.7% | ₹509484.75 | ₹22997.53 | ₹486487.22 | 152 | 94.1% (96/102) | ₹45340.88 | **87.20%** |
| **P4** (Jan–Nov completed) | Straddle Lab (Py) | 110 | 96.4% | ₹915022.02 | ₹14599.91 | ₹900422.11 | 74 | 92.7% (51/55) | ₹16756.55 | baseline |
| **P4** (Jan–Nov completed) | Ashwamedha Pure (Go) | 110 | 96.4% | ₹904818.25 | ₹14434.32 | ₹890383.93 | 73 | 92.7% (51/55) | ₹16806.44 | **98.89%** |
| **P4** (Jan–Dec full) | Straddle Lab (Py) | 120 | 95.8% | ₹996533.36 | ₹16380.42 | ₹980152.94 | 81 | 91.8% (56/61) | ₹17298.17 | baseline |
| **P4** (Jan–Dec full) | Ashwamedha Pure (Go) | 120 | 94.2% | ₹933922.50 | ₹15205.26 | ₹918717.24 | 73 | 92.7% (51/55) | ₹16806.44 | **93.73%** |
| **P5** (Jan–Nov completed) | Straddle Lab (Py) | 21 | 66.7% | ₹76172.00 | ₹4369.40 | ₹71802.60 | 0 | — | ₹34483.53 | baseline |
| **P5** (Jan–Nov completed) | Ashwamedha Pure (Go) | 21 | 66.7% | ₹76172.00 | ₹4369.40 | ₹71802.60 | 0 | — | ₹34483.53 | **100.00%** |
| **P5** (Jan–Dec full) | Straddle Lab (Py) | 22 | 63.6% | ₹61348.75 | ₹4580.96 | ₹56767.79 | 0 | — | ₹34483.53 | baseline |
| **P5** (Jan–Dec full) | Ashwamedha Pure (Go) | 23 | 60.9% | ₹58126.50 | ₹4822.18 | ₹53304.32 | 0 | — | ₹34483.53 | **93.90%** |

> **Note on `2026-12-29` (`P1`, `P3`, `P4`, `P5`):** Bhavcopy ends on `2026-12-21`, so Python's `bisect_right - (N+1)` indexes `2026-12-10` (7-DTE) / `2026-11-20` (20-DTE) instead of true `2026-12-17` / `2026-11-30`. The `Jan–Nov completed` rows are the apples-to-apples benchmark.

## 2. Remaining Mismatched Trades Diff Table (`P3`, `P4`, `P5`, `|Δ Net P&L| > ₹50`)

Found **8** completed trade(s) with `|Δ Net P&L| > ₹50` (showing up to 25):

| # | Strat | Symbol | Expiry | Straddle Lab | Ashwamedha Pure | Cause |
| ---: | :--- | :--- | :--- | :--- | :--- | :--- |
| 1 | P3 | ICICIBANK | 2026-05-26 | 2026-05-15 → 2026-05-20 · `CE SL (Gap) +Phoenix(4R...` · **₹5001.92** | 2026-05-15 → 2026-05-20 · `LEG_SL, R1(LEG_SL), R2(...` · **₹5054.44** | Δ ₹52.52 (0.05 tick SL snap vs Python 2dp) |
| 2 | P3 | INFY | 2026-10-27 | 2026-10-15 → 2026-10-26 · `CE SL +Phoenix(1R OK)` · **₹7278.93** | 2026-10-15 → 2026-10-26 · `LEG_SL, R1(PT_35), +Pho...` · **₹2792.92** | Δ -₹4486.01 (0.05 tick SL snap vs Python 2dp) |
| 3 | P3 | LT | 2026-05-26 | 2026-05-15 → 2026-05-18 · `CE SL +Phoenix(3R OK)` · **₹1423.17** | 2026-05-15 → 2026-05-18 · `LEG_SL, R1(LEG_SL), R2(...` · **₹4799.08** | Δ ₹3375.91 (0.05 tick SL snap vs Python 2dp) |
| 4 | P3 | LT | 2026-06-30 | 2026-06-18 → 2026-06-23 · `CE SL +Phoenix(4R OK)` · **₹3114.45** | 2026-06-18 → 2026-06-23 · `LEG_SL, R1(LEG_SL), R2(...` · **₹2566.98** | Phoenix rounds differ (Py=4R Go=3R) |
| 5 | P3 | LT | 2026-07-28 | 2026-07-17 → 2026-07-23 · `CE SL (Gap) +Phoenix(1R...` · **₹1362.80** | 2026-07-17 → 2026-07-23 · `LEG_SL, R1(EXPIRY), R2(...` · **₹1929.47** | Phoenix rounds differ (Py=1R Go=2R) |
| 6 | P3 | LT | 2026-08-25 | 2026-08-14 → 2026-08-19 · `CE SL +Phoenix(1R OK)` · **₹3453.84** | 2026-08-14 → 2026-08-19 · `LEG_SL, R1(LEG_SL), R2(...` · **₹2258.40** | Phoenix rounds differ (Py=1R Go=3R) |
| 7 | P4 | HDFCBANK | 2026-05-26 | 2026-05-15 → 2026-05-25 · `CE SL +Phoenix(1R OK)` · **₹773.96** | 2026-05-15 → 2026-05-25 · `LEG_SL, R1(PT_35), +Pho...` · **₹438.31** | Δ -₹335.65 (0.05 tick SL snap vs Python 2dp) |
| 8 | P4 | ICICIBANK | 2026-05-26 | 2026-05-15 → 2026-05-22 · `CE SL +Phoenix(2R OK)` · **₹10446.73** | 2026-05-15 → 2026-05-22 · `LEG_SL, R1(PT_35), +Pho...` · **₹907.03** | Phoenix rounds differ (Py=2R Go=1R) |

## 3. 4-Step Attribution Waterfall (`P3`, `P4`, `P5`, Live Capital `₹12,00,000`)

### `P3` Attribution Waterfall

| Step | Trades | Skipped | Win Rate % | Net P&L | Δ vs. Prev | Max DD |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1. Pure Parity (OHLC Standing GTT, delivery=OFF, slip=0) | 120 | 0 | 86.7% | ₹486487.22 | baseline | ₹45340.88 |
| 2. + Realistic Slippage (₹0.50/unit adverse) | 120 | 0 | 85.8% | ₹372419.06 | -₹114068.16 | ₹86229.59 |
| 3. + Side-Aware Delivery Cutoffs (Long E-4, Short E-1) | 120 | 0 | 85.0% | ₹341561.83 | -₹30857.23 | ₹97990.42 |
| 4. + Live Constraints (₹12L, 4 baskets, 30% Phx reserve) | 29 | 91 | 82.8% | ₹134994.41 | -₹206567.42 | ₹24446.53 |

### `P4` Attribution Waterfall

| Step | Trades | Skipped | Win Rate % | Net P&L | Δ vs. Prev | Max DD |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1. Pure Parity (OHLC Standing GTT, delivery=OFF, slip=0) | 120 | 0 | 94.2% | ₹918717.24 | baseline | ₹16806.44 |
| 2. + Realistic Slippage (₹0.50/unit adverse) | 120 | 0 | 93.3% | ₹859334.02 | -₹59383.22 | ₹22500.56 |
| 3. + Side-Aware Delivery Cutoffs (Long E-4, Short E-1) | 120 | 0 | 93.3% | ₹852436.86 | -₹6897.16 | ₹22500.56 |
| 4. + Live Constraints (₹12L, 4 baskets, 30% Phx reserve) | 31 | 89 | 96.8% | ₹264271.63 | -₹588165.23 | ₹31696.54 |

### `P5` Attribution Waterfall

| Step | Trades | Skipped | Win Rate % | Net P&L | Δ vs. Prev | Max DD |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1. Pure Parity (OHLC Standing GTT, delivery=OFF, slip=0) | 23 | 0 | 60.9% | ₹53304.32 | baseline | ₹34483.53 |
| 2. + Realistic Slippage (₹0.50/unit adverse) | 23 | 0 | 60.9% | ₹45543.99 | -₹7760.33 | ₹34633.53 |
| 3. + Side-Aware Delivery Cutoffs (Long E-4, Short E-1) | 23 | 0 | 60.9% | ₹45543.99 | ₹0.00 | ₹34633.53 |
| 4. + Live Constraints (₹12L, 4 baskets, 30% Phx reserve) | 22 | 1 | 59.1% | ₹39800.16 | -₹5743.83 | ₹51012.87 |

## 4. Combined 5-Strategy Portfolio Simulation (`P1+P2+P3+P4+P5`, Jan–Dec 2026)

Strict real-world rules: `delivery_cutoffs_enabled=true` (Stock Long `E-4`, Stock Short `E-1`, Index `1 DTE`), `slippage=₹0.50/unit` adverse, `zerodha_charges.py` 2026 charges, standing GTT OHLC SL, `base_lots=1`, `phoenix_reserve_pct=30%` held strictly for Phoenix recovery rounds, and full recovery-round margin checks.

| Preset | Trades (Skip) | Rec Skipped | Win % | Net P&L | ROI % | Max DD (₹ / %) | Peak Cash Outlay (Buy) | Peak Margin (Sell/Phx) | Peak Combined | Green Months |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| **Preset A (₹10L · 3 baskets · P5 No-SL)** | 42 (461) | 4 | 66.7% | **₹647293.44** | 64.7% | ₹60327.72 (6.0%) | ₹197137.50 | ₹1009303.75 | ₹1009303.75 | **8/12** |
| **Preset B (₹12.5L · 4 baskets · P5 No-SL · Compounded)** | 47 (456) | 2 | 72.3% | **₹894192.26** | 71.5% | ₹42019.95 (3.4%) | ₹242381.25 | ₹1355536.43 | ₹1355536.43 | **9/12** |
| **Preset B-NC (₹12.5L · Non-Compounded Withdrawal-Safe)** | 57 (446) | 7 | 68.4% | **₹977927.54** | 78.2% | ₹52680.13 (4.2%) | ₹242381.25 | ₹1191051.42 | ₹1191051.42 | **9/12** |
| **Preset C (₹15L · 5 baskets · P5 No-SL)** | 52 (451) | 3 | 76.9% | **₹1125074.06** | 75.0% | ₹54347.76 (3.6%) | ₹273256.25 | ₹1864877.26 | ₹1906713.76 | **8/12** |
| **Preset D (₹12.5L · 4 baskets · P5 SL 35%)** | 47 (456) | 2 | 72.3% | **₹894192.26** | 71.5% | ₹42019.95 (3.4%) | ₹242381.25 | ₹1355536.43 | ₹1355536.43 | **9/12** |
### Per-Strategy Breakdown — Preset B (₹12.5L · 4 baskets · P5 No-SL · Compounded)

| Strategy | Trades Taken | Skipped | Win Rate % | Net P&L |
| :--- | ---: | ---: | ---: | ---: |
| **`P1`** | 10 | 110 | 60.0% | ₹20409.56 |
| **`P2`** | 20 | 100 | 85.0% | ₹868706.71 |
| **`P3`** | 2 | 118 | 100.0% | ₹8919.40 |
| **`P4`** | 0 | 120 | 0.0% | ₹0.00 |
| **`P5`** | 15 | 8 | 60.0% | -₹3843.41 |

### Per-Strategy Breakdown — Preset B-NC (₹12.5L · Non-Compounded Withdrawal-Safe)

| Strategy | Trades Taken | Skipped | Win Rate % | Net P&L |
| :--- | ---: | ---: | ---: | ---: |
| **`P1`** | 11 | 109 | 63.6% | ₹7566.77 |
| **`P2`** | 29 | 91 | 72.4% | ₹956548.40 |
| **`P3`** | 1 | 119 | 100.0% | ₹11783.26 |
| **`P4`** | 0 | 120 | 0.0% | ₹0.00 |
| **`P5`** | 16 | 7 | 62.5% | ₹2029.11 |

### Zerodha Free Cash vs. Pledged Liquid ETF Split Guidance

- At **₹12.5L (Preset B)**, peak **option-buying cash outlay (`P2`/`P3`/`P5`)** was **₹242381.25** and peak **option-selling/Phoenix margin (`P1`/`P4`/Phoenix)** was **₹1355536.43**. Keep at least **35–40% in Free Cash** (covers option buys + intraday MTM settlements + charges) and **60–65% in pledged Liquid ETF / LIQUIDCASE** (satisfies short/Phoenix SPAN collateral).

### Month-by-Month 2026 P&L (Top 2 Presets)

| Month | Preset C (₹15L · 5 baskets · P5 No-SL) | Preset B-NC (₹12.5L · Non-Compounded Withdrawal-Safe) |
| :--- | ---: | ---: |
| `2026-01` | -₹8302.47 | ₹54458.18 |
| `2026-02` | ₹59147.69 | ₹44838.00 |
| `2026-03` | ₹386277.02 | ₹327071.99 |
| `2026-04` | ₹91895.11 | ₹85607.82 |
| `2026-05` | ₹52591.50 | ₹21818.20 |
| `2026-06` | ₹48673.40 | ₹47459.08 |
| `2026-07` | ₹31610.78 | -₹30569.21 |
| `2026-08` | -₹12468.20 | ₹18170.30 |
| `2026-09` | ₹30035.38 | ₹31003.41 |
| `2026-10` | -₹11221.56 | -₹28820.75 |
| `2026-11` | ₹468580.06 | ₹416367.74 |
| `2026-12` | -₹11744.65 | -₹9477.22 |
| **Total** | **₹1125074.06** | **₹977927.54** |

## 5. Preset B-NC Portfolio Mix A/B Comparison (Jan–Dec 2026 Real Bhavcopy)

Identical strict withdrawal-safe live rules: `margin_capital_inr=₹12,50,000`, `compound_profits_for_margin=false`, `max_concurrent_baskets=4`, `base_lots=1`, `phoenix_reserve_pct=30%`, `delivery_cutoffs_enabled=true`, `slippage=₹0.50`, standing GTT OHLC SL, exact `zerodha_charges.py` 2026 charges, and re-ranked `7-DTE` priority **`P4 > P3 > P1`**.

| Mix | Trades (Skip) | Rec Skipped | Win % | Net P&L | ROI % | Max DD (₹ / %) | Peak Cash Outlay (Buy) | Peak Margin (Sell/Phx) | Peak Combined | Green Months |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| **Mix 1 (Re-ranked Full: P2 + P4 + P3 + P1 + P5)** | 52 (451) | 6 | 73.1% | **₹1007722.67** | 80.6% | ₹52680.13 (4.2%) | ₹242381.25 | ₹1050553.77 | ₹1050553.77 | **10/12** |
| **Mix 2 (Core Trio: P2 + P4 + P3)** | 35 (325) | 8 | 68.6% | **₹884402.30** | 70.8% | ₹49081.69 (3.9%) | ₹238246.75 | ₹1050553.77 | ₹1050553.77 | **8/12** |
| **Mix 3 (Core Duo: P2 + P4)** | 35 (205) | 8 | 68.6% | **₹884402.30** | 70.8% | ₹49081.69 (3.9%) | ₹238246.75 | ₹1050553.77 | ₹1050553.77 | **8/12** |
| **Mix 4 (No-P5 Quartet: P2 + P4 + P3 + P1)** | 35 (445) | 8 | 68.6% | **₹884402.30** | 70.8% | ₹49081.69 (3.9%) | ₹238246.75 | ₹1050553.77 | ₹1050553.77 | **8/12** |

### Per-Strategy Breakdown — Mix 1 (Re-ranked Full: P2 + P4 + P3 + P1 + P5)

| Strategy | Trades Taken | Skipped | Win Rate % | Net P&L |
| :--- | ---: | ---: | ---: | ---: |
| **`P1`** | 0 | 120 | 0.0% | ₹0.00 |
| **`P2`** | 26 | 94 | 73.1% | ₹909822.00 |
| **`P3`** | 0 | 120 | 0.0% | ₹0.00 |
| **`P4`** | 9 | 111 | 100.0% | ₹106782.19 |
| **`P5`** | 17 | 6 | 58.8% | -₹8881.52 |

### Per-Strategy Breakdown — Mix 2 (Core Trio: P2 + P4 + P3)

| Strategy | Trades Taken | Skipped | Win Rate % | Net P&L |
| :--- | ---: | ---: | ---: | ---: |
| **`P1`** | 0 | 0 | 0.0% | ₹0.00 |
| **`P2`** | 34 | 86 | 67.6% | ₹875889.00 |
| **`P3`** | 0 | 120 | 0.0% | ₹0.00 |
| **`P4`** | 1 | 119 | 100.0% | ₹8513.30 |
| **`P5`** | 0 | 0 | 0.0% | ₹0.00 |

### Month-by-Month 2026 P&L — Old Preset B-NC Baseline vs. Top 2 New Mixes

| Month | Old Preset B-NC Baseline | Mix 1 (Re-ranked Full: P2 + P4 + P3 + P1 + P5) | Mix 2 (Core Trio: P2 + P4 + P3) |
| :--- | ---: | ---: | ---: |
| `2026-01` | ₹54458.18 | ₹54458.18 | ₹54458.18 |
| `2026-02` | ₹44838.00 | ₹1782.88 | -₹14279.66 |
| `2026-03` | ₹327071.99 | ₹346870.84 | ₹357864.31 |
| `2026-04` | ₹85607.82 | ₹85607.82 | ₹85607.82 |
| `2026-05` | ₹21818.20 | ₹16461.91 | ₹16461.91 |
| `2026-06` | ₹47459.08 | ₹68058.79 | ₹68058.79 |
| `2026-07` | -₹30569.21 | -₹30569.21 | -₹1540.67 |
| `2026-08` | ₹18170.30 | ₹18170.30 | ₹24538.62 |
| `2026-09` | ₹31003.41 | ₹62375.98 | ₹66745.27 |
| `2026-10` | -₹28820.75 | -₹39731.38 | -₹37672.91 |
| `2026-11` | ₹416367.74 | ₹416367.74 | ₹307736.60 |
| `2026-12` | -₹9477.22 | ₹7868.82 | -₹43575.96 |
| **Total** | **₹977927.54** | **₹1007722.67** | **₹884402.30** |

