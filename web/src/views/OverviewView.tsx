import { useState } from 'react';
import {
  AlertOctagon,
  ChevronDown,
  ChevronUp,
  OctagonX,
  Radio,
  History,
  Zap,
  Sparkles,
  Hand,
  ShieldAlert,
  TrendingUp,
  TrendingDown,
  RotateCcw,
  Trash2,
  Database,
} from 'lucide-react';
import type { DashboardState, ExecutionMode, InstrumentInfo, ProductType, SelectionMode, StrategyID } from '../types';
import { formatINR, formatPrice } from '../lib/format';
import { HELP, STRATEGY_META } from '../data/helpText';
import { InfoTooltip } from '../components/InfoTooltip';
import { Sparkline } from '../components/Sparkline';

interface OverviewViewProps {
  state: DashboardState;
  instruments: InstrumentInfo[];
  onSwitchMode: (mode: ExecutionMode) => void;
  onSwitchUnderlying: (symbol: string) => void;
  onUpdateControl: (sel: SelectionMode, strat: StrategyID, product: ProductType, expiryMode?: 'auto_roll' | 'nearest' | 'next') => void;
  onTripKillSwitch: () => void;
  onResetKillSwitch: (ack: boolean) => void;
  onClearMode: (scope: 'live-dry' | 'replay' | 'stress') => void;
  onNavigateLab: () => void;
}

export function OverviewView({
  state,
  instruments,
  onSwitchMode,
  onSwitchUnderlying,
  onUpdateControl,
  onTripKillSwitch,
  onResetKillSwitch,
  onClearMode,
  onNavigateLab,
}: OverviewViewProps) {
  const [expandedLeg, setExpandedLeg] = useState<string | null>(null);
  const [killAck, setKillAck] = useState(false);
  const [confirmKill, setConfirmKill] = useState(false);
  const [confirmClear, setConfirmClear] = useState(false);

  const mtmPositive = state.mtm >= 0;
  const strategies: StrategyID[] = ['S0', 'S1', 'S2', 'S3'];

  const roomLabel =
    state.mode === 'live-dry'
      ? 'LIVE DRY-RUN ROOM'
      : state.mode === 'replay'
      ? 'REPLAY ROOM (VIRTUAL)'
      : 'STRESS LAB ROOM (SYNTHETIC)';

  const qualityBadge = (q?: string) => {
    switch (q) {
      case 'LIVE_KITE_OPTIONS':
        return { text: 'REAL KITE OPTIONS', cls: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30' };
      case 'KITE_HISTORICAL':
        return { text: 'REAL KITE CANDLES', cls: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30' };
      case 'LIVE_SPOT_MODEL':
        return { text: 'LIVE SPOT + MODEL OPT', cls: 'bg-amber-500/15 text-amber-300 border-amber-500/30' };
      case 'LOCAL_FILE':
        return { text: 'LOCAL CSV/JSON', cls: 'bg-sky-500/15 text-sky-300 border-sky-500/30' };
      case 'SYNTHETIC_SAMPLE':
        return { text: 'SYNTHETIC FALLBACK', cls: 'bg-amber-500/15 text-amber-300 border-amber-500/30' };
      case 'SYNTHETIC_STRESS':
        return { text: 'SYNTHETIC SHOCK', cls: 'bg-rose-500/15 text-rose-300 border-rose-500/30' };
      default:
        return null;
    }
  };

  const qb = qualityBadge(state.snapshot?.data_quality);

  const formatCountdown = (sec: number) => {
    if (sec <= 0) return 'due';
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return m > 0 ? `${m}m ${s}s` : `${s}s`;
  };

  return (
    <div className="space-y-5">
      {/* Persistent Recovery Banner when Kill Switch is Tripped */}
      {state.kill_switch.tripped && (
        <div className="rounded-2xl border border-rose-500/40 bg-rose-500/10 p-4 md:p-5 space-y-3">
          <div className="flex items-start gap-3">
            <AlertOctagon className="w-5 h-5 text-rose-400 shrink-0 mt-0.5" />
            <div className="space-y-1 flex-1">
              <h2 className="text-sm font-semibold text-rose-200">
                [{roomLabel}] Kill Switch Tripped — Locked
              </h2>
              <p className="text-xs text-rose-100/80 leading-relaxed">
                {state.kill_switch.reason || 'Daily MTM loss limit breached.'}{' '}
                Only this room ({state.mode}) is locked. Other rooms stay independent.
              </p>
              <p className="text-[11px] font-mono text-rose-300/70">
                Lock file: {state.kill_switch.lock_file}
              </p>
            </div>
          </div>
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 pt-2 border-t border-rose-500/20">
            <label className="inline-flex items-center gap-2 text-xs text-rose-100 cursor-pointer select-none">
              <input
                type="checkbox"
                checked={killAck}
                onChange={(e) => setKillAck(e.target.checked)}
                className="rounded border-rose-400/50 bg-transparent accent-rose-500"
              />
              I reviewed the loss and want to re-arm {state.mode}
            </label>
            <button
              disabled={!killAck}
              onClick={() => {
                onResetKillSwitch(true);
                setKillAck(false);
              }}
              className="inline-flex items-center justify-center gap-1.5 rounded-xl bg-rose-600 hover:bg-rose-500 disabled:opacity-40 px-4 py-2 text-xs font-semibold text-white transition-colors"
            >
              <RotateCcw className="w-3.5 h-3.5" />
              Acknowledge &amp; Reset Lock
            </button>
          </div>
        </div>
      )}

      {/* Hero MTM, Room Isolation Banner, Capital & Sparkline */}
      <section className="glass-card rounded-2xl p-5 md:p-6 space-y-5">
        <div className="flex flex-wrap items-center justify-between gap-2 pb-3 border-b border-white/6">
          <div className="flex flex-wrap items-center gap-2">
            <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[10px] font-bold tracking-wider bg-indigo-500/15 text-indigo-200 border border-indigo-500/30">
              {roomLabel}
            </span>
            {qb && (
              <span className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-full text-[10px] font-semibold border ${qb.cls}`}>
                <Database className="w-3 h-3" />
                {qb.text}
              </span>
            )}
            {state.snapshot?.is_stock && (
              <span className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full text-[10px] font-semibold border bg-amber-500/15 text-amber-300 border-amber-500/30">
                STOCK F&amp;O • PHYSICAL SETTLEMENT
              </span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {instruments.length > 0 && (
              <select
                value={state.snapshot?.underlying || 'NIFTY'}
                onChange={(e) => onSwitchUnderlying(e.target.value)}
                aria-label="Underlying instrument"
                className="rounded-lg bg-[#0D1119] border border-white/12 px-2.5 py-1 text-[11px] font-mono text-white focus:outline-none focus:border-indigo-500/60"
              >
                <optgroup label="Indices (Cash-Settled)">
                  {instruments.filter((i) => i.category === 'INDEX').map((i) => (
                    <option key={i.symbol} value={i.symbol}>
                      {i.symbol} (Lot {i.default_lot_size})
                    </option>
                  ))}
                </optgroup>
                <optgroup label="Top NIFTY 50 Stocks (F&O)">
                  {instruments.filter((i) => i.category === 'STOCK').map((i) => (
                    <option key={i.symbol} value={i.symbol}>
                      {i.symbol} (Lot {i.default_lot_size})
                    </option>
                  ))}
                </optgroup>
              </select>
            )}
            <button
              onClick={() => setConfirmClear(true)}
              className="inline-flex items-center gap-1.5 rounded-lg bg-white/5 hover:bg-rose-500/15 border border-white/8 hover:border-rose-500/30 px-2.5 py-1 text-[11px] font-medium text-zinc-300 hover:text-rose-200 transition-colors"
            >
              <Trash2 className="w-3 h-3" />
              Clear {state.mode} data
            </button>
          </div>
        </div>

        {state.snapshot?.data_note && (
          <div className="rounded-xl bg-white/[0.025] border border-white/6 px-3 py-2 text-[11px] text-zinc-400">
            {state.snapshot.data_note}
          </div>
        )}

        <div className="flex flex-col sm:flex-row sm:items-start justify-between gap-4">
          <div className="space-y-1">
            <div className="flex items-center gap-1.5 text-xs text-zinc-400">
              <span>{state.mode} Net MTM ({state.effective_dry_run ? 'Dry-Run' : 'Live'})</span>
              <InfoTooltip
                title="Isolated Room MTM"
                text="Each room (Live Dry, Replay, Stress) keeps its own separate P&L, positions, equity curve, and Kill Switch. Replay losses never leak into Live Dry-Run."
              />
            </div>
            <div className="flex items-baseline gap-3">
              <span
                className={`text-3xl md:text-4xl font-semibold font-mono tabular-nums tracking-tight ${
                  mtmPositive ? 'text-emerald-400' : 'text-rose-400'
                }`}
              >
                {formatINR(state.mtm, true)}
              </span>
              <span className={`text-xs font-mono font-semibold ${mtmPositive ? 'text-emerald-400/80' : 'text-rose-400/80'}`}>
                ({state.return_pct >= 0 ? '+' : ''}{state.return_pct.toFixed(2)}%)
              </span>
              {mtmPositive ? (
                <TrendingUp className="w-5 h-5 text-emerald-400/80" />
              ) : (
                <TrendingDown className="w-5 h-5 text-rose-400/80" />
              )}
            </div>
            {state.snapshot && (
              <div className="text-xs font-mono text-zinc-400 tabular-nums pt-0.5">
                {state.snapshot.underlying}{' '}
                <span className="text-zinc-100">{formatPrice(state.snapshot.spot)}</span>
                <span className="mx-2 text-zinc-700">|</span>
                VIX <span className="text-zinc-200">{state.snapshot.vix.toFixed(2)}</span>
                <span className="mx-2 text-zinc-700">|</span>
                Exp <span className="text-zinc-200">{state.snapshot.expiry} ({state.snapshot.dte}d)</span>
                <span className="mx-2 text-zinc-700">|</span>
                Lot <span className="text-zinc-200">{state.snapshot.lot_size}</span>
              </div>
            )}
          </div>

          <button
            onClick={() => setConfirmKill(true)}
            className="shrink-0 inline-flex items-center justify-center gap-2 rounded-xl bg-rose-500/15 hover:bg-rose-500/25 border border-rose-500/35 px-4 py-2.5 text-xs font-semibold text-rose-200 transition-colors"
          >
            <OctagonX className="w-4 h-4 text-rose-400" />
            Emergency Kill Switch
          </button>
        </div>

        <Sparkline points={state.equity_curve} height={145} showBaseline={state.mode !== 'live-dry'} />

        {/* Virtual Funds / Dry-Run Capital Strip */}
        <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 pt-1">
          <StatTile label="Allotted Capital" value={formatINR(state.capital_allocated_inr)} />
          <StatTile label="Margin Used" value={formatINR(state.margin_used_inr)} />
          <StatTile label="Available Funds" value={formatINR(state.available_funds_inr)} tone="pos" />
          <StatTile label="Current Equity" value={formatINR(state.current_equity_inr)} tone={state.mtm >= 0 ? 'pos' : 'neg'} />
        </div>

        <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
          <StatTile label="Realized" value={formatINR(state.realized_pnl, true)} tone={state.realized_pnl >= 0 ? 'pos' : 'neg'} />
          <StatTile label="Unrealized" value={formatINR(state.unrealized_pnl, true)} tone={state.unrealized_pnl >= 0 ? 'pos' : 'neg'} />
          <StatTile label="Charges Paid" value={formatINR(state.total_charges)} />
          <StatTile label="Kill Loss Limit" value={`-${formatINR(state.kill_switch.loss_limit)}`} />
        </div>
      </section>

      {/* Mode Switcher + Strategy Control */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-5">
        <section className="glass-card rounded-2xl p-5 space-y-4 lg:col-span-5">
          <div className="flex items-center justify-between">
            <h2 className="text-sm font-semibold text-white">
              Execution Room
              <InfoTooltip
                title="Three Isolated Rooms"
                text="Live Dry, Replay, and Stress each have separate P&L, positions, and Kill Switches. Change allotted Dry-Run funds anytime in Settings."
              />
            </h2>
            <span className="text-[10px] font-mono text-zinc-500 uppercase tracking-wider">
              {state.running ? (state.paused ? 'PAUSED' : 'RUNNING') : 'IDLE'}
            </span>
          </div>

          <div className="grid grid-cols-3 gap-2">
            {(
              [
                { id: 'live-dry', label: 'Live Dry', icon: Radio },
                { id: 'replay', label: 'Replay', icon: History },
                { id: 'stress', label: 'Stress', icon: Zap },
              ] as const
            ).map(({ id, label, icon: Icon }) => {
              const active = state.mode === id;
              return (
                <button
                  key={id}
                  onClick={() => (id === 'live-dry' ? onSwitchMode('live-dry') : onNavigateLab())}
                  className={`flex flex-col items-center gap-1.5 rounded-xl px-2 py-3 text-xs font-medium border transition-colors ${
                    active
                      ? 'bg-amber-500/12 border-amber-500/35 text-amber-200'
                      : 'bg-white/[0.02] border-white/8 text-zinc-400 hover:text-zinc-100 hover:border-white/15'
                  }`}
                >
                  <Icon className="w-4 h-4" />
                  <span className="inline-flex items-center">
                    {label}
                    <InfoTooltip title={label} text={HELP.modes[id]} />
                  </span>
                </button>
              );
            })}
          </div>

          <div className="pt-2 border-t border-white/6 flex items-center justify-between gap-3">
            <div className="text-xs text-zinc-400">
              Product Type
              <InfoTooltip title="MIS vs NRML" text={`${HELP.products.MIS} — ${HELP.products.NRML}`} />
            </div>
            <div className="inline-flex rounded-xl bg-[#0D1119] p-1 border border-white/8">
              {(['MIS', 'NRML'] as ProductType[]).map((prod) => (
                <button
                  key={prod}
                  onClick={() => onUpdateControl(state.selection_mode, state.manual_strategy, prod)}
                  className={`px-3 py-1 rounded-lg text-xs font-semibold transition-colors ${
                    state.product === prod
                      ? 'bg-indigo-600 text-white'
                      : 'text-zinc-400 hover:text-zinc-200'
                  }`}
                >
                  {prod}
                </button>
              ))}
            </div>
          </div>
          <div className="pt-2 border-t border-white/6 flex items-center justify-between gap-3">
            <div className="text-xs text-zinc-400">
              Expiry Mode
              <InfoTooltip
                title="Current vs Next Expiry"
                text="Auto Roll uses the nearest expiry when safe, and automatically switches to the next weekly/monthly expiry when DTE <= nrml_min_dte_exit. Nearest locks to expiries[0]. Next locks to expiries[1] (next month for stocks)."
              />
            </div>
            <div className="inline-flex rounded-xl bg-[#0D1119] p-1 border border-white/8">
              {(
                [
                  { id: 'auto_roll', label: 'Auto' },
                  { id: 'nearest', label: 'Nearest' },
                  { id: 'next', label: 'Next' },
                ] as const
              ).map((em) => (
                <button
                  key={em.id}
                  onClick={() => onUpdateControl(state.selection_mode, state.manual_strategy, state.product, em.id)}
                  className={`px-2.5 py-1 rounded-lg text-[11px] font-semibold transition-colors ${
                    state.expiry_mode === em.id
                      ? 'bg-emerald-600 text-white'
                      : 'text-zinc-400 hover:text-zinc-200'
                  }`}
                >
                  {em.label}
                </button>
              ))}
            </div>
          </div>

          <p className="text-[11px] text-zinc-500 leading-relaxed">
            Switching MIS/NRML affects <strong>new entries only</strong> (existing legs keep their original product) and does <strong>not</strong> change AI regime decisions.
          </p>
        </section>

        <section className="glass-card rounded-2xl p-5 space-y-4 lg:col-span-7">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-white">
              Strategy Control
              <InfoTooltip title="Auto AI vs Manual Override" text={HELP.controls.selectionMode} />
            </h2>
            <div className="flex items-center gap-2">
              {state.selection_mode === 'AUTO' && (
                <span className="text-[10px] font-mono text-zinc-400">
                  AI every {state.ai_scan_interval_min}m (next: {formatCountdown(state.next_ai_check_in_sec)})
                </span>
              )}
              <span
                className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[11px] font-semibold ${
                  state.selection_mode === 'AUTO'
                    ? 'bg-indigo-500/15 text-indigo-300 border border-indigo-500/30'
                    : 'bg-zinc-800 text-zinc-200 border border-white/15'
                }`}
              >
                {state.selection_mode === 'AUTO' ? (
                  <>
                    <Sparkles className="w-3 h-3" /> AUTO (AI) → {state.active_strategy}
                  </>
                ) : (
                  <>
                    <Hand className="w-3 h-3" /> MANUAL → {state.manual_strategy}
                  </>
                )}
              </span>
            </div>
          </div>

          <div className="grid grid-cols-2 gap-2">
            <button
              onClick={() => onUpdateControl('AUTO', state.manual_strategy, state.product)}
              className={`flex items-center justify-center gap-2 rounded-xl py-2.5 px-3 text-xs font-semibold border transition-colors ${
                state.selection_mode === 'AUTO'
                  ? 'bg-indigo-500/15 border-indigo-500/40 text-indigo-200'
                  : 'bg-white/[0.02] border-white/8 text-zinc-400 hover:text-zinc-200'
              }`}
            >
              <Sparkles className="w-3.5 h-3.5" />
              Auto AI-Regime
            </button>
            <button
              onClick={() => onUpdateControl('MANUAL', state.active_strategy, state.product)}
              className={`flex items-center justify-center gap-2 rounded-xl py-2.5 px-3 text-xs font-semibold border transition-colors ${
                state.selection_mode === 'MANUAL'
                  ? 'bg-emerald-500/12 border-emerald-500/35 text-emerald-200'
                  : 'bg-white/[0.02] border-white/8 text-zinc-400 hover:text-zinc-200'
              }`}
            >
              <Hand className="w-3.5 h-3.5" />
              Manual Override
            </button>
          </div>

          <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
            {strategies.map((sid) => {
              const meta = STRATEGY_META[sid];
              const isSelected = state.selection_mode === 'MANUAL' && state.manual_strategy === sid;
              const isArmedByAI = state.selection_mode === 'AUTO' && state.active_strategy === sid;
              return (
                <button
                  key={sid}
                  onClick={() => onUpdateControl('MANUAL', sid, state.product)}
                  className={`text-left rounded-xl p-3 border transition-colors ${
                    isSelected
                      ? 'bg-emerald-500/12 border-emerald-500/40'
                      : isArmedByAI
                      ? 'bg-indigo-500/12 border-indigo-500/40'
                      : 'bg-white/[0.02] border-white/8 hover:border-white/15'
                  }`}
                >
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-mono font-semibold text-white">{sid}</span>
                    <InfoTooltip title={meta.label} text={HELP.strategies[sid]} />
                  </div>
                  <div className="text-xs font-medium text-zinc-200 mt-1">{meta.short}</div>
                  <div className="text-[10px] text-zinc-500 mt-0.5 leading-snug">{meta.desc}</div>
                </button>
              );
            })}
          </div>
        </section>
      </div>

      {/* Active Positions */}
      <section className="glass-card rounded-2xl p-5 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-white">
            Active Positions ({state.positions.length})
          </h2>
          <span className="text-xs text-zinc-500 font-mono">
            Entries today: {state.entries_today}/{state.max_entries_per_day} · Cooldown: {state.reentry_cooldown_min}m · Orders: {state.daily_order_count}
          </span>
        </div>

        {state.positions.length === 0 ? (
          <div className="rounded-xl border border-dashed border-white/10 py-8 text-center text-xs text-zinc-500">
            No open option legs in <strong>{state.mode}</strong>. Standing safe in {state.active_strategy === 'S0' ? 'S0 Cash' : 'monitoring mode'}.
          </div>
        ) : (
          <div className="space-y-2.5">
            {state.positions.map((leg) => {
              const open = expandedLeg === leg.id;
              const pos = leg.unrealized_pnl >= 0;
              return (
                <div key={leg.id} className="rounded-xl border border-white/8 bg-white/[0.02] overflow-hidden">
                  <button
                    onClick={() => setExpandedLeg(open ? null : leg.id)}
                    className="w-full px-4 py-3 flex items-center justify-between gap-3 text-left hover:bg-white/[0.02]"
                  >
                    <div className="flex items-center gap-3 min-w-0">
                      <span
                        className={`px-2 py-0.5 rounded-md text-[10px] font-bold font-mono shrink-0 ${
                          leg.side === 'SELL'
                            ? 'bg-rose-500/15 text-rose-300 border border-rose-500/25'
                            : 'bg-emerald-500/15 text-emerald-300 border border-emerald-500/25'
                        }`}
                      >
                        {leg.side}
                      </span>
                      <div className="min-w-0">
                        <div className="text-xs sm:text-sm font-mono font-medium text-white truncate">
                          {leg.tradingsymbol}
                        </div>
                        <div className="text-[11px] text-zinc-500">
                          {leg.strategy} · {leg.product} · {leg.lots} lot{leg.lots > 1 ? 's' : ''} ({leg.quantity} qty)
                        </div>
                      </div>
                    </div>
                    <div className="flex items-center gap-3 shrink-0">
                      <div className="text-right">
                        <div className={`text-xs sm:text-sm font-mono font-semibold tabular-nums ${pos ? 'text-emerald-400' : 'text-rose-400'}`}>
                          {formatINR(leg.unrealized_pnl, true)}
                        </div>
                        <div className="text-[10px] font-mono text-zinc-500 tabular-nums">
                          {formatPrice(leg.entry_price)} → {formatPrice(leg.current_price)}
                        </div>
                      </div>
                      {open ? <ChevronUp className="w-4 h-4 text-zinc-500" /> : <ChevronDown className="w-4 h-4 text-zinc-500" />}
                    </div>
                  </button>

                  {open && (
                    <div className="px-4 pb-3.5 pt-2 border-t border-white/6 grid grid-cols-2 sm:grid-cols-4 gap-3 text-xs bg-black/20">
                      <div>
                        <div className="text-[10px] text-zinc-500">Entry Price</div>
                        <div className="font-mono text-zinc-200 tabular-nums">₹{formatPrice(leg.entry_price)}</div>
                      </div>
                      <div>
                        <div className="text-[10px] text-zinc-500">Leg Stop Loss</div>
                        <div className="font-mono text-amber-300 tabular-nums">
                          {leg.stop_loss_price > 0 ? `₹${formatPrice(leg.stop_loss_price)}` : '—'}
                        </div>
                      </div>
                      <div>
                        <div className="text-[10px] text-zinc-500">Charges Paid</div>
                        <div className="font-mono text-zinc-300 tabular-nums">{formatINR(leg.charges_paid)}</div>
                      </div>
                      <div>
                        <div className="text-[10px] text-zinc-500">GTT Trigger</div>
                        <div className="font-mono text-indigo-300 tabular-nums">
                          {leg.gtt_trigger_price > 0 ? `₹${formatPrice(leg.gtt_trigger_price)}` : 'MIS'}
                        </div>
                      </div>
                      {leg.gtt_preview && (
                        <div className="col-span-2 sm:col-span-4 text-[10px] font-mono text-zinc-400 bg-black/30 rounded-lg p-2 break-all">
                          {leg.gtt_preview}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Kill Switch Confirm Modal */}
      {confirmKill && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 backdrop-blur-sm p-4">
          <div className="glass-card max-w-sm w-full rounded-2xl p-5 space-y-4 border border-rose-500/30">
            <div className="flex items-start gap-3">
              <div className="w-9 h-9 rounded-xl bg-rose-500/15 flex items-center justify-center shrink-0">
                <ShieldAlert className="w-5 h-5 text-rose-400" />
              </div>
              <div>
                <h3 className="text-sm font-semibold text-white">Trigger Kill Switch ({state.mode})?</h3>
                <p className="text-xs text-zinc-400 mt-1 leading-relaxed">
                  Squares off all {state.positions.length} open leg(s) in <strong>{state.mode}</strong> and locks this room until you reset it.
                </p>
              </div>
            </div>
            <div className="flex justify-end gap-2">
              <button onClick={() => setConfirmKill(false)} className="rounded-xl px-4 py-2 text-xs font-medium text-zinc-300 bg-white/5 hover:bg-white/10">
                Cancel
              </button>
              <button
                onClick={() => {
                  onTripKillSwitch();
                  setConfirmKill(false);
                }}
                className="rounded-xl px-4 py-2 text-xs font-semibold text-white bg-rose-600 hover:bg-rose-500"
              >
                Yes, Lock &amp; Square Off
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Clear Room Data Confirm Modal */}
      {confirmClear && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 backdrop-blur-sm p-4">
          <div className="glass-card max-w-sm w-full rounded-2xl p-5 space-y-4 border border-white/15">
            <div>
              <h3 className="text-sm font-semibold text-white">Clear all {state.mode} data?</h3>
              <p className="text-xs text-zinc-400 mt-1 leading-relaxed">
                Erases open legs, orders, closed trades, equity curve, and Kill Switch lock for <strong>{state.mode}</strong> only. Your Kite login, settings, and other rooms are untouched.
              </p>
            </div>
            <div className="flex justify-end gap-2">
              <button onClick={() => setConfirmClear(false)} className="rounded-xl px-4 py-2 text-xs font-medium text-zinc-300 bg-white/5 hover:bg-white/10">
                Cancel
              </button>
              <button
                onClick={() => {
                  onClearMode(state.mode);
                  setConfirmClear(false);
                }}
                className="rounded-xl px-4 py-2 text-xs font-semibold text-white bg-rose-600 hover:bg-rose-500"
              >
                Clear {state.mode}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function StatTile({ label, value, tone }: { label: string; value: string; tone?: 'pos' | 'neg' }) {
  const color = tone === 'pos' ? 'text-emerald-300' : tone === 'neg' ? 'text-rose-300' : 'text-zinc-200';
  return (
    <div className="rounded-xl bg-white/[0.025] border border-white/6 px-3.5 py-2.5">
      <div className="text-[10px] text-zinc-500 uppercase tracking-wider">{label}</div>
      <div className={`text-sm font-mono font-semibold tabular-nums mt-0.5 ${color}`}>{value}</div>
    </div>
  );
}
