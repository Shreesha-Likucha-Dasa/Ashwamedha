# KiteEdge v2 (`Ashwamedha`) — Owner's Guide & Settings Manual

**KiteEdge v2** is a self-hosted, **Dry-Run-by-default** options engine and mobile-friendly dashboard that runs on your laptop or an old Android phone (no root, no Termux). Built with **Go (`CGO_ENABLED=0`)**, **pure-Go SQLite (WAL)**, **React 19 + Tailwind v4 PWA**, official **Zerodha Kite CLI**, embedded **Tailscale `tsnet`**, and optional **Gemini / Claude** macro regime checks.

> **Out-of-the-Box Ready:** A fresh install (on laptop or Android) starts pre-configured with our verified **Mix 1 + Preset B-NC** defaults (`₹12.5L` non-compounded capital, `4` max baskets, `NRML` positional mode, calm `09:25 / 12:30 / 15:05 IST` checkpoints, `P1–P5` enabled, legacy `S1–S3` off, **Dry-Run locked**). You do **not** need to edit Settings on first launch — just log into Kite CLI via the header pill.

---

## 1. Zero-Config Quick Start (Laptop & Android)

### Laptop (1 Command)
```bash
./scripts/run-local.sh
```
Open **http://127.0.0.1:8080** and enter the printed **Access PIN** *(5 wrong PINs from an IP trigger a 15-minute HTTP `429` lockout).*

### Old Android Phone (1 Command, No Root / No Termux)
1. Connect via USB, enable **USB debugging**, and confirm:
   ```bash
   adb devices   # must show "<serial>   device"
   ```
2. Deploy:
   ```bash
   # Home Wi-Fi + USB only:
   ./scripts/deploy-android.sh --local

   # Private remote HTTPS anywhere via Tailscale (recommended):
   TS_AUTHKEY=tskey-auth-YOUR-KEY ./scripts/deploy-android.sh --tailscale

   # Optional public HTTPS via Tailscale Funnel:
   TS_AUTHKEY=tskey-auth-YOUR-KEY ./scripts/deploy-android.sh --public
   ```
   *(The built-in loopback DNS `CONNECT` proxy lets the static musl `kite` binary reach Zerodha on Android without `/etc/resolv.conf`. Existing `/data/local/tmp/kite-edge/data/` is preserved across upgrades.)*
3. Stop anytime:
   ```bash
   ./scripts/deploy-android.sh --stop
   ```

> **Upgrading an existing install?** If you already have an older `data/settings.json`, open **Settings → Reset to Recommended Defaults (₹12.5L Mix 1)**. It adopts all Mix 1 + Preset B-NC defaults in 1 click while **keeping your Gemini/Claude API keys and `bhavcopy_dir` intact** and forcing `allow_live: false`.

### Daily Morning Routine (After `06:00 IST`)
- **One active Kite CLI session per account:** Zerodha invalidates tokens every morning around `06:00 IST`, and logging into Kite CLI on a second device replaces the token on the first. Keep only one active KiteEdge session running against the same Zerodha user ID.
- **Morning Login:** Any `kite_config.json` modified before today's `06:00 IST` (or returning `session expired` / `TokenException`) is flagged automatically. Live polling pauses after **1** warning (zero retry spam) and resumes automatically as soon as you refresh login via the top-right **Kite Session** pill → **Guided Mode** (or **Terminal Fallback**) → **Run Doctor**.
- **What Happens Automatically Each NSE Trading Day (`09:15–15:45 IST`, Mon–Fri, excluding NSE holidays):**
  - **`09:25 IST` (Morning Sync):** Reconciles broker positions + standing Zerodha GTTs (`kite --json orders list` & `gtt list`), syncs any overnight filled GTT exits, detects gap-through unfilled exit orders, re-arms cancelled/rejected GTTs, and checks Profit Targets + Kill Switch (mid-day leg SLs stay quiet when `eval_sl_eod_only: true`).
  - **`12:30 IST` (Mid-Day Check):** Re-syncs GTTs, checks Profit Targets and Hard Kill Switch, and sleeps cleanly between checkpoints.
  - **`15:05 IST` (EOD Decision):** Runs the full 2-stage NIFTY 50 Scanner, evaluates fresh entries, leg SLs, MFE locks, Phoenix recoveries, and `E-4` / `E-1` physical delivery exits on settled pre-close prices (25 minutes before `15:30 IST` cash close).
  - **After `15:45 IST`, weekends & NSE holidays:** Sleeps with **zero API calls**. Click **Check Now** on **Overview** anytime for an on-demand refresh.

---

## 2. Three Isolated Practice Rooms

```text
┌───────────────────────────┐  ┌───────────────────────────┐  ┌───────────────────────────┐
│   1. LIVE DRY-RUN ROOM    │  │      2. REPLAY ROOM       │  │   3. STRESS LAB ROOM      │
│ Real Zerodha quotes +     │  │ Real NSE Bhavcopy OHLC    │  │ 5 extreme test shocks     │
│ 5-level depth (<=1 req/s) │  │ (default when detected)   │  │ Crash / VIX / Chop /      │
│ Previews orders --dry-run │  │ or Kite 1-min candles     │  │ AI 503 / Illiquid Exit    │
│ NO real money ever spent  │  │ on a shared VirtualClock  │  │ Proves every safety lock  │
└───────────────────────────┘  └───────────────────────────┘  └───────────────────────────┘
```

P&L, positions, orders, equity curve, AI timeline, event logs, Phoenix cycles, and Kill Switch locks are strictly isolated per room. Replay or Stress losses **never** touch Live Dry-Run.

- **2-Stage NIFTY 50 Auto-Scanner (default ON):** Sweeps `NIFTY`, `BANKNIFTY`, and all 50 NIFTY 50 stocks (`52` entries) in 2 batched rate-limit-safe calls (`<= 450` symbols, `<= 1 req/sec`). No symbol picker is required — enable **Single Symbol Override** only if you want to lock onto one stock/index.
- **No Forced Trades:** Nothing enters if composite score `< min_scanner_score` (`68/100`); KiteEdge stands aside in `S0` Cash. If candidate `#1` fails depth, margin, or entry timeout (`20s`), it automatically falls back to `#2`.
- **Per-Symbol Safety:** Every open leg is marked-to-market and checked against its **own** underlying's snapshot (`IsStock`, `Spot`, `Expiry`, `TradingDTE`) so stock physical delivery cutoffs fire accurately across concurrent positions.

---

## 3. How the Playbook Works (`P1–P5`, `S0`, Legacy `S1–S3`)

Primary strategies `P1–P5` are ported from [`Shreesha-Likucha-Dasa/trading-strategies`](https://github.com/Shreesha-Likucha-Dasa/trading-strategies) and verified against real 2026 UDiFF NSE F&O Bhavcopy data (`2026-01-01` → `2026-12-21`):

| ID | Default | Plain-English Summary | Entry Timing | Stop-Loss & Profit Target | Phoenix Recovery & Standing GTT | 2026 Pure Parity |
| :--- | :---: | :--- | :--- | :--- | :--- | :---: |
| **`P1`** | ON | **Short ATM Straddle** — sells ATM Call + Put to collect time decay | Exact **`7-DTE`** (monthly expiry) | Leg SL `entry + 0.75×Y` (`Y = min(CE, PE)`); combined **`+40%` PT** | No Phoenix. Standing GTT SL on both short legs; stock shorts exit `E-1 15:15` | **99.98%** *(Jan–Nov)* |
| **`P2`** | ON | **Long Straddle + Phoenix-8** — buys ATM Call + Put on Day 1 for big monthly swings | **1st trading day** of each calendar month | Leg SL `entry - 0.50×Y`. **MFE Lock:** at `+45%` peak, tightens surviving leg SL to lock `+2%` floor | On loss `>= ₹500`: up to **8R** `OTM+1` short strangle (`±3.0%` 7D trend filter, `rec_mtc=true`). Standing GTT SL + modify on MFE | **97.39%** *(Jan–Dec)* |
| **`P3`** | ON | **Long ATM Call + Phoenix-4R** — directional upside play with recovery | Exact **`7-DTE`** (monthly expiry) | Single-leg **`40%` SL** | On loss `>= ₹500`: up to **4R** `OTM+1` Short CE (`R1` same-exp `35%` PT, next-exp/`R2–4` `40%` PT, `75%` SL, `3×` cap). Standing GTT SL | **99.59%** *(Jan–Nov)* |
| **`P4`** | ON | **Short ATM Call + Phoenix-4R** — collects Call decay, highest win rate | Exact **`7-DTE`** (monthly expiry) | Single-leg **`40%` SL** | Exempt from `E-4..E-2` ramp (`E-1 15:15` exit). Up to **4R** `OTM+1` Short CE. Standing GTT SL | **98.89%** *(Jan–Nov)* |
| **`P5`** | ON | **Cheap Long Straddle (`CFG_120251`)** — buys mid-month cheap volatility | Exact **`20-DTE`** only if `(CE+PE)/Spot` is **`2.0%–4.0%`**, leg vol `>= 20`, not banned | Default **`0%` SL** (exact parity; optional catastrophe SL in Settings), **`+15%` PT**, exits at **`10-DTE`** | No Phoenix. Adds GTT preview when `p5_comb_sl_pct > 0` | **100.00%** *(Jan–Nov)* |
| **`S0`** | ON *(locked)* | **Cash / Stand Aside** — protective idle state | Hazard, AI outage, or score `< 68` | Blocks new entries only | Existing GTTs, SLs, and Kill Switch stay active | — |
| **`S1–S3`** | **OFF** | **Legacy Intraday/A-B Pool** (`S1` Iron Fly, `S2` Long Straddle, `S3` Directional Spread) | Opt-in in Settings for A/B testing | Configurable leg/combined rules | Disabled out of the box so legacy trades don't steal slots from `P1–P5` | — |

### Why Mix 1 (`P4 > P3 > P1` + Keeping `P5` ON) Won the 2026 Benchmark
In our 4-way **Preset B-NC** comparison (`₹12.5L`, non-compounded, `4` max baskets, `base_lots=1`, `30%` Phoenix reserve, `₹0.50` adverse slippage, exact 2026 Zerodha charges, `E-4`/`E-1` delivery cutoffs):
- **Priority (`P4 > P3 > P1` on `7-DTE`):** Previously `P1` starved `P4` (`0` trades) while using ~2× the margin. Re-ranking `P4=82`, `P3=76`, `P1=70` in `internal/scanner/scanner.go` unlocked `P4` (`9` trades, `100%` WR, `+₹1,06,782`). *(In live scanning, bullish `7-DTE` setups add `+12` to `P3`, letting `P3` outrank `P4`.)*
- **Why keep `P5` ON:** Even with `-₹8,882` standalone P&L inside Mix 1, `P5` acted as a mid-month `20-DTE` slot-timing spacer, stopping Day-1 `P2` from filling `34/35` slots and lifting annual results from `₹8.84L` (`8/12` green) to **`₹10.08L` (`10/12` green)** while cutting peak margin by `₹1.40L` vs the older baseline.
- **Headline Mix 1 (Jan–Dec 2026):** **₹10,07,722.67** net P&L (**80.6% ROI**) · **73.1%** win rate · **₹52,680.13 (4.2%)** Max DD · **₹10,50,553.77** peak combined margin · **`₹2,42,381.25`** peak option-buy cash outlay · **10/12 green months** (only July & October red; December flipped green to `+₹7,869`).

*(Full trade-by-trade diffs, waterfalls, and monthly comparisons live in `parity_gap_report.md` and [docs/CONCEPTS.md](docs/CONCEPTS.md).)*

---

## 4. Complete Plain-English Settings Reference (`data/settings.json`)

Every knob below is safe to experiment with. Defaults match `config.DefaultSettings()`. Settings marked *(JSON only)* are edited directly in `data/settings.json`; all others are in the **Settings** tab.

### Capital, Sizing & Margin
| Setting | Default | What It Does (Plain English) | How to Tune / Safe Range |
| :--- | :--- | :--- | :--- |
| `margin_capital_inr` | `1250000` | Deployable capital budget (`₹12.5L`) for margin checks, debit caps, and equity % stats. | Keep `~₹2L` below total funded Zerodha balance as a cash/SPAN buffer. |
| `compound_profits_for_margin` | `false` | When `false`, profits never expand deployable margin above `margin_capital_inr`, making monthly withdrawals safe (drawdowns still shrink margin). | Keep `false` for regular monthly income; set `true` only if reinvesting profits. |
| `max_concurrent_baskets` | `4` | Max open strategy baskets across different stocks/indices at the same time. | `1–6`. Lower (`2–3`) reduces margin & risk on `₹10L`; `5` suits `₹15L`. |
| `base_lots` | `1` | Lots per fresh strategy entry. | Start at `1` to diversify across stocks instead of concentrating risk. |
| `max_lots` | `4` | Hard ceiling on lots per order inside the pre-trade risk guard. | `base_lots–50`. Raise only when intentionally scaling account size. |
| `phoenix_reserve_pct` | `30.0` | Share of equity held back exclusively for active Phoenix recovery rounds and MTM cushions. | `0–60%`. Lower (`20%`) allows more Round-0 entries but raises recovery-skip risk. |
| `max_single_debit_pct` | `20.0` | Blocks any single long debit basket (`P2`/`P3`/`P5`/`S2`) costing more than this % of equity (`₹2.5L` on `₹12.5L`). | `1–100%`. Lower (`15%`) avoids oversized `BANKNIFTY` buys on smaller accounts. |

### Risk, Kill Switch & Delivery Safety
| Setting | Default | What It Does (Plain English) | How to Tune / Safe Range |
| :--- | :--- | :--- | :--- |
| `nrml_max_daily_loss_inr` | `45000` | Hard Daily MTM Kill Switch limit for positional **`NRML`** trading. Uses loss below entry cost so giving back part of an overnight profit never triggers a false kill. | Roughly `3–4%` of `margin_capital_inr` (`₹35k` at `₹10L`, `₹50k` at `₹15L`). |
| `max_daily_loss_inr` | `15000` | Hard Daily MTM Kill Switch limit for intraday **`MIS`** trading. | Used only if switching product to `MIS`. |
| `delivery_cutoffs_enabled` | `true` *(JSON only)* | Enforces NSE physical delivery exit cutoffs on stock options (cash-settled indices unaffected). | Always keep `true` in live/dry-run. Set `false` only in research parity runs. |
| `stock_long_exit_e_day` | `4` | Blocks new stock long entries at `<= E-4` and force-exits open stock longs at `E-4 15:15 IST` before staggered delivery margins ramp. | `0–10`. Leave at `4` for Zerodha safety. |
| `stock_short_exit_e_day` | `1` | Stock shorts are exempt from `E-4..E-2` ramp; force-exits at `E-1 15:15 IST` (new entries blocked after `E-2 14:30`). | `0–5`. Leave at `1` unless intentionally managing physical delivery. |
| `index_min_dte_exit` | `1` | Force-exits cash-settled index positions when DTE reaches this threshold. | `0–2`. `1` avoids expiry-day gamma pins. |
| `nrml_min_dte_exit` | `1` | Legacy `S1–S3` / auto-roll minimum DTE floor for `NRML`. | `>= 0`. Usually keep matching `index_min_dte_exit`. |
| `expiry_mode` | `"auto_roll"` | Picks contract expiry (`auto_roll`, `nearest`, or `next`) for non-fixed-DTE paths. | Leave `"auto_roll"`; `P1–P4` follow `use_monthly_expiry_for_p1_p4`. |
| `slippage_pts` | `0.5` | Adverse fill buffer (₹/unit) applied in simulations to model real bid-ask drag. | `0.5` realistic, `0` only for pure backtest parity checks. |
| `fno_ban_list` | `[]` | Comma-separated F&O banned stocks blocked from fresh entries. | Update when NSE places stocks in F&O ban (auto-loaded from CSV in Bhavcopy replay). |
| `max_daily_orders` | `24` | Hard daily order cap inside pre-trade `RiskGuard`. | Raise only if running many baskets with frequent adjustments. |
| `max_entries_per_day` | `2` | Maximum new trade groups allowed per trading day. | `1–20`. Prevents churn in choppy sessions. |
| `reentry_cooldown_min` | `15` | Minimum wait after closing a trade before entering again (also guards Phoenix `R1`). | `0–180` min. Keeps orders calm after stop-outs. |

### Strategy & Phoenix Tuning
| Setting | Default | What It Does (Plain English) | How to Tune / Safe Range |
| :--- | :--- | :--- | :--- |
| `enabled_strategies` | `P1–P5`, `S0`: `true`; `S1–S3`: `false` | Controls which strategies the scanner and AI supervisor may trade. | Mix 1 is preloaded. Disable `P5` only if you want fewer mid-month trades (`8/12` vs `10/12` green in 2026). `S0` stays locked ON. |
| `use_monthly_expiry_for_p1_p4` | `true` *(JSON only)* | Uses monthly expiry for all symbols (including `NIFTY`) in `P1–P4` for exact Straddle Lab parity. | Keep `true` for verified parity; `false` switches `NIFTY` to weekly expiries. |
| `phoenix_max_cycle_loss_inr` | `100000` | Dedicated multi-week cycle risk cap for `P2`/`P3`/`P4` Phoenix budgeting, separate from single-day Kill Switch. | `~8%` of capital (`₹85k` on `₹10L`, `₹1.2L` on `₹15L`). Auto-downscales rounds instead of widening SLs. |
| `phoenix_min_rounds` | `2` | Minimum affordable Phoenix recovery rounds required before entering Round 0. | `1–8`. Raising this skips cycles when capital is tight. |
| `phoenix_min_trigger_loss_inr` | `500` | Skips recovery on tiny near-breakeven exits below this net loss (marks `CLOSED_BREAKEVEN`). | `0` = pure parity (recover any `< ₹0` loss); `₹500–₹1,000` avoids brokerage-churn recoveries. |
| `p5_cost_pct_min` / `p5_cost_pct_max` | `2.0` / `4.0` | Allowed `(CE + PE) / Spot` premium band (%) for `P5` (`CFG_120251`). | Narrowing trims trades; widening invites expensive high-IV straddles. |
| `p5_comb_sl_pct` | `0.0` | Combined catastrophe stop-loss (%) for `P5`, checked before PT. **`0.0` = no SL (exact `CFG_120251` parity).** | `0–100%`. Set `35` if you prefer a hard catastrophe cap on long `P5` baskets. |
| `p5_min_leg_volume` | `20` | Minimum traded volume on both ATM CE and PE before `P5` can enter. | Raise (e.g., `100+`) in live trading to prefer extra-liquid strikes. |
| `min_scanner_score` | `68` | Minimum `0–100` composite score required to open a trade; otherwise stays in `S0` Cash. | `0–100`. Higher (`75+`) = fewer, pickier trades; lower = more frequent entries. |

*(Legacy `S1–S3` controls — `leg_stop_loss_pct` `0.28`, `combined_target_pct` `0.45`, `combined_stop_pct` `0.35`, `s1_wing_steps` `4`, `s2_time_stop_min` `90`, `s2_trail_activate_pct` `0.20`, `s2_trail_lock_pct` `0.55`, `s2_combined_stop_pct` `0.22`, `s3_short_offset_steps` `1`, `s3_hedge_offset_steps` `3` — only apply if you turn `S1–S3` back ON.)*

### Cadence, Execution & Liquidity
| Setting | Default | What It Does (Plain English) | How to Tune / Safe Range |
| :--- | :--- | :--- | :--- |
| `live_cadence_mode` | `"scheduled"` | `"scheduled"` checks only at calm IST checkpoints; `"continuous"` polls every few seconds. | Keep `"scheduled"` for positional `NRML` (`P1–P5`); use `"continuous"` only for intraday testing. |
| `scheduled_checkpoints_ist` | `["09:25", "12:30", "15:05"]` | Times (IST) when scheduled mode wakes up, reconciles GTTs, and runs checks. | Comma-separated `HH:MM` in Settings UI. Active window is `09:15–15:45 IST` (NSE F&O hours). |
| `eod_decision_hhmm` | `"15:05"` | Time when full Scanner + Entry + leg SL + MFE + Phoenix + delivery decisions execute. | Keep `15:00–15:15` so exits have 15–30 min of liquidity before `15:30 IST`. |
| `eval_sl_eod_only` | `true` | Suppresses leg-SL whipsaw at mid-day checkpoints (`09:25`, `12:30`) for `NRML`; broker GTTs & Kill Switch still protect intraday. | Keep `true` for Straddle Lab parity on positional trades. |
| `entry_start_hhmm` | `"09:20"` | Blocks fresh entries (including Phoenix recoveries) before this IST time to skip opening auction noise. | Leave `09:20` (exempt in Stress lab scenarios). |
| `intraday_exit_hhmm` | `"15:15"` | Mandatory flat time for `MIS` intraday legs. | Applies only when product is `MIS`. |
| `scanner_enabled` | `true` | Sweeps all `52` NIFTY 50 + Index underlyings automatically (`false` = single symbol override). | Leave `true` for zero-selection operation. |
| `scanner_interval_min` | `5` | Minimum minutes between scanner sweeps in continuous Live Dry-Run (`15` virtual min in Replay). | `1–60`. Ignored during scheduled sleep (runs once per EOD checkpoint). |
| `live_poll_interval_sec` | `5` | Quote polling interval when `live_cadence_mode` is `"continuous"`. | `3–30` sec (respects `<= 1 req/sec` Kite limits). |
| `max_spread_pct_index` / `max_spread_pct_stock` | `1.5` / `2.5` | Rejects entry if top-of-book `(Ask - Bid) / Mid` exceeds this %. | Lower for tighter execution; raise slightly only if stock books get skipped unfairly. |
| `max_cheap_spread_pts` | `0.25` | Tick-aware exception: when option LTP `< ₹15`, allows spreads up to `₹0.25` (e.g., 2 NSE `₹0.05` ticks). | `0.05–5.0`. Prevents mathematically impossible `%` blocks on cheap OTM options. |
| `min_option_ltp` | `1.50` | Rejects dead deep-OTM strikes priced below this rupee value. | `0.10–20`. Avoid dropping below `₹1.00`. |
| `max_ltp_dev_pct` | `2.0` | Rejects entry if L1–L3 full-quantity sweep price deviates from LTP beyond this %. | Caps entry `LIMIT` price safely to stop chasing thin spikes. |
| `entry_timeout_sec` | `20` | Cancels unfilled live `LIMIT` entry orders after this wait and falls back to candidate `#2`. | `3–120` sec. |
| `use_market_order_liquid_exit` | `false` | Allows `MARKET` (`--market-protection -1`) exits on liquid indices; stock options **always** use Marketable `LIMIT`. | Leave `false` for predictable capped chasing exits everywhere. |

### AI Supervisor & Replay Lab
| Setting | Default | What It Does (Plain English) | How to Tune / Safe Range |
| :--- | :--- | :--- | :--- |
| `ai_mode` | `"mock"` | `"mock"` = zero-cost deterministic regime classifier; `"live"` = real Gemini/Claude HTTP JSON calls. | Switch to `"live"` only after entering an API key; timeouts/503 always fail closed to `S0`. |
| `ai_provider` | `"gemini"` | Selects `"gemini"` (fast scans) or `"claude"` (deep audits) when `ai_mode: "live"`. | Models default to `gemini-2.5-flash` / `claude-sonnet-4-20250514`. |
| `ai_scan_interval_min` | `20` | Interval between async AI macro regime checks in continuous/replay loops. | `>= 5` min. AI never places orders directly. |
| `gemini_api_key` / `claude_api_key` | `""` | Stored locally in `data/settings.json` (masked in browser UI, preserved on preset reset). | Never committed to git (`data/` is `.gitignore`d). |
| `bhavcopy_dir` | `""` *(auto-detect)* | Optional folder containing UDiFF Bhavcopy archives (normalized `YYYY-MM-DD_*_fo_bhavcopy.zip` or raw `BhavCopy_NSE_FO_0_0_0_YYYYMMDD_F_0000.csv.zip`, searched recursively across `2026/`, `2027/`, etc.). | Checks `bhavcopy_dir`, then `KITEEDGE_BHAVCOPY_DIR`, then `../trading-strategies/nse_fo_bhavcopy`, then `<data_dir>/bhavcopy`. |
| `bhavcopy_auto_sync` | `true` | Automatically downloads missing NSE F&O Bhavcopy archives once per trading day after market close (never during `09:15–15:45 IST`, weekends, or NSE holidays; at most 1 retry `+60m`). | Toggle `false` on Android if you want to save mobile data or run offline. |
| `bhavcopy_sync_hhmm` | `"19:00"` | Post-market IST time to check NSE for today's published UDiFF archive. | Keep `"18:30"`–`"20:00"` IST (NSE typically publishes around 18:00–19:00 IST). |
| `bhavcopy_sync_lookback_days` | `7` | Missed calendar days scanned on each sync to fill weekday gaps automatically when laptop/phone was off. | `1–365`. Increase temporarily when backfilling a full month or year. |
| `bhavcopy_sync_fo_ban` | `true` | Fetches daily NSE `fo_secban.csv`, deduplicates into `<bhavcopy_dir>/fo_ban_history.csv`, and merges today's banned stocks at runtime. | Leave `true` so F&O ban checks stay fresh without editing `fno_ban_list` manually. |
| `bhavcopy_sync_url_template` | `https://nsearchives.nseindia.com/content/fo/BhavCopy_NSE_FO_0_0_0_{YYYYMMDD}_F_0000.csv.zip` | Download URL template supporting `{YYYY}`, `{MM}`, `{DD}`, and `{YYYYMMDD}`. | Override only if NSE changes archive URLs or when pointing at a local mirror. |
| `replay_auto_unlock_next_day` | `true` | In multi-day **Replay only**, lets the Kill Switch halt the breached day and auto-unlock next morning so long backtests finish. | **Never** affects Live Dry-Run or Stress. |

---

## 5. Zerodha Funding & Scaling Guide (`₹10L–₹15L`)

- **Recommended Funded Account (`₹14.5L` for default Preset B-NC):**
  - **Free Cash (~30–35%, e.g. `₹4.5L`):** Covers option buying (`P2`/`P3`/`P5`, peaking at **`₹2,42,381`** in 2026), intraday MTM settlements, and brokerage/taxes.
  - **Pledged Liquid ETF / `LIQUIDCASE` (~65–70%, e.g. `₹10L`):** Satisfies cash-equivalent SPAN collateral for short legs and Phoenix recovery rounds (peak combined margin stayed at **`₹10,50,554`** in Mix 1, leaving **`~₹3.99L` headroom** inside `₹14.5L`).
- **Why `compound_profits_for_margin: false` matters:** If you withdraw monthly profits to a bank account, compounding would silently size up positions against money you're about to pull out. With it `false`, deployable margin stays capped at `margin_capital_inr` (`₹12.5L`) while drawdowns still reduce available margin safely.
- **Scaling Table (Verified 2026 Reference):**

  | Account Budget | `margin_capital_inr` | `max_concurrent_baskets` | `nrml_max_daily_loss_inr` | `phoenix_max_cycle_loss_inr` | Notes |
  | :--- | ---: | :---: | ---: | ---: | :--- |
  | `₹12L` funded | `₹10,00,000` | `3` | `₹35,000` | `₹85,000` | Preset A (`+₹6.47L`, `8/12` green in 2026) |
  | **`₹14.5L` funded *(default)*** | **`₹12,50,000`** | **`4`** | **`₹45,000`** | **`₹1,00,000`** | **Mix 1 + Preset B-NC (`+₹10.08L`, `10/12` green)** |
  | `₹17.5L+` funded | `₹15,00,000` | `5` | `₹50,000` | `₹1,20,000` | Preset C (`+₹11.25L`, `8/12` green; compounded hit `₹19.07L` peak margin — keep non-compounded!) |

*(Both Scanner and Engine share `risk.EstimateStrategyMargin`, hold `phoenix_reserve_pct`, and calculate charges using `zerodha_charges.py` 2026 rates: `₹20`/order, `₹0` exit brokerage on worthless expiry `<= ₹0.05`, `0.15%` sell STT, `0.03503%` NSE txn + `0.0005%` IPFT, `₹10/cr` SEBI, `0.003%` buy stamp duty, `18%` GST.)*

---

## 6. Dry-Run vs. Live Mode Safety Checklist

**Dual-Lock Safety Gate:** `--confirm` is **never** appended to any `kite` write command (`orders place`, `orders modify`, `orders cancel`, `gtt place`, `gtt modify`) unless **both** gates are enabled simultaneously:
1. Startup CLI flag **`--unsafe-live`**
2. `data/settings.json` field **`"allow_live": true`** *(automatically forced back to `false` by the Reset button)*

**What `09:25 IST` GTT Reconciliation Does Automatically (Whenever Open `NRML` Legs Exist):**
- **Already `COMPLETE` on broker:** Syncs the real `AveragePrice` fill into SQLite (`GTT_SL_FILLED`) and updates Phoenix cycle state cleanly.
- **Triggered but unfilled / partial `OPEN` exit order (gap-through):** Hands the **existing broker `order_id`** directly to the chasing exit manager (`±1% → ±3% → ±6% → ±10%`, clamped inside `±25%` NSE LPP, `₹0.05` tick) with **zero duplicate `orders place`** calls. *(Read-only alert in Dry-Run; active modify/chase in live mode.)*
- **`rejected` / `disabled` / `cancelled` GTT:** Logs a `WARN` and re-arms the standing GTT at the leg's `StopLossPrice`.
- **Zero-liquidity freeze:** Never fakes a close in SQLite — marks `EXIT_PENDING_MANUAL`, logs `CRITICAL`, keeps Kill Switch locked, and shows the red manual-intervention banner.

**Before Ever Enabling Real Money Orders:**
- [ ] Run at least 2–4 weeks in **Live Dry-Run** verifying scheduled `09:25 / 12:30 / 15:05 IST` logs, morning login flow, and `Run Doctor`.
- [ ] Confirm Zerodha holds your intended **Free Cash + Pledged Liquid ETF** split with `~₹2L` cushion above `margin_capital_inr`.
- [ ] Confirm `delivery_cutoffs_enabled: true`, `compound_profits_for_margin: false`, and `allow_live: false` until ready.
- [ ] Run **Stress Lab** (`flash_crash`, `vix_surge`, `whipsaw_chop`, `ai_outage`, `illiquid_exit`) once to verify every circuit breaker and manual banner works.
- [ ] Download a `.tar.gz` backup from **Settings** before flipping both gates.

---

## 7. Backup, Restore, Flags & API Reference

### Backup & Portability
100% of state lives inside one folder (`./data` on laptop, `/data/local/tmp/kite-edge/data/` on Android).
- **Dashboard:** **Settings → Export Full Backup (`.tar.gz`)** / **Import Restore** *(safely stops engine, closes SQLite, removes stale `-wal`/`-shm`, swaps atomically from a staging dir, reopens SQLite, and reloads `settings.json` + `access_pin`).*
- **CLI:**
  ```bash
  ./bin/kite-edge export --data-dir ./data --out kite-edge-backup.tar.gz
  ./bin/kite-edge import --data-dir ./data --in kite-edge-backup.tar.gz
  ```

### CLI Flags, Subcommands & Env Vars
- **Flags:** `--data-dir`, `--local`, `--tailscale`, `--funnel`, `--hostname`, `--kite-bin`, `--mode`, `--ai`, `--replay-date`, `--scenario` (`flash_crash`, `vix_surge`, `whipsaw_chop`, `ai_outage`, `illiquid_exit`), `--set-pin`, `--print-pin`, `--unsafe-live`
- **Subcommands:** `export`, `import`
- **Env vars:** `KITE_CONFIG`, `KITEEDGE_PIN`, `KITEEDGE_HOSTNAME`, `KITEEDGE_DATA_DIR`, `KITEEDGE_PORT`, `KITEEDGE_FORCE_PROXY`, `KITEEDGE_BHAVCOPY_DIR`, `TS_AUTHKEY`, `ANDROID_SERIAL`, `SSL_CERT_FILE`, `SSL_CERT_DIR`

### Key HTTP / WebSocket Routes
- **Health & Auth:** `GET /api/healthz`, `POST /api/auth/verify`
- **State & Controls:** `GET /api/state`, `GET /api/ws`, `POST /api/live/check`, `POST /api/mode` (`replay_scope: "universe" | "single"`, `replay_source: "bhavcopy" | "candles"`, `symbols`), `POST /api/sim/control`, `POST /api/strategy/control`, `POST /api/underlying`
- **Bhavcopy Sync:** `GET /api/bhavcopy/status`, `POST /api/bhavcopy/sync` (`lookback_days`, `from_date`, `to_date`, `force`, `sync_fo_ban`; returns `409` when busy)
- **Scanner & Phoenix:** `GET /api/instruments`, `GET /api/scanner`, `POST /api/scanner/run`, `GET /api/phoenix`
- **Settings & Presets:** `GET/PUT /api/settings`, `POST /api/settings/preset` (`{"preset":"default"}` or `{"preset":"preset_b_12_5l"}`, keeps `allow_live: false`)
- **Kill Switch & AI:** `POST /api/kill-switch/trip`, `POST /api/kill-switch/reset`, `GET /api/ai/regimes?mode=`, `POST /api/ai/check`, `POST /api/ai/report`
- **Journal & Events:** `GET /api/journal?mode=`, `GET /api/events?mode=&category=&level=&q=&limit=&offset=`, `POST /api/events/clear`, `DELETE /api/events`, `GET /api/events/export`
- **Kite CLI:** `GET /api/kite/status`, `POST /api/kite/doctor`, `POST /api/kite/logout`, `POST /api/kite/reconcile`, `GET /api/kite/login-ws`
- **Backup & Reset:** `GET /api/system/export`, `POST /api/system/import`, `POST /api/system/clear`

### Build & Verify
```bash
cd web && npx tsc --noEmit && npm run build
go test -race ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o bin/kite-edge ./cmd/kite-edge
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o dist-bin/arm64/kite-edge ./cmd/kite-edge
```
