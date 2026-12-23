export const HELP = {
  modes: {
    'live-dry': 'Reads real Zerodha prices live, previews every order with Kite CLI dry-run (never real money), and simulates fills in SQLite using live Ask (buys) and Bid (sells).',
    replay: 'Plays back 1-minute past market candles using a virtual clock so you can practice safely after market hours at 1x to Max speed.',
    stress: 'Runs built-in extreme scenarios (Flash Crash, VIX Surge, Whipsaw Chop, AI Outage) to verify your Kill Switch and stop-losses work before risking capital.',
  },
  strategies: {
    S0: 'Cash / Stand Aside: Blocks all new trades when the market is risky or AI is offline. Only watches existing stop-losses.',
    S1: 'Hedged Iron Fly: Sells middle (ATM) Call + Put to earn time decay while buying cheaper outer wings to cap maximum loss. Best on calm, sideways days.',
    S2: 'Long Straddle Breakout: Buys middle (ATM) Call + Put expecting a sudden big move in either direction. Uses a time-stop and trailing lock to limit decay.',
    S3: 'Directional Credit Spread: Sells a defined-risk Bull Put (uptrend) or Bear Call (downtrend) spread aligned with Opening Range Breakout + VWAP.',
  },
  products: {
    MIS: 'Intraday only: Automatically closes all open legs at the mandatory exit time (default 15:15 IST) so nothing stays open overnight.',
    NRML: 'Positional (multi-day): Carries positions across days in SQLite, previews server-side GTT stop triggers, and exits when DTE drops below your rule.',
  },
  controls: {
    selectionMode: 'AUTO (AI) lets Gemini/Claude classify the market regime periodically and pick S0–S3 automatically. MANUAL locks the engine to whichever strategy you tap.',
    killSwitch: 'Hard safety circuit breaker: If total profit/loss (realized + unrealized) drops below -Max Daily Loss, all open legs are squared off immediately and trading locks until you manually reset it.',
    dryRunLock: 'Two separate switches must BOTH be turned on to place real orders: the --unsafe-live startup flag AND allow_live=true in Settings. Default is strictly Dry-Run.',
    maxDailyLoss: 'Maximum INR loss allowed in one session before the Kill Switch automatically squares off all legs and locks new entries.',
    slippage: 'Extra pessimistic buffer (in option points) added to buys and subtracted from sells during simulation so backtests stay realistic.',
    legSL: 'Automatic stop-loss percentage for each individual short option leg (e.g., 28% means close if premium jumps 28% above entry).',
    aiMode: 'Mock uses zero-cost deterministic rules for fast replay/stress testing. Live calls your configured Gemini or Claude API key.',
    dteExit: 'Days To Expiry cutoff for positional NRML trades. Exits automatically when expiry is this many days away or closer.',
    banList: 'Comma-separated symbols blocked from new entries (e.g., ZEEL, SAIL) when under exchange F&O ban.',
  },
} as const;

export const STRATEGY_META = {
  S0: { short: 'Cash', label: 'S0 · Cash / Stand Aside', desc: 'No new entries. Protects existing stops.' },
  S1: { short: 'Iron Fly', label: 'S1 · Hedged Iron Fly', desc: 'Defined-risk neutral theta strategy.' },
  S2: { short: 'Straddle', label: 'S2 · Long Straddle', desc: 'Breakout & volatility expansion play.' },
  S3: { short: 'Spread', label: 'S3 · Directional Spread', desc: 'ORB + VWAP aligned credit spread.' },
} as const;

export const STRESS_SCENARIOS = [
  {
    id: 'flash_crash' as const,
    title: 'Flash Crash',
    badge: 'Kill Switch Test',
    accent: 'rose',
    desc: 'Sudden 2.6% Nifty drop + IV spike in 5 minutes. Proves the Hard Daily MTM Kill Switch fires, squares off legs, and locks trading.',
  },
  {
    id: 'vix_surge' as const,
    title: 'VIX Surge',
    badge: 'Risk Guard Test',
    accent: 'amber',
    desc: 'Rapid India VIX expansion from 13.5 to 22.8 mid-session. Proves the AI/risk engine blocks S1 entries and protects capital.',
  },
  {
    id: 'whipsaw_chop' as const,
    title: 'Whipsaw Chop',
    badge: 'Discipline Test',
    accent: 'indigo',
    desc: 'Repeated fake breakouts above and below VWAP/ORB. Proves stop-loss discipline and deterministic replay repeatability.',
  },
  {
    id: 'ai_outage' as const,
    title: 'AI Outage (HTTP 503)',
    badge: 'Fail-Closed Test',
    accent: 'emerald',
    desc: 'Simulates Gemini/Claude returning HTTP 503 & malformed JSON. Proves safe fallback to S0 Cash while stops remain active.',
  },
];
