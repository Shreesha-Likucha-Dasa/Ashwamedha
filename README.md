# KiteEdge — Simple Guide

**KiteEdge** is a safe, self-hosted options trading server + mobile-friendly dashboard that runs on your laptop or an old Android phone. It uses the official **Zerodha Kite CLI**, **Go**, **SQLite**, and optional **Gemini / Claude** AI market checks.

> **New to options or servers?** Every term is explained in plain English below and in [docs/CONCEPTS.md](docs/CONCEPTS.md).

---

## 1. What Is KiteEdge? (30-Second Summary)

Think of KiteEdge as **3 completely separate practice rooms** inside one app:

```text
┌───────────────────────────┐  ┌───────────────────────────┐  ┌───────────────────────────┐
│   1. LIVE DRY-RUN ROOM    │  │      2. REPLAY ROOM       │  │   3. STRESS LAB ROOM      │
│ Real Zerodha spot, VIX &  │  │ Real past 1-min NIFTY &   │  │ Fake extreme shocks       │
│ 14 real NFO option quotes │  │ VIX candles (date range!) │  │ (Crash / VIX / AI Outage) │
│ Previews orders (--dry-run│  │ Fast-forward 1x to Max    │  │ Proves Kill Switch fires  │
│ NO real money ever spent) │  │ Keeps its own P&L         │  │ Keeps its own P&L         │
└───────────────────────────┘  └───────────────────────────┘  └───────────────────────────┘
```

**Important:** Each room has its **own separate P&L, positions, orders, equity chart, and Kill Switch**. Losses in Replay or Stress **never** show up inside Live Dry-Run.

**Why it is safe by default:**
- **Zero real money:** Every order calls `kite --json orders place --dry-run` (never `--confirm` unless **two** separate locks are turned on manually).
- **AI never clicks Buy or Sell:** Gemini/Claude only checks the market backdrop every **20 real minutes** (configurable `5–60m`) and picks a regime label (`S0`–`S3`). If the AI fails, KiteEdge stands aside in `S0` (Cash).
- **Hard Daily Kill Switch:** If a room's loss hits `-max_daily_loss_inr` (default `-₹5,000`), all open legs in that room close immediately and trading locks until you tick a checkbox to reset it.

---

## 2. What Is Real vs Simulated? (Honest Table)

**Supported Underlyings (Indices + Top 24 NIFTY 50 F&O Stocks):** Switch anytime from the dropdown on **Overview** or **Settings** — `NIFTY`, `BANKNIFTY`, plus `RELIANCE`, `HDFCBANK`, `ICICIBANK`, `INFY`, `TCS`, `ITC`, `LT`, `SBIN`, `BHARTIARTL`, `AXISBANK`, `KOTAKBANK`, `HINDUNILVR`, `BAJFINANCE`, `MARUTI`, `SUNPHARMA`, `M&M`, `NTPC`, `TITAN`, `ULTRACEMCO`, `ASIANPAINT`, `HCLTECH`, `WIPRO`, `POWERGRID`, `ONGC`. *(Stock options display a `STOCK F&O • PHYSICAL SETTLEMENT` badge; `NRML` auto-exits at `DTE <= nrml_min_dte_exit` to avoid expiry-day delivery.)*

Every screen shows a live badge so you always know what you are looking at:

| Room / Badge | Prices Used | Orders | AI Brain |
| :--- | :--- | :--- | :--- |
| **`REAL KITE OPTIONS`** (`live-dry`) | **Real** Zerodha NIFTY 50, India VIX, expiry, lot size (`65`), and live NFO option Bid/Ask depth | Real Kite CLI `--dry-run` preview (simulated fill at Ask/Bid) | `mock` rules by default (zero cost), or live Gemini/Claude if you add a key |
| **`LIVE SPOT + MODEL OPT`** (`live-dry` fallback) | **Real** spot & VIX; Black-Scholes estimate if an option quote wasn't returned | Same dry-run preview | Same |
| **`REAL KITE CANDLES`** (`replay`) | **Real** historical 1-min NIFTY + VIX candles fetched from Kite (cached in `data/candles_cache/`) | Simulated fill at estimated Bid/Ask + slippage | `mock` or `live` |
| **`SYNTHETIC FALLBACK`** (`replay` offline) | Built-in sample candles (shown clearly with the exact reason Kite couldn't be reached) | Simulated | `mock` or `live` |
| **`SYNTHETIC SHOCK`** (`stress`) | Built-in test crashes (`flash_crash`, `vix_surge`, `whipsaw_chop`, `ai_outage`) | Simulated | `mock` or `live` |

---

## 3. How Every Control Works (In Plain English)

### The 4 Strategies (`S0`–`S3`)
| Strategy | Name | Best Market | What It Does |
| :--- | :--- | :--- | :--- |
| **`S0`** | Cash / Stand Aside | Crash, news spike, AI outage | Opens **no** new trades; protects existing stops. |
| **`S1`** | Hedged Iron Fly | Calm, sideways day | Sells middle (ATM) Call + Put and **buys** outer wings to cap max loss. |
| **`S2`** | Long Straddle | Sudden breakout / VIX jump | Buys ATM Call + Put. Has a 90-min time-stop and trailing profit lock. |
| **`S3`** | Directional Spread | Clear uptrend or downtrend | Bull Put (above ORB & VWAP) or Bear Call (below ORB & VWAP) spread with protective wing. |

### `AUTO (AI)` vs `MANUAL`
- **`AUTO (AI)`:** Every **20 real minutes** in Live Dry (or 20 simulated minutes in Replay; 8 min in Stress), the AI classifies market weather and picks `S0`, `S1`, `S2`, or `S3`. The countdown (`next: 19m 40s`) is shown right on **Overview** and **AI Brain**.
- **`MANUAL`:** Tap `S0`–`S3` to lock your chosen strategy directly (turns automatic AI timer off).

### `MIS` vs `NRML`
- **`MIS` (Intraday):** Closes open trades at `15:15 IST` every day.
- **`NRML` (Positional):** Carries across multiple days (survives restarts and multi-day replays), previews GTT stop triggers, and stops opening / closes existing trades once `DTE <= nrml_min_dte_exit` (default `1` day before expiry).
- **Important:** Switching `MIS ↔ NRML` affects **new trades only** (open trades keep their original product) and does **not** change AI regime decisions.

### Funds, Cooldown & Order Safety
- **Dry-Run Allotted Capital (`margin_capital_inr`):** Default `₹2,00,000` (change anytime in **Settings**). Overview shows **Allotted Capital**, **Margin Used**, **Available Funds**, **Current Equity**, and **Return %**. New entries are blocked if required margin exceeds Available Funds.
- **Re-entry Cooldown (`reentry_cooldown_min`):** Default `15` min wait after closing a trade before entering another.
- **Max Entries / Day (`max_entries_per_day`):** Default `2` new strategy trade groups per day (prevents rapid churn).
- **Max Daily Orders (`max_daily_orders`):** Default `24` entry orders per day. *(Exits are never blocked by this cap, so you may briefly see e.g. `26/24` when final closing legs execute.)*

---

## 4. Before You Start (Checklist)

- [ ] **Zerodha Kite account** (client ID, password, and TOTP app / SMS OTP).
- [ ] **Gemini or Claude API key** *(optional — free `mock` AI works out of the box).*
  - Gemini: [Google AI Studio](https://aistudio.google.com/apikey) → **Create API key**.
  - Claude: [Anthropic Console](https://console.anthropic.com/settings/keys) → **Create Key**.
- [ ] **Tailscale Auth Key** *(optional — only for remote access away from home Wi-Fi)*: [tailscale.com](https://tailscale.com/) → **Admin Console → Settings → Keys → Generate auth key** (`tskey-auth-...`).
- [ ] **For Android phone hosting only:** USB data cable + Ubuntu `adb` (`sudo apt install -y adb curl tar jq`) + phone **Developer options → USB debugging ON**.

---

## 5. Run on Your Laptop First (1 Command)

```bash
./scripts/run-local.sh
```

You will see:
```text
========================================================================
KiteEdge is starting locally (DRY-RUN MODE — zero real orders possible)

  Dashboard URL:   http://127.0.0.1:8080
  Access PIN:      765328
  Data Directory:  /path/to/Ashwamedha/data
  Kite CLI Binary: /path/to/Ashwamedha/bin/kite
  Initial Mode:    live-dry (AI=mock)
========================================================================
```

Open **http://127.0.0.1:8080**, enter your **Access PIN**, and you're in!

---

## 6. Deploy to an Old Android Phone (1 Command, No Root / No Termux)

1. Plug the phone into USB, unlock it, tap **Allow** on the USB debugging popup, and confirm:
   ```bash
   adb devices   # must show "<serial>   device"
   ```
2. Run one deploy command:
   ```bash
   # Home Wi-Fi + USB only:
   ./scripts/deploy-android.sh --local

   # Remote HTTPS from anywhere via private Tailscale (recommended):
   TS_AUTHKEY=tskey-auth-YOUR-KEY ./scripts/deploy-android.sh --tailscale

   # Optional public HTTPS via Tailscale Funnel:
   TS_AUTHKEY=tskey-auth-YOUR-KEY ./scripts/deploy-android.sh --public
   ```
3. Open the printed URL (Tailscale HTTPS or `http://<phone-ip>:8080`) on your main phone.
   - **Install as an app (PWA):** Chrome `⋮` → **Add to Home screen** (iPhone Safari: **Share → Add to Home Screen**).
4. Leave the old phone plugged into a charger. `deploy-android.sh` keeps it awake automatically (disables Doze, Phantom Process Killer, and Wi-Fi sleep) and preserves `/data/local/tmp/kite-edge/data/` on future updates.

Stop anytime:
```bash
./scripts/deploy-android.sh --stop
```

---

## 7. Daily 30-Second Morning Routine

1. Open your dashboard URL.
2. Tap the **top-right Kite Session pill** (`Session Expired — Refresh` turns amber every morning around `06:00 IST`).
3. Enter your Zerodha Client ID → tap **Start Secure Login / Refresh Token** → answer Password / 2FA prompts in **Guided Mode** *(passwords and OTPs are never logged or saved; use **Terminal Fallback (xterm.js)** if prompts ever change).*
4. Tap **Run Doctor** to confirm Zerodha connectivity.
5. Badge turns green (**`Connected • AB1234`**). Check the **Overview** room badge says **`LIVE DRY-RUN ROOM`** and **`REAL KITE OPTIONS`**.

---

## 8. How to Test After Market Hours (Step-by-Step)

### A. Multi-Day Historical Replay (with Real Past Kite Data!)
1. Go to **Lab** → **Historical Replay**.
2. Pick **From Date** (e.g. `2026-12-15`) and **To Date** (e.g. `2026-12-22`).
3. Choose **AI Mode = `MOCK`**, Speed = **`60x`** or **`Max`**, and click **Launch Replay Session**.
4. Verify the badge reads **`[KITE_HISTORICAL]`** (real past NIFTY + VIX candles cached locally!).
5. Switch back to **Overview → Live Dry** anytime — your Live Dry P&L stays completely untouched!

### B. Flash Crash Stress Test (Watch the Kill Switch Fire)
1. Go to **Lab → Synthetic Stress Scenarios** → tap **Run Flash Crash**.
2. Watch the loss spike, `[KILL_SWITCH]` fire in the Event Feed, all open legs square off (`0` open), and the red recovery banner lock the **Stress** room only.
3. Click **Clear Stress** (or tick the checkbox and reset) when done.

### C. Filter or Erase History
- **Journal & Reports** has a room filter: **`All` / `Live Dry` / `Replay` / `Stress`**.
- **Overview** has a **Clear `<mode>` data** button for the active room.
- **Settings** has **Reset All History** (keeps your Kite login and settings safe).

---

## 9. Backup, Restore & Moving Phones

All state lives in one folder (`data/` on laptop, `/data/local/tmp/kite-edge/data/` on Android).
- **Dashboard:** **Settings → Export Full Backup (`.tar.gz`)** / **Import Restore**.
- **CLI:**
  ```bash
  ./bin/kite-edge export --data-dir ./data --out kite-edge-backup.tar.gz
  ./bin/kite-edge import --data-dir ./data --in kite-edge-backup.tar.gz
  ```

---

## 10. Troubleshooting

| Problem | Reason | Fix |
| :--- | :--- | :--- |
| `adb devices` empty / `unauthorized` | USB debugging off or popup not accepted | Re-plug data cable, unlock screen, toggle USB debugging, tap **Allow**. |
| Replay says **`SYNTHETIC FALLBACK`** | Kite logged out, weekend/holiday/future date, or network error | Check the exact reason printed right under the chart; refresh Kite Login if expired. |
| `max daily order count reached` | Too many entries today (or tight cooldown/lots) | Raise `max_daily_orders` / check `reentry_cooldown_min` in **Settings**, or click **Clear `<mode>` data**. |
| `Blocked ... required margin exceeds available funds` | Not enough allotted Dry-Run capital | Increase **Dry-Run Allotted Capital (₹)** in **Settings** or lower Base Lots. |
| Red **Kill Switch Tripped** banner | Room hit `-max_daily_loss_inr` | Review trades, then tick the acknowledgment box on **Overview** and tap **Acknowledge & Reset Lock**. |
| AI error / HTTP 503 | Missing/invalid API key or API down | KiteEdge safely fails closed to `S0` Cash. Check API key in **Settings** or use `mock` mode. |
| Phone rebooted, URL stopped | Android stops background processes on restart | Plug USB for 10s and re-run `./scripts/deploy-android.sh --tailscale`. Data is preserved. |

---

## 11. Safety Lock & Reference

Real orders are **impossible** unless **both** gates are enabled manually:
1. `--unsafe-live` startup flag *(never passed by `run-local.sh` or `deploy-android.sh`)*
2. `allow_live: true` in `data/settings.json` (or checkbox in **Settings**)

**Binary flags:** `--data-dir`, `--local`, `--tailscale`, `--funnel`, `--hostname`, `--kite-bin`, `--mode`, `--ai`, `--replay-date`, `--scenario`, `--set-pin`, `--print-pin`, `--unsafe-live`.  
**Subcommands:** `kite-edge export --data-dir <dir> --out <file.tar.gz>`, `kite-edge import --data-dir <dir> --in <file.tar.gz>`.  
**Env vars:** `KITE_CONFIG`, `KITEEDGE_PIN`, `KITEEDGE_HOSTNAME`, `KITEEDGE_DATA_DIR`, `KITEEDGE_PORT`, `TS_AUTHKEY`, `ANDROID_SERIAL`.
