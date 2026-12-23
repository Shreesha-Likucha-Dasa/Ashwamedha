# KiteEdge v2 (`Ashwamedha`) — Simple Guide

**KiteEdge v2** is a self-hosted, Dry-Run-by-default options engine + mobile-friendly dashboard that runs on your laptop or an old Android phone (no root, no Termux). Built with **Go (`CGO_ENABLED=0`)**, **pure-Go SQLite (WAL)**, **React 19 + Tailwind v4 PWA**, official **Zerodha Kite CLI**, embedded **Tailscale `tsnet`**, and optional **Gemini / Claude** AI regime checks.

> **New to options or servers?** Every term is explained in everyday English below and in [docs/CONCEPTS.md](docs/CONCEPTS.md).

---

## 1. What Is KiteEdge v2? (30-Second Summary)

Think of KiteEdge as **3 completely isolated practice rooms** inside one app:

```text
┌───────────────────────────┐  ┌───────────────────────────┐  ┌───────────────────────────┐
│   1. LIVE DRY-RUN ROOM    │  │      2. REPLAY ROOM       │  │   3. STRESS LAB ROOM      │
│ Real Zerodha quotes +     │  │ Real past 1-min candles   │  │ 5 extreme test shocks     │
│ 5-level depth (<=1 req/s) │  │ (auto-cached in 55d chunks│  │ Crash / VIX / Chop /      │
│ Previews orders (--dry-run│  │  Accurate weekly/monthly  │  │ AI 503 / Illiquid Exit    │
│ NO real money ever spent) │  │  NSE expiry calendar)     │  │ Proves every safety lock  │
└───────────────────────────┘  └───────────────────────────┘  └───────────────────────────┘
```

**Strict Room Isolation:** P&L, positions, orders, equity curve, AI timeline, event logs, Phoenix cycles, and Kill Switch locks are all stored per room (`mode`). Replay or Stress losses **never** leak into Live Dry-Run.

**Core Safety Guarantees:**
- **Dual-Lock Dry-Run:** `--confirm` is NEVER appended unless **both** `--unsafe-live` (startup flag) AND `allow_live: true` (`data/settings.json`) are enabled.
- **No Phantom Positions:** If `orders place` returns an error, KiteEdge logs `REJECTED` with the exact error and **never** adds a fake open leg.
- **Zero LLM in Execution Loop:** Gemini/Claude never invoke `kite` write commands. Timeout / HTTP 503 / bad JSON fails closed to `S0` Cash while stop-losses and the Kill Switch keep running.
- **Margin-Safe Chasing Exits:** Square-offs **always** buy back short legs **before** selling protective long wings, chase via `orders modify` (`±1% → ±3% → ±6% → ±10%`, clamped to `±25%` LTP, `0.05` tick), and raise a loud red **`EXIT PENDING — MANUAL ACTION NEEDED`** banner instead of falsely closing a frozen leg.
- **Hard Daily MTM Kill Switch:** If daily MTM breaches `-max_daily_loss_inr`, all open legs square off and trading locks until human acknowledgment (with an optional replay-only next-day auto-unlock toggle).

---

## 2. How the 2-Stage NIFTY 50 Scanner Works

Instead of firing 50+ API calls per tick, KiteEdge scans **`NIFTY`, `BANKNIFTY`, and all 50 NIFTY 50 F&O stocks** (52 catalog entries: 2 indices + 50 stocks) in **2 rate-limit-safe calls** on a clean cadence (`scanner_interval_min`, default `5` min in Live Dry-Run / `15` virtual min in Replay):

1. **Stage 1 (Universe Sweep — 1 batched call):** Fetches spot quotes + `NSE:INDIA VIX` for the whole universe in one `kite --json market quote` call (`<= 450` symbols, `<= 1 req/sec`). Filters out `fno_ban_list` stocks and computes local trend, intraday compression, and `E-N` trading days to expiry.
2. **Stage 2 (Top-5 Depth & Capital Check — 1 batched call):** Picks the Top 5 underlyings, fetches their ATM CE/PE quotes + full **5-level order-book depth**, runs the **Liquidity Guard** + **Side-Aware Delivery Guard** + **Phoenix Pre-Flight Budgeter**, and scores every `(Underlying, Strategy)` pair `0–100`.
3. **No Forced Trades:** If nothing clears `min_scanner_score` (default `68/100`), KiteEdge stands aside cleanly in `S0` Cash. If `#1` fails depth/margin or times out on entry (`entry_timeout_sec`, default `20s`), it falls back to `#2`.
4. **Concurrency Cap:** `max_concurrent_baskets` defaults to **`1`** (`1–3`) so Phoenix recovery reserves are protected.

Switch anytime on **Overview** between **`Auto-Scan All 52`** (default — no symbol picker needed) and **`Single Symbol Override`** (dropdown revealed only when override is enabled).

**Multi-Symbol Safety Guarantees:**
- Every open leg is evaluated and marked-to-market using its **own** underlying's snapshot (`IsStock`, `Spot`, `Expiry`, `TradingDTE`, and live batched spot/option quotes) so stock physical delivery cutoffs (`E-4` Long, `E-1` Short) always fire accurately even when the primary feed is on `NIFTY`.
- Round-0 Phoenix cycles are persisted as `BASE_OPEN` only after entry fills confirm, and multi-leg partial fills immediately roll back filled orphan legs (`PARTIAL_ENTRY_ROLLBACK`) with a `CRITICAL` event.

---

## 3. Strategy Playbook (`P1–P5` Primary, `S0` Safe Harbor, `S1–S3` Legacy)

The 5 primary strategies are ported directly from [`Shreesha-Likucha-Dasa/trading-strategies`](https://github.com/Shreesha-Likucha-Dasa/trading-strategies):

| ID | Strategy | Entry Window | Stop Loss & Target | Recovery / Exit |
| :--- | :--- | :--- | :--- | :--- |
| **`P1`** | **Short: 7-DTE ATM + 40% PT** (`dte7_atm_pt40`) | Stocks `4–7` TD · `NIFTY` `3–6` TD · `BANKNIFTY` `3–7` TD | Per-leg `entry + 0.75×Y` (`Y = min(CE, PE)`). Combined **PT `+40%`** on true basket P&L | Stock shorts exit by `E-1 15:15 IST` |
| **`P2`** | **Long v3: Phoenix-8** (`long_phoenix_8`) | Non-7-DTE / Day-1 (`> 7` TD on stocks) | Per-leg `entry - 0.50×Y`. **MFE Lock:** `+45%` peak → protects `+2%` floor on full original debit + realized Leg 1 P&L | On loss `>= phoenix_min_trigger_loss_inr` (`₹500`): up to **8R** `OTM+1` short strangle (`±3.0%` 7D trend filter) |
| **`P3`** | **CE Long: 7-DTE ATM + Phx-4R** (`ce_long_7d_sl40_phx4`) | Stocks `5–7` TD · `NIFTY` `3–6` TD · `BANKNIFTY` `3–7` TD | Single-leg **`40%` SL** | On loss `>= ₹500`: up to **4R** `OTM+1` Short CE |
| **`P4`** | **CE Short: 7-DTE ATM + Phx-4R** (`ce_short_7d_sl40_phx4`) | Stocks `4–7` TD · `NIFTY` `3–6` TD · `BANKNIFTY` `3–7` TD | Single-leg **`40%` SL** | Exempt from `E-4..E-2` ramp (`E-1 15:15` exit). Up to **4R** `OTM+1` Short CE |
| **`P5`** | **CFG_120251** (`cfg_120251_dte20_cheap_pt15_d10`) | `DTE-20` (`16–24` TD window) ONLY when `(CE+PE)/Spot` is **`[2.0%, 4.0%]`**, leg vol `>= 20`, not in ban | **35% default catastrophe SL** (`p5_comb_sl_pct`, checked *before* PT; set `0` for no-SL). **PT `+15%`** | Exits at **`10-DTE`**; capped by `max_single_debit_pct` (`20%`) |
| **`S0`** | **Cash / Stand Aside** | Hazard, AI outage, or score `< min_scanner_score` | Blocks new entries | Keeps existing stops running |
| **`S1–S3`** | Legacy **Iron Fly / Straddle / Spread** | Collapsible in UI & toggleable in Settings | Persisted `GroupNetCredit` (`S1`/`S3`) & `GroupPeakMTM` (`S2`) | Kept intact for A/B forward comparison |

**What happens on non-7-DTE days?**
- **`NIFTY`** has weekly **Tuesday** expiries, so `P1`, `P3`, and `P4` can qualify **every week of the month**.
- **`BANKNIFTY` & all Stocks** have monthly (**last Tuesday of the month**) expiries only. Between `8–28 DTE`, the scanner evaluates **`P2 (Phoenix-8)`**, **`P5 (CFG_120251)`**, and (if enabled) **`S3 (Directional Spread)`**.

---

## 4. Physical Delivery, Liquidity Guard & Phoenix Capital Safety

### Side-Aware Physical Delivery Cutoffs (Zerodha NSE Rules)
- **Indices (`NIFTY`, `BANKNIFTY` — cash-settled):** Honor `index_min_dte_exit` (default `1` DTE).
- **Stock Longs (`P2`, `P3`, `P5` long legs):** New entries blocked at `<= E-4`; open legs force-closed by **`E-4 15:15 IST`** before staggered delivery margins ramp (`10%` E-4 → `25%` E-3 → `45%` E-2 → `25%` E-1 → `50%` expiry).
- **Stock Shorts (`P1`, `P4` short legs):** Exempt from the `E-4..E-2` ramp. New entries blocked after **`E-2 14:30 IST`**; open legs force-closed by **`E-1 15:15 IST`**.

### 5-Level Depth & LTP Deviation Guard (Entries)
Before every new entry order:
1. Top-of-book Bid-Ask spread `%` must be `<= 1.5%` (indices) or `<= 2.5%` (stocks).
2. Cumulative depth across levels 1–3 must cover full order quantity.
3. Full-quantity sweep deviation from LTP must be `<= 2.0%`.
4. Places a capped `LIMIT` order snapped to NSE's `₹0.05` tick (never `MARKET` on stock options).

### Phoenix Pre-Flight Round Budgeter
Before Round 1 of `P2`/`P3`/`P4`:
`RequiredReserve = PeakMargin(R rounds) + Sum(PlannedSL_Loss for rounds 1..R-1) + 15% buffer`
- Automatically steps down planned rounds (`8R → 6R → 5R → 4R → 3R → 2R` or `4R → 3R → 2R`) and/or lots down to `1` so the cycle fits `AvailableFundsINR` AND stays within **`phoenix_max_cycle_loss_inr`** (default `₹30,000`, separate from intraday `max_daily_loss_inr`).
- **Never loosens or distorts stop-loss %.** If even `2R / 1 lot` doesn't fit, skips cleanly and logs the exact capital gap. Near-breakeven Round-0 exits below `phoenix_min_trigger_loss_inr` (default `₹500`) close cleanly as `CLOSED_BREAKEVEN` without launching recovery, and recovery respects `reentry_cooldown_min` + `max_concurrent_baskets`. Active cycles persist across restarts in SQLite (`phoenix_cycles`).
- **Unified Margin & Debit Cap:** Both Scanner and Engine share `risk.EstimateStrategyMargin` (`P1`: `14%` index / `18%` stock; `P4`: `11%` / `14%`) and enforce `max_single_debit_pct` (`20%` of equity/capital) on long debit baskets (`P2`, `P3`, `P5`, `S2`). Local charges reflect Zerodha's post-April 2026 NSE options schedule (`0.15%` rounded sell STT, `0.03553%` exchange txn).

---

## 5. Quick Start — Laptop (1 Command)

```bash
./scripts/run-local.sh
```
Open **http://127.0.0.1:8080** and enter the printed **Access PIN** *(5 wrong PINs from an IP trigger a 15-minute HTTP `429` lockout).*

---

## 6. Deploy to an Old Android Phone (1 Command, No Root / No Termux)

1. Connect via USB, enable **USB debugging**, and check:
   ```bash
   adb devices   # must show "<serial>   device"
   ```
2. Run one command:
   ```bash
   # Home Wi-Fi + USB only:
   ./scripts/deploy-android.sh --local

   # Private remote HTTPS anywhere via Tailscale (recommended):
   TS_AUTHKEY=tskey-auth-YOUR-KEY ./scripts/deploy-android.sh --tailscale

   # Optional public HTTPS via Tailscale Funnel:
   TS_AUTHKEY=tskey-auth-YOUR-KEY ./scripts/deploy-android.sh --public
   ```
   *(The Android loopback DNS `CONNECT` proxy automatically lets the static musl `kite` binary reach Zerodha without `/etc/resolv.conf`. Existing `/data/local/tmp/kite-edge/data/` is preserved across upgrades.)*
3. Stop anytime:
   ```bash
   ./scripts/deploy-android.sh --stop
   ```

---

## 7. Daily Morning Login & Testing After Hours

- **Morning Login:** Zerodha expires tokens daily around `06:00 IST`. KiteEdge flags any `kite_config.json` modified before `06:00 IST` (or any `TokenException`) as expired. Click the top-right **Kite Session** pill → **Guided Mode** (or **Terminal Fallback**) → **Run Doctor**.
- **After-Hours Lab:**
  - **Universe Auto-Scan Replay (Default):** Pick a date range with **`Universe Auto-Scan`** (`replay_scope: "universe"`) to step cached/fetched symbols (or the default liquid basket: `NIFTY`, `BANKNIFTY`, `RELIANCE`, `HDFCBANK`, `ICICIBANK`, `INFY`, `TCS`, `SBIN`, `LT`, `BHARTIARTL`) synchronously on one `VirtualClock` — testing cross-stock ranking and automatic `(Stock + Strategy)` selection. Switch to **`Single Symbol`** only when you want to replay one ticker or upload a CSV/JSON file. Loaded symbol source chips show emerald **`REAL`** (`KITE_HISTORICAL`) vs amber **`SYNTH`** (`SYNTHETIC_SAMPLE`).
  - **5 Stress Scenarios:** `flash_crash`, `vix_surge`, `whipsaw_chop`, `ai_outage`, and **`illiquid_exit`** (widens spreads to 20% & empties depth to verify Chasing Exit + `EXIT_PENDING_MANUAL`).

---

## 8. Backup, Restore & Moving Phones

100% of state lives in one folder (`data/` on laptop, `/data/local/tmp/kite-edge/data/` on Android).
- **Dashboard:** **Settings → Export Full Backup (`.tar.gz`)** / **Import Restore** *(safely stops engine, closes SQLite, removes stale `-wal`/`-shm`, swaps atomically from a staging directory, reopens SQLite, and reloads `settings.json` + `access_pin` live).*
- **CLI:**
  ```bash
  ./bin/kite-edge export --data-dir ./data --out kite-edge-backup.tar.gz
  ./bin/kite-edge import --data-dir ./data --in kite-edge-backup.tar.gz
  ```

---

## 9. Reference (Flags, Env Vars & Key API Routes)

- **Flags:** `--data-dir`, `--local`, `--tailscale`, `--funnel`, `--hostname`, `--kite-bin`, `--mode`, `--ai`, `--replay-date`, `--scenario`, `--set-pin`, `--print-pin`, `--unsafe-live`
- **Subcommands:** `export`, `import`
- **Env vars:** `KITE_CONFIG`, `KITEEDGE_PIN`, `KITEEDGE_HOSTNAME`, `KITEEDGE_DATA_DIR`, `KITEEDGE_PORT`, `KITEEDGE_FORCE_PROXY`, `TS_AUTHKEY`, `ANDROID_SERIAL`
- **Key Endpoints:** `GET /api/healthz`, `POST /api/auth/verify`, `GET /api/state` (includes `universe_sources`), `GET /api/instruments`, `GET /api/scanner`, `POST /api/scanner/run`, `GET /api/phoenix`, `POST /api/underlying`, `GET/PUT /api/settings`, `POST /api/mode` (replay supports `replay_scope: "universe" | "single"` & `symbols`), `POST /api/sim/control`, `POST /api/strategy/control`, `POST /api/kill-switch/trip`, `POST /api/kill-switch/reset`, `GET /api/ai/regimes?mode=`, `POST /api/ai/check`, `POST /api/ai/report`, `GET /api/journal?mode=`, `GET /api/events?mode=&category=&q=`, `POST /api/events/clear`, `DELETE /api/events`, `GET /api/events/export`, `GET /api/kite/status`, `POST /api/kite/doctor`, `POST /api/kite/logout`, `POST /api/kite/reconcile`, `GET /api/kite/login-ws`, `GET /api/ws`, `GET /api/system/export`, `POST /api/system/import`, `POST /api/system/clear`

**Build & Verify:**
```bash
cd web && npx tsc --noEmit && npm run build
go test -race ./internal/...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/kite-edge
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./cmd/kite-edge
```
