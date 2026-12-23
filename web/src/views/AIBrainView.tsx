import { useEffect, useState } from 'react';
import { BrainCircuit, RefreshCw, FileText, ShieldAlert, CheckCircle2, Clock } from 'lucide-react';
import { apiFetch } from '../lib/api';
import { formatDateTimeIST } from '../lib/format';
import type { DashboardState, RegimeDecision } from '../types';
import { InfoTooltip } from '../components/InfoTooltip';

interface AIBrainViewProps {
  state: DashboardState;
  onRefresh: () => void;
  onToast: (kind: 'success' | 'warn' | 'error', msg: string) => void;
}

export function AIBrainView({ state, onRefresh, onToast }: AIBrainViewProps) {
  const [regimes, setRegimes] = useState<RegimeDecision[]>([]);
  const [allRooms, setAllRooms] = useState(false);
  const [checking, setChecking] = useState(false);
  const [auditing, setAuditing] = useState(false);

  const load = async () => {
    try {
      const qs = allRooms ? '' : `?mode=${encodeURIComponent(state.mode)}`;
      const list = await apiFetch<RegimeDecision[]>(`/api/ai/regimes${qs}`);
      setRegimes(list);
    } catch {
      // ignore transient errors
    }
  };

  useEffect(() => {
    load();
  }, [state.regime?.id, state.mode, allRooms]);

  const runCheck = async () => {
    setChecking(true);
    try {
      const dec = await apiFetch<RegimeDecision>('/api/ai/check', { method: 'POST' });
      onToast(
        dec.fallback ? 'warn' : 'success',
        dec.fallback
          ? 'AI unavailable — safely fell back to S0 Cash.'
          : `Regime classified: ${dec.regime} → ${dec.strategy}`
      );
      await load();
      onRefresh();
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Regime check failed');
    } finally {
      setChecking(false);
    }
  };

  const generateReport = async () => {
    setAuditing(true);
    try {
      await apiFetch('/api/ai/report', { method: 'POST' });
      onToast('success', 'Post-market Markdown audit saved to Journal & Reports.');
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Audit generation failed');
    } finally {
      setAuditing(false);
    }
  };

  const current = state.regime;
  const regimeBadge = (r?: string, fallback?: boolean) => {
    if (fallback) return 'bg-amber-500/15 text-amber-300 border-amber-500/30';
    switch (r) {
      case 'RANGE_BOUND':
        return 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30';
      case 'VOLATILITY_EXPANSION':
        return 'bg-indigo-500/15 text-indigo-300 border-indigo-500/30';
      case 'TRENDING':
        return 'bg-sky-500/15 text-sky-300 border-sky-500/30';
      default:
        return 'bg-rose-500/15 text-rose-300 border-rose-500/30';
    }
  };

  return (
    <div className="space-y-5">
      {/* Current Regime Card */}
      <section className="glass-card rounded-2xl p-5 md:p-6 space-y-5">
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <div className="w-10 h-10 rounded-xl bg-indigo-500/15 border border-indigo-500/30 flex items-center justify-center">
              <BrainCircuit className="w-5 h-5 text-indigo-400" />
            </div>
            <div>
              <h2 className="text-sm font-semibold text-white">
                Async Regime Supervisor
                <InfoTooltip
                  title="Zero LLM in Execution Loop"
                  text="Gemini or Claude never clicks Buy or Sell. It only classifies the market backdrop every 15–30 minutes (or on demand). If the API fails or returns HTTP 503, KiteEdge fails closed to S0 Cash."
                />
              </h2>
              <p className="text-xs text-zinc-400">
                Active mode: <span className="font-mono text-indigo-300 uppercase">{state.ai_mode}</span>
                {' · '}Interval: <span className="font-mono text-zinc-200">{state.ai_scan_interval_min}m</span>
                {state.selection_mode === 'AUTO' && (
                  <>
                    {' · '}Next: <span className="font-mono text-zinc-200">
                      {state.next_ai_check_in_sec > 0 ? `${Math.floor(state.next_ai_check_in_sec / 60)}m ${state.next_ai_check_in_sec % 60}s` : 'due'}
                    </span>
                  </>
                )}
                {current ? ` · Last: ${current.provider}/${current.model}` : ''}
              </p>
            </div>
          </div>
          <div className="flex flex-wrap gap-2">
            <button
              onClick={runCheck}
              disabled={checking}
              className="inline-flex items-center gap-1.5 rounded-xl bg-indigo-600 hover:bg-indigo-500 disabled:opacity-50 px-3.5 py-2 text-xs font-semibold text-white transition-colors"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${checking ? 'animate-spin' : ''}`} />
              Run Regime Check Now
            </button>
            <button
              onClick={generateReport}
              disabled={auditing}
              className="inline-flex items-center gap-1.5 rounded-xl bg-white/6 hover:bg-white/10 border border-white/10 px-3.5 py-2 text-xs font-medium text-zinc-200 transition-colors"
            >
              <FileText className="w-3.5 h-3.5" />
              Post-Market Audit
            </button>
          </div>
        </div>

        {current ? (
          <div className="grid grid-cols-1 md:grid-cols-3 gap-4 pt-1">
            <div className="md:col-span-2 rounded-xl bg-white/[0.025] border border-white/8 p-4 space-y-3">
              <div className="flex flex-wrap items-center gap-2">
                <span className={`px-2.5 py-1 rounded-full text-xs font-semibold border ${regimeBadge(current.regime, current.fallback)}`}>
                  {current.regime}
                </span>
                <span className="px-2.5 py-1 rounded-full text-xs font-mono font-semibold bg-white/6 text-white border border-white/10">
                  → {current.strategy}
                </span>
                <span className="text-xs text-zinc-400">
                  {current.allow_new_entries ? (
                    <span className="inline-flex items-center gap-1 text-emerald-300">
                      <CheckCircle2 className="w-3.5 h-3.5" /> Entries Allowed
                    </span>
                  ) : (
                    <span className="inline-flex items-center gap-1 text-rose-300">
                      <ShieldAlert className="w-3.5 h-3.5" /> Entries Blocked
                    </span>
                  )}
                </span>
              </div>

              <p className="text-sm text-zinc-200 leading-relaxed">{current.reasoning}</p>

              {current.raw_error && (
                <div className="rounded-lg bg-amber-500/10 border border-amber-500/25 px-3 py-2 text-[11px] font-mono text-amber-200">
                  Fallback trigger: {current.raw_error}
                </div>
              )}

              {current.key_risks?.length > 0 && (
                <div className="flex flex-wrap gap-1.5 pt-1">
                  {current.key_risks.map((risk, idx) => (
                    <span
                      key={idx}
                      className="rounded-lg bg-white/[0.04] border border-white/8 px-2.5 py-1 text-[11px] text-zinc-300"
                    >
                      {risk}
                    </span>
                  ))}
                </div>
              )}
            </div>

            <div className="rounded-xl bg-white/[0.025] border border-white/8 p-4 flex flex-col justify-between space-y-4">
              <div>
                <div className="flex items-center justify-between text-xs text-zinc-400 mb-2">
                  <span>Conviction</span>
                  <span className="font-mono font-semibold text-white">{current.conviction}%</span>
                </div>
                <div className="h-2.5 rounded-full bg-white/8 overflow-hidden">
                  <div
                    className="h-full rounded-full bg-gradient-to-r from-indigo-500 to-emerald-400 transition-all duration-300"
                    style={{ width: `${Math.min(100, Math.max(0, current.conviction))}%` }}
                  />
                </div>
              </div>

              <div className="grid grid-cols-2 gap-3 text-xs">
                <div>
                  <div className="text-[10px] text-zinc-500 uppercase">Direction</div>
                  <div className="font-mono font-semibold text-zinc-200 mt-0.5">{current.direction}</div>
                </div>
                <div>
                  <div className="text-[10px] text-zinc-500 uppercase">Risk Scale</div>
                  <div className="font-mono font-semibold text-indigo-300 mt-0.5">{current.risk_multiplier.toFixed(1)}x</div>
                </div>
                <div>
                  <div className="text-[10px] text-zinc-500 uppercase">Latency</div>
                  <div className="font-mono text-zinc-300 mt-0.5">{current.latency_ms} ms</div>
                </div>
                <div>
                  <div className="text-[10px] text-zinc-500 uppercase">Mode</div>
                  <div className="font-mono text-zinc-300 mt-0.5">{current.fallback ? 'FAIL-CLOSED' : 'NORMAL'}</div>
                </div>
              </div>
            </div>
          </div>
        ) : (
          <div className="rounded-xl border border-dashed border-white/10 py-8 text-center text-xs text-zinc-500">
            No regime decision yet. Click <strong>Run Regime Check Now</strong> or start a Replay / Stress scenario.
          </div>
        )}
      </section>

      {/* Decision Timeline */}
      <section className="glass-card rounded-2xl p-5 space-y-3">
        <div className="flex items-center justify-between gap-2">
          <h3 className="text-sm font-semibold text-white">Decision Timeline ({allRooms ? 'All Rooms' : state.mode})</h3>
          <button
            onClick={() => setAllRooms((v) => !v)}
            className="rounded-lg bg-white/6 hover:bg-white/12 border border-white/10 px-2.5 py-1 text-[11px] font-medium text-zinc-200"
          >
            {allRooms ? `Filter: ${state.mode} only` : 'Show All Rooms'}
          </button>
        </div>
        {regimes.length === 0 ? (
          <p className="text-xs text-zinc-500 py-4">Timeline will populate as the AI supervisor scans the market.</p>
        ) : (
          <div className="space-y-2.5 max-h-[420px] overflow-y-auto pr-1">
            {regimes.map((r) => (
              <div key={r.id} className="rounded-xl border border-white/6 bg-white/[0.02] p-3.5 space-y-1.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <span className={`px-2 py-0.5 rounded-full text-[10px] font-semibold border ${regimeBadge(r.regime, r.fallback)}`}>
                      {r.regime}
                    </span>
                    <span className="font-mono text-xs font-semibold text-white">→ {r.strategy}</span>
                    <span className="text-[11px] font-mono text-zinc-400">
                      {r.conviction}% · {r.risk_multiplier.toFixed(1)}x
                    </span>
                    {r.fallback && (
                      <span className="px-1.5 py-0.5 rounded bg-amber-500/20 text-amber-300 text-[10px] font-semibold">
                        FALLBACK
                      </span>
                    )}
                  </div>
                  <span className="inline-flex items-center gap-1 text-[11px] font-mono text-zinc-500">
                    <Clock className="w-3 h-3" />
                    {formatDateTimeIST(r.timestamp)}
                  </span>
                </div>
                <p className="text-xs text-zinc-300 leading-relaxed">{r.reasoning}</p>
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}
