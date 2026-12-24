import { useEffect, useState } from 'react';
import {
  Play,
  Pause,
  StepForward,
  Square,
  History,
  Zap,
  ShieldAlert,
  TrendingUp,
  Shuffle,
  WifiOff,
  Download,
  Trash2,
  Search,
  RefreshCw,
  ChevronDown,
  ChevronUp,
} from 'lucide-react';
import { apiFetch, downloadEventsLog } from '../lib/api';
import { formatDateTimeIST, formatINR } from '../lib/format';
import { HELP, STRESS_SCENARIOS } from '../data/helpText';
import type { AIMode, BhavcopyStatus, DashboardState, EngineEvent, InstrumentInfo, StressScenario } from '../types';
import { InfoTooltip } from '../components/InfoTooltip';
import { Sparkline } from '../components/Sparkline';

interface LabViewProps {
  state: DashboardState;
  instruments: InstrumentInfo[];
  onRefresh: () => void;
  onToast: (kind: 'success' | 'warn' | 'error', msg: string) => void;
}

export function LabView({ state, instruments, onRefresh, onToast }: LabViewProps) {
  const [fromDate, setFromDate] = useState('2026-12-22');
  const [toDate, setToDate] = useState('2026-12-22');
  const [replayScope, setReplayScope] = useState<'universe' | 'single'>('universe');
  const [replaySource, setReplaySource] = useState<'bhavcopy' | 'candles'>(
    state.bhavcopy_available ? 'bhavcopy' : 'candles'
  );
  const [singleSymbol, setSingleSymbol] = useState(state.snapshot?.underlying || 'NIFTY');
  const [speed, setSpeed] = useState(60);
  const [aiMode, setAIMode] = useState<AIMode>('mock');
  const [events, setEvents] = useState<EngineEvent[]>([]);
  const [eventsTotal, setEventsTotal] = useState(0);
  const [eventsLimit, setEventsLimit] = useState(250);
  const [eventsHasMore, setEventsHasMore] = useState(false);
  const [evCategory, setEvCategory] = useState('ALL');
  const [evSearch, setEvSearch] = useState('');
  const [allRooms, setAllRooms] = useState(false);
  const [bhavStatus, setBhavStatus] = useState<BhavcopyStatus | null>(null);
  const [showSyncOpts, setShowSyncOpts] = useState(false);
  const [syncLookback, setSyncLookback] = useState(7);
  const [syncFrom, setSyncFrom] = useState('');
  const [syncTo, setSyncTo] = useState('');
  const [syncIncludeBan, setSyncIncludeBan] = useState(true);
  const [syncForce, setSyncForce] = useState(false);
  const [syncWasRunning, setSyncWasRunning] = useState(false);

  const loadBhavStatus = async () => {
    try {
      const s = await apiFetch<BhavcopyStatus>('/api/bhavcopy/status');
      setBhavStatus(s);
      return s;
    } catch {
      return null;
    }
  };

  useEffect(() => {
    loadBhavStatus();
  }, []);

  useEffect(() => {
    if (!bhavStatus?.in_progress) {
      if (syncWasRunning) {
        setSyncWasRunning(false);
        onToast(
          bhavStatus?.last_error ? 'warn' : 'success',
          `Bhavcopy sync finished: ${bhavStatus?.last_result || 'done'}${bhavStatus?.last_error ? ` (${bhavStatus.last_error})` : ''}`
        );
        onRefresh();
      }
      return;
    }
    setSyncWasRunning(true);
    const id = setInterval(() => {
      loadBhavStatus();
    }, 1500);
    return () => clearInterval(id);
  }, [bhavStatus?.in_progress, bhavStatus?.last_result, bhavStatus?.last_error, syncWasRunning]);

  const triggerSync = async (useRange: boolean) => {
    try {
      const payload: Record<string, unknown> = {
        force: syncForce,
        sync_fo_ban: syncIncludeBan,
      };
      if (useRange && (syncFrom || syncTo)) {
        if (syncFrom) payload.from_date = syncFrom;
        if (syncTo) payload.to_date = syncTo;
      } else {
        payload.lookback_days = syncLookback;
      }
      const res = await apiFetch<{ status: BhavcopyStatus }>('/api/bhavcopy/sync', {
        method: 'POST',
        body: JSON.stringify(payload),
      });
      setBhavStatus(res.status);
      setSyncWasRunning(true);
      onToast('success', 'Bhavcopy sync started…');
    } catch (e) {
      onToast('warn', e instanceof Error ? e.message : 'Sync failed');
      loadBhavStatus();
    }
  };

  const loadEvents = async (limitOverride = eventsLimit, catOverride = evCategory, qOverride = evSearch, allOverride = allRooms) => {
    try {
      const params = new URLSearchParams({
        limit: String(limitOverride),
        offset: '0',
      });
      if (!allOverride) params.set('mode', state.mode);
      if (catOverride !== 'ALL') params.set('category', catOverride);
      if (qOverride.trim()) params.set('q', qOverride.trim());
      const res = await apiFetch<{ events: EngineEvent[]; total: number; has_more: boolean }>(
        `/api/events?${params.toString()}`
      );
      setEvents(res.events || []);
      setEventsTotal(res.total || 0);
      setEventsHasMore(!!res.has_more);
    } catch {
      // ignore
    }
  };

  useEffect(() => {
    if (state.bhavcopy_available) setReplaySource('bhavcopy');
  }, [state.bhavcopy_available]);

  useEffect(() => {
    loadEvents(eventsLimit, evCategory, evSearch, allRooms);
  }, [state.snapshot?.step_index, state.kill_switch.tripped, state.mode, eventsLimit, evCategory, evSearch, allRooms]);

  const clearLogs = async () => {
    if (!window.confirm('Clear all event log entries? (Trades, orders, positions, and settings stay safe.)')) return;
    try {
      await apiFetch('/api/events/clear', { method: 'POST' });
      setEvents([]);
      setEventsTotal(0);
      setEventsHasMore(false);
      onToast('success', 'Event logs cleared.');
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Clear logs failed');
    }
  };

  const exportLogs = async () => {
    try {
      await downloadEventsLog();
      onToast('success', 'Full event log (.log) downloaded.');
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Export failed');
    }
  };

  const startReplay = async () => {
    try {
      const end = toDate < fromDate ? fromDate : toDate;
      if (replayScope === 'single') {
        await apiFetch('/api/underlying', {
          method: 'POST',
          body: JSON.stringify({ symbol: singleSymbol }),
        });
      }
      await apiFetch('/api/mode', {
        method: 'POST',
        body: JSON.stringify({
          mode: 'replay',
          replay_scope: replayScope,
          replay_source: replaySource,
          symbols: replayScope === 'single' ? [singleSymbol] : undefined,
          from_date: fromDate,
          to_date: end,
          speed,
          ai_mode: aiMode,
          reset_kill_switch: true,
        }),
      });
      onToast(
        'success',
        `${replayScope === 'universe' ? 'Universe Auto-Scan' : singleSymbol} replay started (${fromDate}${end !== fromDate ? ` → ${end}` : ''}, ${speed === 0 ? 'Max' : speed + 'x'}).`
      );
      onRefresh();
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Replay start failed');
    }
  };

  const clearRoom = async (scope: 'replay' | 'stress') => {
    try {
      await apiFetch('/api/system/clear', {
        method: 'POST',
        body: JSON.stringify({ scope }),
      });
      onToast('success', `Cleared ${scope} room data.`);
      onRefresh();
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Clear failed');
    }
  };

  const startStress = async (scenario: StressScenario) => {
    try {
      await apiFetch('/api/mode', {
        method: 'POST',
        body: JSON.stringify({
          mode: 'stress',
          scenario,
          speed,
          ai_mode: aiMode,
          reset_kill_switch: true,
        }),
      });
      onToast('warn', `Launched stress scenario: ${scenario}`);
      onRefresh();
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Stress launch failed');
    }
  };

  const simAction = async (action: 'pause' | 'resume' | 'step' | 'stop' | 'speed', newSpeed?: number) => {
    try {
      await apiFetch('/api/sim/control', {
        method: 'POST',
        body: JSON.stringify({ action, speed: newSpeed }),
      });
      if (newSpeed !== undefined) setSpeed(newSpeed);
      onRefresh();
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Control failed');
    }
  };

  const scenarioIcon = (id: StressScenario) => {
    switch (id) {
      case 'flash_crash':
        return ShieldAlert;
      case 'vix_surge':
        return TrendingUp;
      case 'whipsaw_chop':
        return Shuffle;
      case 'ai_outage':
        return WifiOff;
      case 'illiquid_exit':
        return ShieldAlert;
    }
  };

  const progress =
    state.snapshot && state.snapshot.total_steps > 0
      ? Math.round((state.snapshot.step_index / state.snapshot.total_steps) * 100)
      : 0;

  return (
    <div className="space-y-5">
      {/* Top Deck: Replay Config + Playback Controls */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-5">
        <section className="glass-card rounded-2xl p-5 space-y-4 lg:col-span-5">
          <div className="flex items-center gap-2">
            <History className="w-4 h-4 text-indigo-400" />
            <h2 className="text-sm font-semibold text-white">
              Historical Replay
              <InfoTooltip title="After-Hours Replay" text={HELP.modes.replay} />
            </h2>
          </div>

          <div className="space-y-2">
            <label className="block text-[11px] text-zinc-400">Data Source</label>
            <div className="grid grid-cols-1 gap-1.5 rounded-xl bg-[#0D1119] border border-white/10 p-1">
              <button
                type="button"
                disabled={!state.bhavcopy_available}
                onClick={() => setReplaySource('bhavcopy')}
                className={`rounded-lg px-2.5 py-1.5 text-left text-[11px] font-semibold transition-colors disabled:opacity-40 ${
                  replaySource === 'bhavcopy'
                    ? 'bg-emerald-600/25 text-emerald-200 border border-emerald-500/40'
                    : 'text-zinc-400 hover:text-zinc-200 border border-transparent'
                }`}
              >
                Real NSE Bhavcopy (Daily OHLC + GTT SL)
                {!state.bhavcopy_available && (
                  <span className="block text-[10px] font-normal text-zinc-500">Set bhavcopy_dir in Settings to enable</span>
                )}
              </button>
              <button
                type="button"
                onClick={() => setReplaySource('candles')}
                className={`rounded-lg px-2.5 py-1.5 text-left text-[11px] font-semibold transition-colors ${
                  replaySource === 'candles'
                    ? 'bg-amber-500/20 text-amber-200 border border-amber-500/35'
                    : 'text-zinc-400 hover:text-zinc-200 border border-transparent'
                }`}
              >
                Kite 1-Min Candles (Synthetic Option Chain)
              </button>
            </div>
            {replaySource === 'candles' && (
              <p className="rounded-lg bg-amber-500/10 border border-amber-500/25 px-2.5 py-1.5 text-[10px] text-amber-200">
                Option prices in 1-min candle replay are model-estimated (Black-Scholes). Use Real NSE Bhavcopy for Straddle Lab parity.
              </p>
            )}

            {/* Compact Bhavcopy Archive Status + Manual Sync */}
            <div className="rounded-xl bg-white/[0.025] border border-white/8 p-2.5 space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="text-[10px] font-mono text-zinc-300 leading-relaxed">
                  {bhavStatus?.available ? (
                    <>
                      <span className="text-emerald-300 font-semibold">Bhavcopy Archive:</span>{' '}
                      {bhavStatus.earliest_date} → {bhavStatus.latest_date} ({bhavStatus.file_count} days
                      {bhavStatus.auto_sync_enabled ? ` · Auto-sync ${bhavStatus.auto_sync_hhmm} IST` : ' · Auto-sync Off'})
                    </>
                  ) : (
                    <span className="text-zinc-400">Bhavcopy Archive: Empty ({bhavStatus?.bhavcopy_dir || 'auto'})</span>
                  )}
                  {bhavStatus?.fo_ban_latest_date && (
                    <span className="block text-zinc-500">
                      F&amp;O Ban: {bhavStatus.fo_ban_latest_date} ({bhavStatus.fo_ban_count})
                      {bhavStatus.disk_size_mb > 0 ? ` · ${bhavStatus.disk_size_mb} MB` : ''}
                    </span>
                  )}
                </div>
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    disabled={!!bhavStatus?.in_progress}
                    onClick={() => triggerSync(false)}
                    className="inline-flex items-center gap-1 rounded-lg bg-emerald-600/20 hover:bg-emerald-600/30 border border-emerald-500/35 disabled:opacity-50 px-2.5 py-1 text-[10px] font-semibold text-emerald-200 transition-colors"
                  >
                    <RefreshCw className={`w-3 h-3 ${bhavStatus?.in_progress ? 'animate-spin' : ''}`} />
                    {bhavStatus?.in_progress ? 'Syncing…' : 'Sync Now'}
                  </button>
                  <button
                    type="button"
                    onClick={() => setShowSyncOpts((v) => !v)}
                    className="inline-flex items-center gap-0.5 rounded-lg bg-white/5 hover:bg-white/10 border border-white/10 px-2 py-1 text-[10px] text-zinc-300"
                  >
                    Options
                    {showSyncOpts ? <ChevronUp className="w-3 h-3" /> : <ChevronDown className="w-3 h-3" />}
                  </button>
                </div>
              </div>
              {showSyncOpts && (
                <div className="pt-2 border-t border-white/8 space-y-2">
                  <div className="grid grid-cols-3 gap-2">
                    <label className="text-[10px] text-zinc-400">
                      Lookback (d)
                      <input
                        type="number"
                        min={1}
                        max={365}
                        value={syncLookback}
                        onChange={(e) => setSyncLookback(Number(e.target.value))}
                        className="mt-0.5 w-full rounded-lg bg-[#0D1119] border border-white/10 px-2 py-1 text-[10px] font-mono text-white"
                      />
                    </label>
                    <label className="text-[10px] text-zinc-400">
                      From
                      <input
                        type="date"
                        value={syncFrom}
                        onChange={(e) => setSyncFrom(e.target.value)}
                        className="mt-0.5 w-full rounded-lg bg-[#0D1119] border border-white/10 px-2 py-1 text-[10px] font-mono text-white"
                      />
                    </label>
                    <label className="text-[10px] text-zinc-400">
                      To
                      <input
                        type="date"
                        value={syncTo}
                        onChange={(e) => setSyncTo(e.target.value)}
                        className="mt-0.5 w-full rounded-lg bg-[#0D1119] border border-white/10 px-2 py-1 text-[10px] font-mono text-white"
                      />
                    </label>
                  </div>
                  <div className="flex flex-wrap items-center justify-between gap-2 text-[10px] text-zinc-300">
                    <div className="flex items-center gap-3">
                      <label className="inline-flex items-center gap-1 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={syncIncludeBan}
                          onChange={(e) => setSyncIncludeBan(e.target.checked)}
                          className="accent-indigo-500"
                        />
                        Include F&amp;O Ban
                      </label>
                      <label className="inline-flex items-center gap-1 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={syncForce}
                          onChange={(e) => setSyncForce(e.target.checked)}
                          className="accent-amber-500"
                        />
                        Force Re-download
                      </label>
                    </div>
                    <button
                      type="button"
                      disabled={!!bhavStatus?.in_progress}
                      onClick={() => triggerSync(true)}
                      className="rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-50 px-2.5 py-1 text-[10px] font-semibold text-white"
                    >
                      Sync Range
                    </button>
                  </div>
                </div>
              )}
            </div>
          </div>

          <div className="space-y-2">
            <label className="block text-[11px] text-zinc-400">Replay Scope</label>
            <div className="grid grid-cols-2 rounded-xl bg-[#0D1119] border border-white/10 p-0.5">
              <button
                type="button"
                onClick={() => setReplayScope('universe')}
                className={`rounded-lg py-1.5 text-[11px] font-semibold ${
                  replayScope === 'universe' ? 'bg-indigo-600 text-white' : 'text-zinc-400 hover:text-zinc-200'
                }`}
              >
                Universe Auto-Scan
              </button>
              <button
                type="button"
                onClick={() => setReplayScope('single')}
                className={`rounded-lg py-1.5 text-[11px] font-semibold ${
                  replayScope === 'single' ? 'bg-zinc-700 text-white' : 'text-zinc-400 hover:text-zinc-200'
                }`}
              >
                Single Symbol
              </button>
            </div>
            {replayScope === 'single' && instruments.length > 0 && (
              <select
                value={singleSymbol}
                onChange={(e) => setSingleSymbol(e.target.value)}
                aria-label="Single replay symbol"
                className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
              >
                {instruments.map((i) => (
                  <option key={i.symbol} value={i.symbol}>
                    {i.symbol} ({i.category}, Lot {i.default_lot_size})
                  </option>
                ))}
              </select>
            )}
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="block text-[11px] text-zinc-400 mb-1">From Date</label>
              <input
                type="date"
                value={fromDate}
                onChange={(e) => {
                  setFromDate(e.target.value);
                  if (e.target.value > toDate) setToDate(e.target.value);
                }}
                className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
              />
            </div>
            <div>
              <label className="block text-[11px] text-zinc-400 mb-1">To Date</label>
              <input
                type="date"
                value={toDate}
                min={fromDate}
                onChange={(e) => setToDate(e.target.value)}
                className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
              />
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3 items-end">
            <div>
              <label className="block text-[11px] text-zinc-400 mb-1">
                AI Mode
                <InfoTooltip title="Mock vs Live AI" text={HELP.controls.aiMode} />
              </label>
              <div className="grid grid-cols-2 rounded-xl bg-[#0D1119] border border-white/10 p-0.5">
                {(['mock', 'live'] as AIMode[]).map((m) => (
                  <button
                    key={m}
                    onClick={() => setAIMode(m)}
                    className={`rounded-lg py-1.5 text-[11px] font-semibold uppercase ${
                      aiMode === m ? 'bg-indigo-600 text-white' : 'text-zinc-400'
                    }`}
                  >
                    {m}
                  </button>
                ))}
              </div>
            </div>
            <button
              onClick={() => clearRoom('replay')}
              className="rounded-xl bg-white/5 hover:bg-rose-500/15 border border-white/8 py-2 text-[11px] font-medium text-zinc-300 hover:text-rose-200 transition-colors"
            >
              Clear Replay
            </button>
          </div>

          <div>
            <div className="flex items-center justify-between text-[11px] text-zinc-400 mb-1.5">
              <span>Playback Speed</span>
              <span className="font-mono text-zinc-200">{speed === 0 ? 'MAX' : `${speed}x`}</span>
            </div>
            <div className="grid grid-cols-4 gap-1.5">
              {[
                { val: 1, label: '1x' },
                { val: 10, label: '10x' },
                { val: 60, label: '60x' },
                { val: 0, label: 'Max' },
              ].map((s) => (
                <button
                  key={s.label}
                  onClick={() => {
                    setSpeed(s.val);
                    if (state.mode !== 'live-dry') simAction('speed', s.val);
                  }}
                  className={`rounded-lg py-1.5 text-xs font-mono font-medium border transition-colors ${
                    speed === s.val
                      ? 'bg-indigo-500/20 border-indigo-500/40 text-indigo-200'
                      : 'bg-white/[0.02] border-white/8 text-zinc-400 hover:text-white'
                  }`}
                >
                  {s.label}
                </button>
              ))}
            </div>
          </div>

          <button
            onClick={startReplay}
            className="w-full inline-flex items-center justify-center gap-2 rounded-xl bg-indigo-600 hover:bg-indigo-500 py-2.5 text-xs font-semibold text-white transition-colors"
          >
            <Play className="w-3.5 h-3.5" />
            Launch Replay Session
          </button>
        </section>

        {/* Live Equity Playback Panel */}
        <section className="glass-card rounded-2xl p-5 space-y-4 lg:col-span-7">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 className="text-sm font-semibold text-white">
                {state.snapshot?.session_label || 'Simulation Deck'}
              </h2>
              <p className="text-[11px] font-mono text-zinc-500">
                MTM: <span className={state.mtm >= 0 ? 'text-emerald-400' : 'text-rose-400'}>{formatINR(state.mtm, true)}</span>
                {' · '}
                Baseline: <span className="text-zinc-300">{formatINR(state.benchmark.raw_baseline_pnl, true)}</span>
                {state.snapshot && state.snapshot.total_steps > 0
                  ? ` · Step ${state.snapshot.step_index}/${state.snapshot.total_steps} (${progress}%)`
                  : ''}
              </p>
            </div>

            <div className="flex items-center gap-1.5">
              <button
                onClick={() => simAction(state.paused ? 'resume' : 'pause')}
                disabled={state.mode === 'live-dry'}
                className="p-2 rounded-xl bg-white/6 hover:bg-white/10 disabled:opacity-40 text-zinc-100"
                title={state.paused ? 'Resume' : 'Pause'}
              >
                {state.paused ? <Play className="w-4 h-4" /> : <Pause className="w-4 h-4" />}
              </button>
              <button
                onClick={() => simAction('step')}
                disabled={state.mode === 'live-dry'}
                className="p-2 rounded-xl bg-white/6 hover:bg-white/10 disabled:opacity-40 text-zinc-100"
                title="Step 1 candle"
              >
                <StepForward className="w-4 h-4" />
              </button>
              <button
                onClick={() => simAction('stop')}
                disabled={!state.running}
                className="p-2 rounded-xl bg-white/6 hover:bg-rose-500/20 disabled:opacity-40 text-zinc-100"
                title="Stop"
              >
                <Square className="w-4 h-4" />
              </button>
            </div>
          </div>

          <Sparkline points={state.equity_curve} height={155} showBaseline />

          {state.snapshot?.data_note && (
            <div className="rounded-xl bg-white/[0.025] border border-white/6 px-3 py-2 text-[11px] text-zinc-300">
              <span className="font-mono font-semibold text-indigo-300 mr-1.5">[{state.snapshot.data_quality}]</span>
              {state.snapshot.data_note}
            </div>
          )}

          {state.universe_sources && Object.keys(state.universe_sources).length > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {Object.entries(state.universe_sources)
                .sort(([a], [b]) => a.localeCompare(b))
                .map(([sym, src]) => {
                  const isReal = src !== 'SYNTHETIC_SAMPLE';
                  return (
                    <span
                      key={sym}
                      className={`px-2 py-0.5 rounded-full text-[10px] font-mono border ${
                        isReal
                          ? 'bg-emerald-500/12 text-emerald-200 border-emerald-500/30'
                          : 'bg-amber-500/12 text-amber-200 border-amber-500/30'
                      }`}
                    >
                      {sym}: {isReal ? 'REAL' : 'SYNTH'}
                    </span>
                  );
                })}
            </div>
          )}

          {state.snapshot && state.snapshot.total_steps > 0 && (
            <div className="h-1.5 rounded-full bg-white/6 overflow-hidden">
              <div className="h-full bg-indigo-500 transition-all duration-200" style={{ width: `${progress}%` }} />
            </div>
          )}
          <div className="flex items-center gap-4 text-[10px] text-zinc-500">
            <span className="inline-flex items-center gap-1.5">
              <span className="w-3 h-0.5 bg-emerald-400 rounded" /> AI-Supervised Engine
            </span>
            <span className="inline-flex items-center gap-1.5">
              <span className="w-3 h-0.5 border-t border-dashed border-zinc-400" /> Raw S1 Baseline
            </span>
          </div>
        </section>
      </div>

      {/* 4 Deterministic Stress Scenarios */}
      <section className="space-y-3">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Zap className="w-4 h-4 text-amber-400" />
            <h2 className="text-sm font-semibold text-white">
              Synthetic Stress Scenarios
              <InfoTooltip title="Deterministic Stress Testing" text={HELP.modes.stress} />
            </h2>
          </div>
          <button
            onClick={() => clearRoom('stress')}
            className="rounded-lg bg-white/5 hover:bg-rose-500/15 border border-white/8 px-2.5 py-1 text-[11px] text-zinc-300 hover:text-rose-200"
          >
            Clear Stress
          </button>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-5 gap-3.5">
          {STRESS_SCENARIOS.map((sc) => {
            const Icon = scenarioIcon(sc.id);
            const active = state.mode === 'stress' && state.scenario === sc.id;
            const accentMap = {
              rose: 'text-rose-300 bg-rose-500/12 border-rose-500/25',
              amber: 'text-amber-300 bg-amber-500/12 border-amber-500/25',
              indigo: 'text-indigo-300 bg-indigo-500/12 border-indigo-500/25',
              emerald: 'text-emerald-300 bg-emerald-500/12 border-emerald-500/25',
            }[sc.accent];
            return (
              <div
                key={sc.id}
                className={`glass-card glass-card-hover rounded-2xl p-4 flex flex-col justify-between gap-3 ${
                  active ? 'ring-1 ring-amber-400/50' : ''
                }`}
              >
                <div className="space-y-2">
                  <div className="flex items-center justify-between">
                    <span className={`p-2 rounded-xl border ${accentMap}`}>
                      <Icon className="w-4 h-4" />
                    </span>
                    <span className="text-[10px] font-medium text-zinc-400 bg-white/5 px-2 py-0.5 rounded-full">
                      {sc.badge}
                    </span>
                  </div>
                  <div className="text-sm font-semibold text-white">{sc.title}</div>
                  <p className="text-[11px] text-zinc-400 leading-relaxed">{sc.desc}</p>
                </div>
                <button
                  onClick={() => startStress(sc.id)}
                  className="w-full rounded-xl bg-white/6 hover:bg-white/12 border border-white/10 py-2 text-xs font-semibold text-white transition-colors"
                >
                  Run {sc.title}
                </button>
              </div>
            );
          })}
        </div>
      </section>

      {/* Live Event Feed (Paginated, Filterable, Exportable, Clearable) */}
      <section className="glass-card rounded-2xl p-5 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="text-sm font-semibold text-white">Live Engine &amp; Risk Event Feed</h3>
            <p className="text-[11px] font-mono text-zinc-500">
              Showing {events.length} of {eventsTotal} stored events (nothing is deleted automatically)
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <button
              onClick={exportLogs}
              className="inline-flex items-center gap-1.5 rounded-lg bg-white/6 hover:bg-white/12 border border-white/8 px-2.5 py-1.5 text-[11px] text-zinc-200"
            >
              <Download className="w-3.5 h-3.5" /> Export .log
            </button>
            <button
              onClick={clearLogs}
              className="inline-flex items-center gap-1.5 rounded-lg bg-white/5 hover:bg-rose-500/15 border border-white/8 hover:border-rose-500/30 px-2.5 py-1.5 text-[11px] text-zinc-300 hover:text-rose-200"
            >
              <Trash2 className="w-3.5 h-3.5" /> Clear Logs
            </button>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <button
            onClick={() => setAllRooms((v) => !v)}
            className={`px-2 py-1 rounded-lg text-[10px] font-mono font-semibold border transition-colors ${
              allRooms ? 'bg-amber-500/20 border-amber-500/40 text-amber-200' : 'bg-white/[0.04] border-white/10 text-zinc-300'
            }`}
          >
            {allRooms ? 'All Rooms' : state.mode}
          </button>
          <div className="flex flex-wrap gap-1">
            {['ALL', 'ORDER', 'RISK', 'EXIT', 'SCANNER', 'PHOENIX', 'DELIVERY', 'PRICING', 'AI', 'KILL_SWITCH', 'ENGINE', 'KITE'].map((cat) => (
              <button
                key={cat}
                onClick={() => {
                  setEvCategory(cat);
                  setEventsLimit(250);
                }}
                className={`px-2 py-1 rounded-lg text-[10px] font-mono font-semibold border transition-colors ${
                  evCategory === cat
                    ? 'bg-indigo-500/20 border-indigo-500/40 text-indigo-200'
                    : 'bg-white/[0.02] border-white/8 text-zinc-400 hover:text-zinc-200'
                }`}
              >
                {cat}
              </button>
            ))}
          </div>
          <div className="relative flex-1 min-w-[160px]">
            <Search className="w-3.5 h-3.5 text-zinc-500 absolute left-2.5 top-1/2 -translate-y-1/2" />
            <input
              type="text"
              value={evSearch}
              onChange={(e) => setEvSearch(e.target.value)}
              placeholder="Search logs..."
              className="w-full rounded-lg bg-[#0D1119] border border-white/10 pl-8 pr-2.5 py-1 text-[11px] text-white placeholder:text-zinc-600 focus:outline-none focus:border-indigo-500/50"
            />
          </div>
        </div>

        <div className="max-h-[420px] overflow-y-auto space-y-1.5 font-mono text-[11px]">
          {events.length === 0 ? (
            <div className="text-zinc-500 py-4 text-center font-sans text-xs">No events matching filter.</div>
          ) : (
            events.map((ev) => {
              const color =
                ev.level === 'CRITICAL'
                  ? 'text-rose-300'
                  : ev.level === 'WARN'
                  ? 'text-amber-300'
                  : ev.level === 'AI'
                  ? 'text-indigo-300'
                  : ev.level === 'ORDER'
                  ? 'text-emerald-300'
                  : 'text-zinc-400';
              return (
                <div
                  key={ev.id}
                  className="flex items-start gap-2.5 px-2.5 py-1.5 rounded-lg bg-white/[0.02] border border-white/[0.03]"
                >
                  <span className="text-zinc-600 shrink-0 whitespace-nowrap">{formatDateTimeIST(ev.timestamp)}</span>
                  <span className={`shrink-0 font-semibold w-24 ${color}`}>[{ev.category}]</span>
                  <span className="text-zinc-200 break-words flex-1">{ev.message}</span>
                </div>
              );
            })
          )}
        </div>

        {eventsHasMore && (
          <div className="flex justify-center pt-1">
            <button
              onClick={() => setEventsLimit((prev) => Math.min(5000, prev + 500))}
              className="rounded-xl bg-white/6 hover:bg-white/12 border border-white/10 px-4 py-1.5 text-[11px] font-medium text-zinc-200"
            >
              Load Older Events (+500)
            </button>
          </div>
        )}
      </section>
    </div>
  );
}
