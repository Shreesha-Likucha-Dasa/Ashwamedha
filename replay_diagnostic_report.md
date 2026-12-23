# KiteEdge Universe Auto-Scan Replay Diagnostic Report

Generated: `2026-12-23 23:53:32 IST` • AI Mode: `mock` • Product: `NRML` • Scanner: `enabled` • Replay Scope: `universe` (cached candles in `data/candles_cache/`)

## 1. Active Settings Used

Source: `/home/shreesha/Downloads/projects/Ashwamedha/data/settings.json` (overrides applied only in temp sandbox: `ai_mode=mock`, `default_product=NRML`, `scanner_enabled=true`, `selection_mode=AUTO`, `allow_live=false`; API keys stripped).

| Setting | Value |
| :--- | :--- |
| `margin_capital_inr` | `₹200000.00` |
| `max_daily_loss_inr` (MIS) / `nrml_max_daily_loss_inr` (NRML) | `₹5000.00` / `₹15000.00` |
| `phoenix_max_cycle_loss_inr` | `₹30000.00` |
| `entry_start_hhmm` / `max_cheap_spread_pts` / `min_option_ltp` | `09:20` / `₹0.25` / `₹1.50` |
| `phoenix_min_trigger_loss_inr` / `p5_comb_sl_pct` / `max_single_debit_pct` | `₹500.00` / `0%` / `20%` |
| `default_product` | `NRML` |
| `enabled_strategies` | `P1=true, P2=true, P3=true, P4=true, P5=true, S0=true, S1=true, S2=true, S3=true` |
| `base_lots` / `max_lots` | `1` / `4` |
| `max_concurrent_baskets` | `1` |
| `min_scanner_score` | `68` |
| `max_entries_per_day` / `reentry_cooldown_min` | `2` / `15m` |
| `max_daily_orders` | `24` |
| `slippage_pts` | `0.50` |
| `expiry_mode` / `nrml_min_dte_exit` | `auto_roll` / `1` |
| `stock_long_exit_e_day` / `stock_short_exit_e_day` | `E-4` / `E-1` |
| `replay_auto_unlock_next_day` | `true` |
| `fno_ban_list` | `[]` |

### Loaded Universe Candle Sources

- **2026-10** (`2026-10-01 → 2026-10-30`, 2.604s, 7500 equity points, KillSwitch=false): `BANKNIFTY:KITE_HISTORICAL, BHARTIARTL:KITE_HISTORICAL, HDFCBANK:KITE_HISTORICAL, ICICIBANK:KITE_HISTORICAL, INFY:KITE_HISTORICAL, LT:KITE_HISTORICAL, NIFTY:KITE_HISTORICAL, RELIANCE:KITE_HISTORICAL, SBIN:KITE_HISTORICAL, TCS:KITE_HISTORICAL`
- **2026-11** (`2026-11-02 → 2026-11-30`, 2.241s, 7195 equity points, KillSwitch=false): `BANKNIFTY:KITE_HISTORICAL, BHARTIARTL:KITE_HISTORICAL, HDFCBANK:KITE_HISTORICAL, ICICIBANK:KITE_HISTORICAL, INFY:KITE_HISTORICAL, LT:KITE_HISTORICAL, NIFTY:KITE_HISTORICAL, RELIANCE:KITE_HISTORICAL, SBIN:KITE_HISTORICAL, TCS:KITE_HISTORICAL`
- **2026-12** (`2026-12-01 → 2026-12-22`, 2.165s, 6000 equity points, KillSwitch=false): `BANKNIFTY:KITE_HISTORICAL, BHARTIARTL:KITE_HISTORICAL, HDFCBANK:KITE_HISTORICAL, ICICIBANK:KITE_HISTORICAL, INFY:KITE_HISTORICAL, LT:KITE_HISTORICAL, NIFTY:KITE_HISTORICAL, RELIANCE:KITE_HISTORICAL, SBIN:KITE_HISTORICAL, TCS:KITE_HISTORICAL`

## 2. Monthly Summary Table

Per `(Month, Strategy, Underlying)` rows compute Max Drawdown across that slice's closed-basket cumulative Net P&L curve; **MONTH TOTAL** rows use exact mark-to-market Max Drawdown from `equity_curve` (and show open unrealized MTM separately if any legs remained open at period end).

| Month | Strategy | Underlying | Baskets | Win Rate % | Gross P&L | Charges | Net P&L | Max Drawdown |
| :--- | :--- | :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| 2026-10 | P2 | RELIANCE | 1 | 0.0% | ₹100.00 | ₹137.33 | -₹37.33 | ₹37.33 |
| 2026-10 | P2 | SBIN | 2 | 0.0% | -₹12825.00 | ₹278.24 | -₹13103.24 | ₹13103.24 |
| 2026-10 | P5 | BHARTIARTL | 1 | 100.0% | ₹5225.00 | ₹188.67 | ₹5036.33 | ₹0.00 |
| **2026-10** | **TOTAL** | *All (+2 open leg(s), unreal -₹2600.00)* | **4** | **25.0%** | **-₹7500.00** | **₹604.24** | **-₹8104.24** | **₹38536.08** |
| 2026-11 | P1 | NIFTY | 2 | 100.0% | ₹1634.75 | ₹341.10 | ₹1293.65 | ₹0.00 |
| 2026-11 | P2 | HDFCBANK | 1 | 100.0% | ₹62172.50 | ₹248.28 | ₹61924.22 | ₹0.00 |
| **2026-11** | **TOTAL** | *All (+2 open leg(s), unreal -₹354.25)* | **3** | **100.0%** | **₹63807.25** | **₹589.38** | **₹63217.87** | **₹18209.41** |
| 2026-12 | P2 | LT | 1 | 100.0% | ₹4383.75 | ₹147.70 | ₹4236.05 | ₹0.00 |
| 2026-12 | P5 | LT | 1 | 0.0% | -₹8435.00 | ₹143.66 | -₹8578.66 | ₹8578.66 |
| **2026-12** | **TOTAL** | *All* | **2** | **50.0%** | **-₹4051.25** | **₹291.36** | **-₹4342.61** | **₹21367.50** |

## 3. Basket-by-Basket Trade Log

| Entry Date/Time (IST) | Underlying | Expiry | DTE / TradingDTE | Strategy | Product | Exit Date/Time (IST) | Exit Reason | Net P&L |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | ---: |
| 2026-10-01 09:20 | RELIANCE | 2026-10-27 | 26d / E-16 | P2 | NRML | 2026-10-08 09:39 | LEG_SL, MFE_LOCK_FLOOR_2PCT | -₹37.33 |
| 2026-10-08 09:54 | SBIN | 2026-10-27 | 19d / E-12 | P2 | NRML | 2026-10-15 12:35 | LEG_SL | -₹10471.19 |
| 2026-10-15 12:50 | SBIN | 2026-10-27 | 12d / E-7 | P2 (R1) | NRML | 2026-10-26 15:15 | DELIVERY_CUTOFF, LEG_SL | -₹2632.05 |
| 2026-10-27 09:20 | BHARTIARTL | 2026-11-23 | 27d / E-18 | P5 | NRML | 2026-10-27 11:09 | P5_PROFIT_TARGET_15 | ₹5036.33 |
| 2026-11-02 09:20 | HDFCBANK | 2026-11-23 | 21d / E-14 | P2 | NRML | 2026-11-17 15:15 | DELIVERY_CUTOFF, LEG_SL | ₹61924.22 |
| 2026-11-18 09:20 | NIFTY | 2026-11-23 | 5d / E-3 | P1 | NRML | 2026-11-20 15:15 | DELIVERY_CUTOFF, LEG_SL | ₹909.12 |
| 2026-11-23 09:20 | NIFTY | 2026-12-01 | 8d / E-5 | P1 | NRML | 2026-11-30 09:15 | LEG_SL, NRML_DTE_EXIT | ₹384.53 |
| 2026-12-01 09:20 | LT | 2026-12-29 | 28d / E-19 | P5 | NRML | 2026-12-14 09:15 | P5_EXIT_10DTE | -₹8578.66 |
| 2026-12-14 09:30 | LT | 2026-12-29 | 15d / E-10 | P2 | NRML | 2026-12-22 15:15 | DELIVERY_CUTOFF, LEG_SL | ₹4236.05 |

### Open Legs Remaining at Month-End

| Month | Group | Strategy | Underlying | Symbol | Side | Qty | Expiry | Status | Unrealized P&L |
| :--- | :--- | :--- | :--- | :--- | :--- | ---: | :--- | :--- | ---: |
| 2026-10 | `P5-2026-10-27-6130` | P5 | HDFCBANK | `HDFCBANK26NOV680CE` | BUY | 650 | 2026-11-23 | OPEN | -₹357.50 |
| 2026-10 | `P5-2026-10-27-6130` | P5 | HDFCBANK | `HDFCBANK26NOV680PE` | BUY | 650 | 2026-11-23 | OPEN | -₹2242.50 |
| 2026-11 | `P1-2026-11-30-6836` | P1 | NIFTY | `NIFTY26D0825850CE` | SELL | 65 | 2026-12-08 | OPEN | -₹4481.75 |
| 2026-11 | `P1-2026-11-30-6836` | P1 | NIFTY | `NIFTY26D0825850PE` | SELL | 65 | 2026-12-08 | OPEN | ₹4127.50 |

## 4. Top 15 Most Frequent Event Log Message Patterns

Total events across all 3 months: **336** (`41` unique normalized patterns).

| Rank | Count | Share % | Normalized Pattern | Sample Message |
| ---: | ---: | ---: | :--- | :--- |
| 1 | 119 | 35.4% | `[AI] [replay] Regime TRENDING (conviction <N>%, risk <N>x) — Scanner active` | [replay] Regime TRENDING (conviction 74%, risk 1.0x) — Scanner active |
| 2 | 116 | 34.5% | `[AI] [replay] Regime RANGE_BOUND (conviction <N>%, risk <N>x) — Scanner active` | [replay] Regime RANGE_BOUND (conviction 78%, risk 1.0x) — Scanner active |
| 3 | 11 | 3.3% | `[ENGINE] [replay] Expiry rolled from <DATE> → <DATE> (mode=auto_roll, DTE=<N>).` | [replay] Expiry rolled from 2026-10-06 → 2026-10-13 (mode=auto_roll, DTE=8). |
| 4 | 8 | 2.4% | `[ORDER] [replay] CLOSED <OPT> @ ₹<N> \| Net ₹<N> (LEG_SL)` | [replay] CLOSED RELIANCE26OCT1180PE @ ₹7.10 \| Net ₹-4357.23 (LEG_SL) |
| 5 | 7 | 2.1% | `[RISK] [replay] Re-entry cooldown active (~14m left after last exit).` | [replay] Re-entry cooldown active (~14m left after last exit). |
| 6 | 6 | 1.8% | `[AI] [replay] Regime VOLATILITY_EXPANSION (conviction <N>%, risk <N>x) — Scanner active` | [replay] Regime VOLATILITY_EXPANSION (conviction 76%, risk 0.5x) — Scanner active |
| 7 | 4 | 1.2% | `[ORDER] [replay] CLOSED <OPT> @ ₹<N> \| Net ₹<N> (DELIVERY_CUTOFF)` | [replay] CLOSED SBIN26OCT950PE @ ₹0.80 \| Net ₹10615.24 (DELIVERY_CUTOFF) |
| 8 | 4 | 1.2% | `[ORDER] [replay] DRY_FILLED BUY <N> <OPT> @ ₹<N> (P2_LONG_PHX8_CE • charges ₹<N>)` | [replay] DRY_FILLED BUY 500 RELIANCE26OCT1180CE @ ₹20.80 (P2_LONG_PHX8_CE • charges ₹28.28) |
| 9 | 4 | 1.2% | `[ORDER] [replay] DRY_FILLED BUY <N> <OPT> @ ₹<N> (P2_LONG_PHX8_PE • charges ₹<N>)` | [replay] DRY_FILLED BUY 500 RELIANCE26OCT1180PE @ ₹15.70 (P2_LONG_PHX8_PE • charges ₹27.14) |
| 10 | 4 | 1.2% | `[PHOENIX] [replay] Deferred Phoenix R2 (SBIN P2): max_concurrent_baskets reached (<N>/<N>) (retry in 15m)` | [replay] Deferred Phoenix R2 (SBIN P2): max_concurrent_baskets reached (1/1) (retry in 15m) |
| 11 | 3 | 0.9% | `[ENGINE] Started Universe Replay <DATE> → <DATE> (<N> symbols, <N> real Kite, AI=mock, speed=Max).` | Started Universe Replay 2026-10-01 → 2026-10-30 (10 symbols, 10 real Kite, AI=mock, speed=Max). |
| 12 | 3 | 0.9% | `[ENGINE] [replay] P2 MFE Profit-Floor Lock armed (+<N>% peak hit) — locking +<N>% floor on <GRP>.` | [replay] P2 MFE Profit-Floor Lock armed (+45% peak hit) — locking +2% floor on P2-2026-10-01-6. |
| 13 | 3 | 0.9% | `[ORDER] [replay] DRY_FILLED BUY <N> <OPT> @ ₹<N> (P5_CFG120251_CE_<N>PCT • charges ₹<N>)` | [replay] DRY_FILLED BUY 475 BHARTIARTL26NOV1920CE @ ₹41.50 (P5_CFG120251_CE_3.86PCT • charges ₹32.48) |
| 14 | 3 | 0.9% | `[ORDER] [replay] DRY_FILLED BUY <N> <OPT> @ ₹<N> (P5_CFG120251_PE_<N>PCT • charges ₹<N>)` | [replay] DRY_FILLED BUY 475 BHARTIARTL26NOV1920PE @ ₹33.60 (P5_CFG120251_PE_3.86PCT • charges ₹30.79) |
| 15 | 3 | 0.9% | `[ORDER] [replay] DRY_FILLED SELL <N> <OPT> @ ₹<N> (P1_7DTE_SHORT_CE • charges ₹<N>)` | [replay] DRY_FILLED SELL 65 NIFTY26NOV25350CE @ ₹213.85 (P1_7DTE_SHORT_CE • charges ₹50.44) |

## 5. Phoenix Cycle Outcomes

- **Cycles Opened:** `4`
- **Total Recovery Rounds Triggered:** `1`
- **Recovered (`RECOVERED`):** `0`
- **Closed Profit (`CLOSED_PROFIT`):** `2`
- **Exhausted (`EXHAUSTED`):** `0`
- **Still Waiting / Open (`WAITING_NEXT_DTE` / `BASE_OPEN` / `RECOVERY_OPEN`):** `1` / `0` / `0`

| Month | Cycle ID | Strategy | Underlying | Status | Round / Planned / Orig | Cum Loss | Budget Max | Last Expiry |
| :--- | :--- | :--- | :--- | :--- | :--- | ---: | ---: | :--- |
| 2026-10 | `CYC-P2-2026-10-01-6` | P2 | RELIANCE | `CLOSED_BREAKEVEN` | 0 / 3 / 8 | ₹37.33 | ₹18193.75 | 2026-10-27 |
| 2026-10 | `CYC-P2-2026-10-08-1540` | P2 | SBIN | `WAITING_NEXT_DTE` | 1 / 3 / 8 | ₹13103.24 | ₹19410.94 | 2026-10-27 |
| 2026-11 | `CYC-P2-2026-11-02-6` | P2 | HDFCBANK | `CLOSED_PROFIT` | 0 / 5 / 8 | ₹0.00 | ₹21661.25 | 2026-11-23 |
| 2026-12 | `CYC-P2-2026-12-14-3391` | P2 | LT | `CLOSED_PROFIT` | 0 / 3 / 8 | ₹0.00 | ₹19202.09 | 2026-12-29 |

## 6. Throughput vs. Drawdown Comparison (`max_concurrent_baskets=1` vs `2`)

Concurrency comparison (3-mo total): `max_concurrent_baskets=1` → 9 baskets, Net ₹50771.02, Worst-Mo MaxDD ₹38536.08, 336 events | `max_concurrent_baskets=2` → 34 baskets, Net ₹54687.81, Worst-Mo MaxDD ₹73821.23, 1217 events
