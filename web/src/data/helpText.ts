import type { StrategyID } from '../types';

export const HELP = {
  modes: {
    'live-dry': 'Reads real Zerodha prices live (batched <= 1 req/sec), validates orders with Kite CLI dry-run (never real money), and simulates fills in SQLite.',
    replay: 'Plays back 1-minute historical candles using a virtual clock at 1x to Max speed. Accurate NSE expiries: NIFTY weekly Tuesday, BANKNIFTY & Stocks monthly last Tuesday.',
    stress: 'Runs 5 built-in extreme scenarios (Flash Crash, VIX Surge, Whipsaw Chop, AI Outage, Illiquid Exit) to verify Kill Switch, Depth Guard, and Chasing Exit alerts.',
  },
  strategies: {
    P1: 'Short: 7-DTE ATM + 40% Profit Target (from trading-strategies dte7_atm_pt40). Sells ATM CE+PE at 7 trading days to expiry. Per-leg SL = entry + 0.75×Y (Y = cheaper leg). Exits at +40% combined profit, SL, or E-1 15:15 IST for stock shorts.',
    P2: 'Long v3: Phoenix-8 Stock/Index (long_phoenix_8). Buys ATM CE+PE on non-7-DTE / Day-1. Per-leg SL = entry - 0.50×Y. MFE Lock arms at +45% peak gain to protect +2% net floor. On loss, deploys up to 8 OTM+1 short recovery rounds (auto-scaled safely to available capital).',
    P3: 'CE Long: 7-DTE ATM (SL 40% + Phoenix-4R) (ce_long_7d_sl40_phx4). Buys 1 ATM Call at 7-DTE with 40% SL. If red, deploys up to 4 single-leg OTM+1 Short CE recovery rounds (35%/40% PT, 75% SL, max 3× lots).',
    P4: 'CE Short: 7-DTE ATM (SL 40% + Phoenix-4R) (ce_short_7d_sl40_phx4). Sells 1 ATM Call at 7-DTE with 40% SL. Exempt from E-4..E-2 stock ramp (closes by E-1 15:15 IST). If red, deploys up to 4 OTM+1 Short CE recovery rounds.',
    P5: 'CFG_120251: Long DTE-20 Cheap Straddle [2.0–4.0%] (backtester_v3_2). Buys ATM CE+PE ~20 trading days before expiry ONLY when (CE+PE)/Spot is 2%–4%, min leg volume >= 20, and stock is not in F&O ban. No SL by default (optional -40% catastrophe stop), PT +15%, exits at 10-DTE.',
    S0: 'Cash / Stand Aside: Safe harbor. Blocks all new trades when market is risky, AI is offline, or no scanned pair clears min_scanner_score.',
    S1: 'Legacy Hedged Iron Fly: Sells ATM CE+PE with OTM protective wings. Uses persisted GroupNetCredit so combined target/SL stays accurate after one leg stops out.',
    S2: 'Legacy Long Straddle Breakout: Buys ATM CE+PE on ORB/VIX expansion. Uses true combined GroupPeakMTM so trailing locks never exit prematurely.',
    S3: 'Legacy Directional Credit Spread: Bull Put or Bear Call spread aligned with ORB + VWAP trend.',
  } as Record<StrategyID, string>,
  products: {
    MIS: 'Intraday only: Closes all open legs at mandatory exit time (default 15:15 IST).',
    NRML: 'Positional (multi-day): Carries across days in SQLite, enforces Stock Long E-4 / Stock Short E-1 physical settlement cutoffs, and previews GTT stops.',
  },
  controls: {
    selectionMode: 'AUTO (AI) lets Gemini/Claude classify the regime every 15–30 minutes. MANUAL locks whichever strategy you tap.',
    scanner: '2-Stage NIFTY 50 Scanner: Stage 1 sweeps all ~52 underlyings + VIX in 1 batched quote call. Stage 2 checks Top-5 option depth + Phoenix capital reserve in 1 call, ranking (Stock + Strategy) 0–100.',
    killSwitch: 'Hard safety circuit breaker: If daily MTM hits -Max Daily Loss, short buybacks execute FIRST via Chasing Marketable LIMIT, then wings, and trading locks until reset.',
    dryRunLock: 'Two separate switches must BOTH be enabled to place real orders: --unsafe-live startup flag AND allow_live=true in Settings. Default is strictly Dry-Run.',
    maxDailyLoss: 'Maximum INR loss allowed in one trading day before the Kill Switch squares off all legs and locks new entries.',
    slippage: 'Extra pessimistic buffer (in option points) added to buys and subtracted from sells during simulation.',
    legSL: 'Legacy S1–S3 per-leg stop-loss percentage (e.g., 0.28 = 28%). Does not distort P1–P5 research SL formulas.',
    aiMode: 'Mock uses zero-cost deterministic rules. Live calls your Gemini or Claude API key asynchronously.',
    dteExit: 'Days To Expiry cutoff for positional NRML index trades.',
    banList: 'Comma-separated symbols blocked from new entries (e.g., ZEEL, SAIL) when under NSE F&O ban.',
    delivery: 'Zerodha physical settlement rules: Stock Longs exit by E-4 15:15 IST (before staggered margin ramp). Stock Shorts are exempt from E-4..E-2 and exit by E-1 15:15 IST.',
    liquidity: '5-Level Order-Book Depth Guard: Blocks entries with wide Bid-Ask spreads, shallow levels 1–3 depth, or > 2% sweep deviation from LTP. Caps LIMIT orders snapped to ₹0.05 tick.',
    phoenix: 'Pre-Flight Round Budgeter: Calculates peak margin + planned cumulative SL losses + 15% buffer. Auto-downscales rounds (8R→4R→2R) or lots to fit capital & 80% Kill Switch cap — never loosens stop-losses.',
  },
} as const;

export const STRATEGY_META: Record<StrategyID, { short: string; label: string; desc: string; group: 'primary' | 'safety' | 'legacy' }> = {
  P1: { short: '7D Short ATM', label: 'P1 · Short 7-DTE ATM (PT 40%)', desc: '0.75×Y SL · 40% PT · Weekly NIFTY', group: 'primary' },
  P2: { short: 'Phoenix-8', label: 'P2 · Long v3 Phoenix-8', desc: '0.50×Y SL · MFE Lock · up to 8R', group: 'primary' },
  P3: { short: 'CE Long 4R', label: 'P3 · CE Long 7-DTE + Phx-4R', desc: '40% SL · OTM+1 Short CE recovery', group: 'primary' },
  P4: { short: 'CE Short 4R', label: 'P4 · CE Short 7-DTE + Phx-4R', desc: '40% SL · Stock short OK to E-1', group: 'primary' },
  P5: { short: 'CFG_120251', label: 'P5 · CFG_120251 DTE-20', desc: 'Cheap [2–4%] · PT +15% · Exit 10D', group: 'primary' },
  S0: { short: 'Cash', label: 'S0 · Cash / Stand Aside', desc: 'Safe harbor — no new entries', group: 'safety' },
  S1: { short: 'Iron Fly', label: 'S1 · Hedged Iron Fly', desc: 'Legacy neutral defined-risk fly', group: 'legacy' },
  S2: { short: 'Straddle', label: 'S2 · Long Straddle', desc: 'Legacy ORB/VIX breakout play', group: 'legacy' },
  S3: { short: 'Spread', label: 'S3 · Directional Spread', desc: 'Legacy ORB + VWAP credit spread', group: 'legacy' },
};

export const PRIMARY_STRATEGIES: StrategyID[] = ['P1', 'P2', 'P3', 'P4', 'P5'];
export const LEGACY_STRATEGIES: StrategyID[] = ['S1', 'S2', 'S3'];

export const STRESS_SCENARIOS = [
  {
    id: 'flash_crash' as const,
    title: 'Flash Crash',
    badge: 'Kill Switch Test',
    accent: 'rose' as const,
    desc: 'Sudden 2.6% drop + IV spike in 5 minutes. Proves Kill Switch fires, sequences short buybacks before wings, and locks trading.',
  },
  {
    id: 'vix_surge' as const,
    title: 'VIX Surge',
    badge: 'Risk Guard Test',
    accent: 'amber' as const,
    desc: 'Rapid India VIX expansion from 13.5 to 22.8 mid-session. Proves AI/risk engine blocks short-gamma entries.',
  },
  {
    id: 'whipsaw_chop' as const,
    title: 'Whipsaw Chop',
    badge: 'Discipline Test',
    accent: 'indigo' as const,
    desc: 'Repeated fake breakouts across VWAP/ORB. Proves stop-loss discipline and strict VirtualClock determinism.',
  },
  {
    id: 'ai_outage' as const,
    title: 'AI Outage (HTTP 503)',
    badge: 'Fail-Closed Test',
    accent: 'emerald' as const,
    desc: 'Simulates Gemini/Claude returning HTTP 503 & bad JSON. Proves safe fallback to S0 Cash while stops remain active.',
  },
  {
    id: 'illiquid_exit' as const,
    title: 'Illiquid Exit Vacuum',
    badge: 'Chasing Exit Test',
    accent: 'rose' as const,
    desc: 'Widens Bid-Ask to 20% and empties depth levels on exit. Proves Chasing LIMIT ladder exhausts cleanly and triggers EXIT_PENDING_MANUAL.',
  },
];
