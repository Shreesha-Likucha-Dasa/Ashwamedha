import { useEffect, useState } from 'react';
import ReactMarkdown from 'react-markdown';
import { BookOpen, FileText, RefreshCw, Scale } from 'lucide-react';
import { apiFetch } from '../lib/api';
import { formatINR, formatPrice, formatDateTimeIST } from '../lib/format';
import type { JournalPayload } from '../types';

export function JournalView() {
  const [data, setData] = useState<JournalPayload | null>(null);
  const [modeFilter, setModeFilter] = useState<'all' | 'live-dry' | 'replay' | 'stress'>('all');
  const [selectedReportId, setSelectedReportId] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  const load = async (filter = modeFilter) => {
    setLoading(true);
    try {
      const qs = filter === 'all' ? '' : `?mode=${filter}`;
      const res = await apiFetch<JournalPayload>(`/api/journal${qs}`);
      setData(res);
      if (res.reports.length > 0 && !selectedReportId) {
        setSelectedReportId(res.reports[0].id);
      }
    } catch {
      // ignore
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load(modeFilter);
  }, [modeFilter]);

  const bench = data?.benchmark;
  const activeReport = data?.reports.find((r) => r.id === selectedReportId) || data?.reports[0];

  return (
    <div className="space-y-5">
      {/* A/B Benchmark Summary */}
      <section className="glass-card rounded-2xl p-5 space-y-4">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2">
            <Scale className="w-4 h-4 text-indigo-400" />
            <h2 className="text-sm font-semibold text-white">A/B Benchmark: AI-Filtered vs Raw S1 Baseline</h2>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="inline-flex rounded-xl bg-[#0D1119] p-0.5 border border-white/8 text-[11px]">
              {(['all', 'live-dry', 'replay', 'stress'] as const).map((m) => (
                <button
                  key={m}
                  onClick={() => setModeFilter(m)}
                  className={`px-2.5 py-1 rounded-lg font-medium capitalize ${
                    modeFilter === m ? 'bg-indigo-600 text-white' : 'text-zinc-400 hover:text-zinc-200'
                  }`}
                >
                  {m === 'live-dry' ? 'Live Dry' : m}
                </button>
              ))}
            </div>
            <button
              onClick={() => load(modeFilter)}
              className="inline-flex items-center gap-1.5 rounded-lg bg-white/6 hover:bg-white/10 px-2.5 py-1.5 text-xs text-zinc-300"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
              Refresh
            </button>
          </div>
        </div>

        <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-3">
          <Metric label="AI-Supervised" value={formatINR(bench?.ai_filtered_pnl || 0, true)} tone={(bench?.ai_filtered_pnl || 0) >= 0 ? 'pos' : 'neg'} />
          <Metric label="Raw S1 Baseline" value={formatINR(bench?.raw_baseline_pnl || 0, true)} tone={(bench?.raw_baseline_pnl || 0) >= 0 ? 'pos' : 'neg'} />
          <Metric label="AI Filter Alpha" value={formatINR(bench?.alpha_inr || 0, true)} tone={(bench?.alpha_inr || 0) >= 0 ? 'pos' : 'neg'} />
          <Metric label="Win Rate" value={`${(bench?.ai_win_rate_pct || 0).toFixed(1)}%`} />
          <Metric label="Max Drawdown" value={formatINR(bench?.max_drawdown_inr || 0)} />
          <Metric label="Total Charges" value={formatINR(bench?.total_charges_inr || 0)} />
        </div>
      </section>

      {/* Closed Trades Ledger */}
      <section className="glass-card rounded-2xl p-5 space-y-3">
        <div className="flex items-center gap-2">
          <BookOpen className="w-4 h-4 text-emerald-400" />
          <h2 className="text-sm font-semibold text-white">
            Closed Trades Ledger ({data?.trades.length || 0})
          </h2>
        </div>

        {!data || data.trades.length === 0 ? (
          <div className="rounded-xl border border-dashed border-white/10 py-8 text-center text-xs text-zinc-500">
            No closed legs recorded yet. Run a Replay or Stress test in the Lab to inspect simulated net P&amp;L after charges.
          </div>
        ) : (
          <div className="overflow-x-auto -mx-5 px-5">
            <table className="w-full text-left border-collapse min-w-[680px]">
              <thead>
                <tr className="border-b border-white/8 text-[10px] uppercase tracking-wider text-zinc-500">
                  <th className="py-2.5 pr-3">Closed</th>
                  <th className="py-2.5 pr-3">Symbol</th>
                  <th className="py-2.5 pr-3">Strat</th>
                  <th className="py-2.5 pr-3">Side</th>
                  <th className="py-2.5 pr-3 text-right">Entry → Exit</th>
                  <th className="py-2.5 pr-3 text-right">Charges</th>
                  <th className="py-2.5 pr-3 text-right">Net P&amp;L</th>
                  <th className="py-2.5">Reason</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-white/[0.04] text-xs font-mono">
                {data.trades.map((t) => (
                  <tr key={t.id} className="hover:bg-white/[0.02]">
                    <td className="py-2.5 pr-3 text-zinc-400 font-sans whitespace-nowrap">{formatDateTimeIST(t.closed_at)}</td>
                    <td className="py-2.5 pr-3 text-white">{t.symbol}</td>
                    <td className="py-2.5 pr-3 text-zinc-300">{t.strategy}/{t.product}</td>
                    <td className={`py-2.5 pr-3 font-semibold ${t.side === 'SELL' ? 'text-rose-300' : 'text-emerald-300'}`}>
                      {t.side}
                    </td>
                    <td className="py-2.5 pr-3 text-right text-zinc-300 tabular-nums">
                      {formatPrice(t.entry_price)} → {formatPrice(t.exit_price)}
                    </td>
                    <td className="py-2.5 pr-3 text-right text-zinc-400 tabular-nums">{formatINR(t.charges)}</td>
                    <td className={`py-2.5 pr-3 text-right font-semibold tabular-nums ${t.net_pnl >= 0 ? 'text-emerald-400' : 'text-rose-400'}`}>
                      {formatINR(t.net_pnl, true)}
                    </td>
                    <td className="py-2.5 text-zinc-400 font-sans">{t.exit_reason}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* Rendered Markdown Daily Audit Reports */}
      <section className="glass-card rounded-2xl p-5 space-y-4">
        <div className="flex items-center gap-2">
          <FileText className="w-4 h-4 text-indigo-400" />
          <h2 className="text-sm font-semibold text-white">Daily Audit Reports</h2>
        </div>

        {!data || data.reports.length === 0 ? (
          <div className="rounded-xl border border-dashed border-white/10 py-6 text-center text-xs text-zinc-500">
            No audit reports yet. Click <strong>Post-Market Audit</strong> on the AI Brain tab to generate one.
          </div>
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-4 gap-4">
            <div className="space-y-1.5 md:col-span-1">
              {data.reports.map((rep) => (
                <button
                  key={rep.id}
                  onClick={() => setSelectedReportId(rep.id)}
                  className={`w-full text-left rounded-xl p-3 border text-xs transition-colors ${
                    activeReport?.id === rep.id
                      ? 'bg-indigo-500/15 border-indigo-500/35 text-white'
                      : 'bg-white/[0.02] border-white/6 text-zinc-400 hover:text-zinc-200'
                  }`}
                >
                  <div className="font-semibold truncate">{rep.title}</div>
                  <div className="text-[10px] font-mono text-zinc-500 mt-0.5">
                    {formatINR(rep.net_pnl, true)} · {rep.trade_count} legs
                  </div>
                </button>
              ))}
            </div>
            <div className="md:col-span-3 rounded-xl bg-black/25 border border-white/6 p-5 report-md overflow-x-auto">
              {activeReport && <ReactMarkdown>{activeReport.markdown}</ReactMarkdown>}
            </div>
          </div>
        )}
      </section>
    </div>
  );
}

function Metric({ label, value, tone }: { label: string; value: string; tone?: 'pos' | 'neg' }) {
  const c = tone === 'pos' ? 'text-emerald-400' : tone === 'neg' ? 'text-rose-400' : 'text-zinc-100';
  return (
    <div className="rounded-xl bg-white/[0.025] border border-white/6 p-3">
      <div className="text-[10px] text-zinc-500 uppercase tracking-wider">{label}</div>
      <div className={`text-sm font-mono font-semibold tabular-nums mt-0.5 ${c}`}>{value}</div>
    </div>
  );
}
