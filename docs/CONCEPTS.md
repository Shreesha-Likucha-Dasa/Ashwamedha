# KiteEdge Plain-English Concepts Guide

New to options trading or self-hosting? Here is every technical and trading word used inside KiteEdge, explained in everyday English.

## Technical Terms

| Term | Plain-English Meaning |
| :--- | :--- |
| **Go (Golang) Single Binary** | A programming language that packs the entire backend server **and** the web dashboard into **one single file** (`kite-edge`). No Python virtualenvs, no `node_modules`, no Docker needed on your phone. |
| **SQLite (WAL mode)** | A tiny, reliable database saved as a single file (`data/trader.db`). **WAL** (Write-Ahead Logging) lets the dashboard read data while the trading engine writes at the same time without locking or corruption. |
| **Zerodha Kite CLI (`kite`)** | Zerodha's official command-line tool that talks directly to Kite Connect using your normal login. KiteEdge calls this official static binary with `--json` and never uses unofficial Python scrapers. |
| **PTY Login** | A "virtual terminal" inside Go that lets the web dashboard smoothly type your Kite login answers into `kite auth login` when you click **Kite Login**. Your password and 2FA code are streamed straight into the login prompt and **never saved or logged**. |
| **Tailscale `tsnet`** | Private encrypted HTTPS networking built **directly inside** the `kite-edge` binary. It gives your old Android phone a private `https://kite-edge.<your-tailnet>.ts.net` address you can open from anywhere—no router port forwarding and no Tailscale app required on the old phone. |
| **PWA (Progressive Web App)** | A website that can be added to your phone's home screen and opens full-screen like a native app without going through the Play Store. |
| **Clock Injection / Virtual Clock** | Instead of reading the real wall clock directly, strategies ask a swappable `Clock`. That lets Historical Replay run an entire 6-hour trading day in seconds using the exact same strategy code as live trading. |
| **Keep-Alive & Phantom Process Killer** | Android likes to put background apps to sleep to save battery. `scripts/deploy-android.sh` uses ADB commands (same pattern as EdgeDeck) to disable Doze and Android 12+'s Phantom Process Killer so KiteEdge stays awake 24/7. |

## Trading Terms

| Term | Plain-English Meaning |
| :--- | :--- |
| **Dry-Run Mode** | Pretend trading with **real** prices and realistic fees/slippage, but **zero real money**. KiteEdge omits `--confirm` on every `kite` write command by default, so Zerodha only sends back a preview. |
| **Bid vs Ask (Slippage)** | **Ask** is the price sellers demand (what you realistically pay when **buying**). **Bid** is what buyers offer (what you realistically get when **selling**). KiteEdge simulates fills at Ask for buys and Bid for sells (plus a pessimistic slippage buffer) so results never look artificially rosy. |
| **MIS (Intraday)** | "Margin Intraday Square-off." Positions open and close on the **same day**. KiteEdge enforces a mandatory exit (default `15:15 IST`) so you never accidentally carry intraday trades overnight. |
| **NRML + GTT (Positional)** | Multi-day option positions saved in SQLite across restarts. **GTT** (Good Till Triggered) previews server-side stop triggers on Zerodha. KiteEdge also exits automatically when **DTE** (Days To Expiry) falls to or below your threshold. |
| **MTM (Mark-to-Market)** | Your **combined** profit or loss right now: closed trades (realized) plus currently open trades (unrealized) priced at live market quotes after charges. |
| **Hard Daily MTM Kill Switch** | An emergency circuit breaker. If your MTM drops to `-max_daily_loss_inr` (for example, `-₹5,000`), KiteEdge immediately squares off every open leg, writes a lock file (`data/.kill_switch_tripped`), and refuses new trades until you consciously tick a checkbox and reset it. |
| **Iron Fly (`S1`)** | A calm-market strategy that sells an At-The-Money (middle) Call and Put to collect time decay, **plus** buys cheaper outer Call and Put "wings" as insurance so your maximum loss is capped. |
| **Long Straddle (`S2`)** | Buying both an ATM Call and Put right before a big expected move. Makes money if the market moves sharply **either up or down**, but loses slowly to time decay (theta) if the market stays flat. |
| **Directional Spread (`S3`)** | A Bull Put Credit Spread (when price breaks above opening range & VWAP) or Bear Call Credit Spread (when price breaks below both), always paired with a protective outer option. |
| **A/B Benchmark** | Compares what KiteEdge earned **with** the AI supervisor filtering bad days against a dumb **Raw `S1` Baseline** that blindly runs Iron Fly every single day. The difference is your **AI Filter Alpha**. |
| **India VIX** | The market's "fear gauge" measuring expected volatility. When VIX surges rapidly, selling options gets dangerous and the AI supervisor shifts toward `S0` (Cash) or `S2` (Long Straddle). |
