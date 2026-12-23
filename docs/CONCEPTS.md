# KiteEdge v2 Plain-English Concepts & Strategy Specs

Every technical term, trading concept, and **exact imported strategy parameter** from `Shreesha-Likucha-Dasa/trading-strategies`.

## 1. Platform & Safety Concepts

| Term | Plain-English Meaning |
| :--- | :--- |
| **Go Single Binary (`CGO_ENABLED=0`)** | Entire server + React 19 dashboard packed into one static binary (`kite-edge`). No Python or Node needed on your phone. |
| **Pure-Go SQLite (WAL)** | Reliable single-file DB (`data/trader.db`). Write-Ahead Logging lets reads and writes run safely together. |
| **Android DNS Tunnel Proxy** | Static `musl` Linux binaries (like `kite`) expect `/etc/resolv.conf`, which Android omits. `internal/netutil/dns_proxy.go` runs a loopback-only HTTP `CONNECT` proxy backed by Go's Android DNS resolver (zero TLS interception). |
| **Tailscale `tsnet`** | Encrypted HTTPS networking compiled inside `kite-edge` — remote access without port forwarding or installing a VPN app. |
| **Dual-Lock Dry-Run** | `--confirm` is NEVER passed unless **both** `--unsafe-live` AND `allow_live=true` are set. |
| **5-Level Depth & LTP Deviation Guard** | Checks top-of-book Bid-Ask spread %, cumulative L1–L3 quantity, and sweep price deviation vs LTP before placing a `0.05`-tick capped `LIMIT` entry. |
| **Chasing Marketable LIMIT Exit** | Closes **short buybacks strictly before long protective wings**, stepping `±1% → ±3% → ±6% → ±10%` via `orders modify` on the same `order_id` (max 25 modifies, clamped to `±25%` LTP). Never closes a leg in SQLite until confirmed — raises `EXIT_PENDING_MANUAL` if liquidity vanishes. |
| **NSE Expiry Calendar** | `NIFTY` = weekly Tuesday expiries. `BANKNIFTY` and all NIFTY 50 stocks = **monthly (last Tuesday of the month)** only. |
| **Physical Delivery Cutoffs (`E-N`)** | Trading days remaining until expiry. **Stock Longs** exit by **`E-4 15:15 IST`** (before Zerodha's staggered delivery margin ramp: `10%` E-4 → `25%` E-3 → `45%` E-2 → `25%` E-1 → `50%` expiry). **Stock Shorts** are exempt from `E-4..E-2`: new entries stop after `E-2 14:30 IST`, force exit at **`E-1 15:15 IST`**. Indices are cash-settled. |
| **Phoenix Pre-Flight Budgeter** | Reserves `PeakMargin(R rounds) + Sum(PlannedSL_Loss for rounds 1..R-1) + 15% buffer`. Auto-downscales rounds (`8R→6R→5R→4R→3R→2R` / `4R→3R→2R`) or lots down to `1` to fit available funds and `phoenix_max_cycle_loss_inr` (default `₹30,000`, separate from intraday `max_daily_loss_inr`) — **never** distorts stop-loss %. Round-0 `BASE_OPEN` is persisted only after fill confirmation; exits with loss `< phoenix_min_trigger_loss_inr` (`₹500`) close as `CLOSED_BREAKEVEN`. |
| **Unified Margin & Post-April-2026 Charges** | `risk.EstimateStrategyMargin` keeps Scanner and Engine aligned (`P1` `14%` idx / `18%` stock; `P4` `11%` idx / `14%` stock). `max_single_debit_pct` (`20%`) caps any long debit basket. Local charges use post-April 1, 2026 NSE options rates (`0.15%` rounded sell STT, `0.03553%` exchange txn). |
| **Auto-Scan All 52 & Universe Replay** | Default UI sweeps all `52` NIFTY 50 + Index underlyings automatically with no mandatory symbol picker (`Single Symbol Override` hides/shows the dropdown). `UniverseReplayFeed` steps multiple symbols synchronously on one `VirtualClock` (`replay_scope: "universe"`), reporting per-symbol provenance (`universe_sources`). |
| **Per-Group Exits & Partial-Fill Rollback** | Open legs are grouped by `(Strategy, Underlying)` so stock delivery cutoffs (`E-4` Long / `E-1` Short) use each leg's real snapshot even while primary feed is `NIFTY`. Multi-leg partial fills immediately square off filled orphan leg(s) (`PARTIAL_ENTRY_ROLLBACK`) and clean up uncompleted Round-0 Phoenix cycles. |
| **VirtualClock Determinism** | `strategy/`, `risk/`, `feed/`, and `scanner/` never call `time.Now()`. Live, Replay, and Stress execute the exact same deterministic code paths. |

## 2. Exact Parameters Imported from `trading-strategies`

| ID | Source Preset / File | Side & Legs | Entry Timing | Stop Loss | Target / Lock | Recovery (Phoenix) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **`P1`** | `dte7_atm_pt40` (`backtester_v2.py`) | Short ATM Straddle (`CE+PE`) | Stocks `4–7` TD · `NIFTY` `3–6` TD · `BANKNIFTY` `3–7` TD | Per-leg `entry + 0.75 × Y` (`Y = min(CE, PE)`, `move_to_cost=false`) | Combined **`+40.0%`** of `CE+PE` credit (true basket P&L) | None |
| **`P2`** | `long_phoenix_8` (`backtester_v3.py`) | Long ATM Straddle (`CE+PE`) | Day-1 / Non-7-DTE (`td > 7` on stocks) | Per-leg `max(0.05, entry - 0.50 × Y)` | No PT; **MFE Lock:** peak `>= +45.0%` → `+2.0%` floor (full debit + Leg 1 realized) | Up to **`8R`** if loss `>= ₹500` (cooldown respected): R1 `35%` PT cap `3×`; R2–8 `40%` PT cap `5×` |
| **`P3`** | `ce_long_7d_sl40_phx4` (`single_leg_v3_1.py`) | Long ATM `CE` | Stocks `5–7` TD · `NIFTY` `3–6` TD · `BANKNIFTY` `3–7` TD | **`40.0%`** (`entry × 0.60`) | None (expiry / `E-4`) | Up to **`4R`** `OTM+1` Short `CE` |
| **`P4`** | `ce_short_7d_sl40_phx4` (`single_leg_v3_1.py`) | Short ATM `CE` | Stocks `4–7` TD · `NIFTY` `3–6` TD · `BANKNIFTY` `3–7` TD | **`40.0%`** (`entry × 1.40`) | None (expiry / `E-1`) | Up to **`4R`** `OTM+1` Short `CE` |
| **`P5`** | `cfg_120251_dte20_cheap_pt15_d10` (`backtester_v3_2.py`) | Long ATM Straddle (`CE+PE`) | `DTE-20` (`16–24` TD window; no `min(20)` clamp) | **`35%` default** catastrophe SL (`p5_comb_sl_pct`, checked **before** PT; `0` = off) | **`+15.0%`** combined debit; cost gate **`[2.0%, 4.0%]`**; `max_single_debit_pct` `20%` | Exits at **`10-DTE`** |
| **`S1`** | Legacy KiteEdge Iron Fly | Short ATM + Long wings | `09:20–14:45` | Leg SL + persisted `GroupNetCredit` combined SL | Persisted `GroupNetCredit` combined target | None |
| **`S2`** | Legacy KiteEdge Long Straddle | Long ATM (`CE+PE`) | ORB breakout / VIX `+8%` | Hard combined SL + time-stop | True combined `GroupPeakMTM` trailing lock | None |
| **`S3`** | Legacy KiteEdge Spread | Bull Put / Bear Call | ORB + VWAP aligned | Leg SL + persisted `GroupNetCredit` combined SL | Persisted `GroupNetCredit` combined target | None |
