import { useEffect, useRef, useState } from 'react';
import {
  Save,
  Download,
  Upload,
  ShieldCheck,
  ShieldAlert,
  Smartphone,
  RefreshCw,
  LogOut,
  BatteryCharging,
} from 'lucide-react';
import { apiFetch, downloadBackup } from '../lib/api';
import { HELP, LEGACY_STRATEGIES, PRIMARY_STRATEGIES, STRATEGY_META } from '../data/helpText';
import type { DashboardState, InstrumentInfo, Settings } from '../types';
import { InfoTooltip } from '../components/InfoTooltip';

interface SettingsViewProps {
  state: DashboardState;
  instruments: InstrumentInfo[];
  onRefresh: () => void;
  onOpenKiteModal: () => void;
  onToast: (kind: 'success' | 'warn' | 'error', msg: string) => void;
}

export function SettingsView({ state, instruments, onRefresh, onOpenKiteModal, onToast }: SettingsViewProps) {
  const [form, setForm] = useState<Settings | null>(null);
  const [banText, setBanText] = useState('');
  const [checkpointsText, setCheckpointsText] = useState('09:25, 12:30, 15:05');
  const [saving, setSaving] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    apiFetch<Settings>('/api/settings')
      .then((s) => {
        setForm(s);
        setBanText((s.fno_ban_list || []).join(', '));
        setCheckpointsText((s.scheduled_checkpoints_ist || ['09:25', '12:30', '15:05']).join(', '));
      })
      .catch(() => {});
  }, []);

  const save = async () => {
    if (!form) return;
    setSaving(true);
    try {
      const payload: Settings = {
        ...form,
        fno_ban_list: banText
          .split(',')
          .map((x) => x.trim().toUpperCase())
          .filter(Boolean),
        scheduled_checkpoints_ist: checkpointsText
          .split(',')
          .map((x) => x.trim())
          .filter(Boolean),
      };
      const updated = await apiFetch<Settings>('/api/settings', {
        method: 'PUT',
        body: JSON.stringify(payload),
      });
      setForm(updated);
      onToast('success', 'Settings saved to data/settings.json.');
      onRefresh();
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Save failed');
    } finally {
      setSaving(false);
    }
  };

  const handleExport = async () => {
    try {
      await downloadBackup();
      onToast('success', 'Full backup (.tar.gz) downloaded.');
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Export failed');
    }
  };

  const handleImport = async (file: File) => {
    const fd = new FormData();
    fd.append('backup', file);
    try {
      const res = await apiFetch<{ message: string }>('/api/system/import', {
        method: 'POST',
        body: fd,
      });
      onToast('success', res.message || 'Backup restored.');
      onRefresh();
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Restore failed');
    }
  };

  const reconcile = async () => {
    try {
      const res = await apiFetch<{ message: string }>('/api/kite/reconcile', { method: 'POST' });
      onToast('success', res.message);
      onRefresh();
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Reconcile failed');
    }
  };

  const logout = async () => {
    try {
      await apiFetch('/api/kite/logout', { method: 'POST' });
      onToast('success', 'Logged out of Zerodha Kite CLI.');
      onRefresh();
    } catch (e) {
      onToast('error', e instanceof Error ? e.message : 'Logout failed');
    }
  };

  if (!form) {
    return <div className="glass-card rounded-2xl p-6 text-xs text-zinc-400">Loading settings…</div>;
  }

  return (
    <div className="space-y-5">
      {/* Dual-Gate Safety Lock Status */}
      <section
        className={`rounded-2xl border p-4 md:p-5 flex flex-col sm:flex-row sm:items-center justify-between gap-4 ${
          state.effective_dry_run
            ? 'bg-amber-500/8 border-amber-500/25'
            : 'bg-rose-500/12 border-rose-500/35'
        }`}
      >
        <div className="flex items-start gap-3">
          {state.effective_dry_run ? (
            <ShieldCheck className="w-5 h-5 text-amber-300 shrink-0 mt-0.5" />
          ) : (
            <ShieldAlert className="w-5 h-5 text-rose-400 shrink-0 mt-0.5" />
          )}
          <div>
            <div className="text-sm font-semibold text-white">
              {state.effective_dry_run ? 'Hard Safety Lock Active (Dry-Run Mode)' : 'Live Execution Unlocked!'}
              <InfoTooltip title="Dual Safety Gate" text={HELP.controls.dryRunLock} />
            </div>
            <div className="text-xs text-zinc-300 mt-0.5 font-mono">
              Gate 1 (--unsafe-live flag): {state.unsafe_live_flag ? 'ON' : 'OFF'} · Gate 2 (allow_live config):{' '}
              {form.allow_live ? 'ON' : 'OFF'}
            </div>
          </div>
        </div>
        <label className="inline-flex items-center gap-2 text-xs text-zinc-200 cursor-pointer shrink-0">
          <input
            type="checkbox"
            checked={form.allow_live}
            onChange={(e) => setForm({ ...form, allow_live: e.target.checked })}
            className="accent-rose-500"
          />
          allow_live
        </label>
      </section>

      {/* AI Keys & Provider */}
      <section className="glass-card rounded-2xl p-5 space-y-4">
        <h2 className="text-sm font-semibold text-white">AI Regime Supervisor (Stored Locally in data/settings.json)</h2>
        <div className="grid grid-cols-1 md:grid-cols-3 gap-3.5">
          <Field label="Default AI Provider">
            <select
              value={form.ai_provider}
              onChange={(e) => setForm({ ...form, ai_provider: e.target.value as 'gemini' | 'claude' })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs text-white"
            >
              <option value="gemini">Gemini (Fast / Frequent Scans)</option>
              <option value="claude">Claude (Deep Audit / Event Analysis)</option>
            </select>
          </Field>
          <Field label="AI Mode" help={HELP.controls.aiMode}>
            <select
              value={form.ai_mode}
              onChange={(e) => setForm({ ...form, ai_mode: e.target.value as 'mock' | 'live' })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs text-white"
            >
              <option value="mock">Mock (Zero-Cost Deterministic)</option>
              <option value="live">Live (Gemini / Claude API)</option>
            </select>
          </Field>
          <Field label="Scan Interval (min)">
            <input
              type="number"
              min={5}
              max={60}
              value={form.ai_scan_interval_min}
              onChange={(e) => setForm({ ...form, ai_scan_interval_min: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
          <Field label="Gemini API Key">
            <input
              type="password"
              value={form.gemini_api_key}
              onChange={(e) => setForm({ ...form, gemini_api_key: e.target.value })}
              placeholder="AIza..."
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white placeholder:text-zinc-600"
            />
          </Field>
          <Field label="Gemini Model">
            <input
              type="text"
              value={form.gemini_model}
              onChange={(e) => setForm({ ...form, gemini_model: e.target.value })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Claude API Key">
            <input
              type="password"
              value={form.claude_api_key}
              onChange={(e) => setForm({ ...form, claude_api_key: e.target.value })}
              placeholder="sk-ant-..."
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white placeholder:text-zinc-600"
            />
          </Field>
          <Field label="Claude Model">
            <input
              type="text"
              value={form.claude_model}
              onChange={(e) => setForm({ ...form, claude_model: e.target.value })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
        </div>
      </section>

      {/* Risk Caps & Rules */}
      <section className="glass-card rounded-2xl p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-white">Risk Caps &amp; Strategy Parameters</h2>
          <button
            type="button"
            onClick={async () => {
              try {
                const updated = await apiFetch<Settings>('/api/settings/preset', {
                  method: 'POST',
                  body: JSON.stringify({ preset: 'default' }),
                });
                setForm(updated);
                setBanText((updated.fno_ban_list || []).join(', '));
                setCheckpointsText((updated.scheduled_checkpoints_ist || ['09:25', '12:30', '15:05']).join(', '));
                onToast('success', 'Reset to recommended Mix 1 + ₹12.5L Preset B-NC defaults (allow_live=false, API keys & bhavcopy_dir preserved).');
                onRefresh();
              } catch (e) {
                onToast('error', e instanceof Error ? e.message : 'Preset apply failed');
              }
            }}
            className="inline-flex items-center gap-1.5 rounded-xl bg-emerald-500/15 hover:bg-emerald-500/25 border border-emerald-500/35 px-3 py-1.5 text-[11px] font-semibold text-emerald-200 transition-colors"
          >
            <ShieldCheck className="w-3.5 h-3.5" />
            Reset to Recommended Defaults (₹12.5L Mix 1)
          </button>
        </div>
        <div className="grid grid-cols-2 sm:grid-cols-4 gap-3.5">
          <Field label="Dry-Run Allotted Capital (₹)" help="Virtual funds allocated for Dry-Run, Replay, and Stress. New entries are blocked when required margin exceeds Available Funds.">
            <input
              type="number"
              min={10000}
              step={10000}
              value={form.margin_capital_inr}
              onChange={(e) => setForm({ ...form, margin_capital_inr: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Compound Profits?" help="Default OFF (withdrawal-safe): positive profits do not inflate deployable margin above Allotted Capital, while drawdowns still reduce available margin.">
            <label className="flex items-center gap-2 h-[34px] rounded-xl bg-[#0D1119] border border-white/10 px-3 text-xs text-zinc-200 cursor-pointer">
              <input
                type="checkbox"
                checked={!!form.compound_profits_for_margin}
                onChange={(e) => setForm({ ...form, compound_profits_for_margin: e.target.checked })}
                className="accent-indigo-500"
              />
              <span>{form.compound_profits_for_margin ? 'ON (Compounding)' : 'OFF (Capped)'}</span>
            </label>
          </Field>
          <Field label="Max Daily Loss MIS (₹)" help={HELP.controls.maxDailyLoss}>
            <input
              type="number"
              value={form.max_daily_loss_inr}
              onChange={(e) => setForm({ ...form, max_daily_loss_inr: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="NRML Daily Loss Limit (₹)" help="Positional NRML Kill Switch cap (default ₹45,000), separate from intraday MIS ₹15,000. Overnight unrealized gains are never treated as today's loss floor.">
            <input
              type="number"
              min={1000}
              step={1000}
              value={form.nrml_max_daily_loss_inr}
              onChange={(e) => setForm({ ...form, nrml_max_daily_loss_inr: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Re-entry Cooldown (min)" help="Wait time after closing a trade before opening another one, preventing rapid order churn.">
            <input
              type="number"
              min={0}
              max={180}
              value={form.reentry_cooldown_min}
              onChange={(e) => setForm({ ...form, reentry_cooldown_min: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Max Entries / Day" help="Maximum new strategy trade groups allowed per trading day.">
            <input
              type="number"
              min={1}
              max={20}
              value={form.max_entries_per_day}
              onChange={(e) => setForm({ ...form, max_entries_per_day: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Base Lots">
            <input
              type="number"
              min={1}
              value={form.base_lots}
              onChange={(e) => setForm({ ...form, base_lots: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Max Lots Cap">
            <input
              type="number"
              min={1}
              value={form.max_lots}
              onChange={(e) => setForm({ ...form, max_lots: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Max Daily Orders">
            <input
              type="number"
              min={2}
              value={form.max_daily_orders}
              onChange={(e) => setForm({ ...form, max_daily_orders: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Slippage Buffer (pts)" help={HELP.controls.slippage}>
            <input
              type="number"
              step="0.1"
              value={form.slippage_pts}
              onChange={(e) => setForm({ ...form, slippage_pts: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Leg SL (0.28 = 28%)" help={HELP.controls.legSL}>
            <input
              type="number"
              step="0.01"
              value={form.leg_stop_loss_pct}
              onChange={(e) => setForm({ ...form, leg_stop_loss_pct: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="S1/S3 Combined Target (0.45 = 45%)" help="Target profit as a fraction of net credit collected for S1 Iron Fly and S3 Directional Spread.">
            <input
              type="number"
              step="0.05"
              min={0.05}
              max={1.5}
              value={form.combined_target_pct}
              onChange={(e) => setForm({ ...form, combined_target_pct: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="S1/S3 Combined SL (0.35 = 35%)" help="Stop-loss as a fraction of net credit collected for S1 Iron Fly and S3 Directional Spread.">
            <input
              type="number"
              step="0.05"
              min={0.05}
              max={1.5}
              value={form.combined_stop_pct}
              onChange={(e) => setForm({ ...form, combined_stop_pct: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Expiry Selection" help="Auto Roll switches to next expiry automatically when DTE <= nrml_min_dte_exit. Next always uses next weekly/monthly contract.">
            <select
              value={form.expiry_mode}
              onChange={(e) => setForm({ ...form, expiry_mode: e.target.value as 'auto_roll' | 'nearest' | 'next' })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs text-white"
            >
              <option value="auto_roll">Auto Roll (Recommended)</option>
              <option value="nearest">Nearest (Current Expiry)</option>
              <option value="next">Next (Next Week / Next Month)</option>
            </select>
          </Field>
          <Field label="S1 Wing Width (steps)" help="Distance of protective outer Call/Put wings from ATM in strike steps (4 × 50 = 200 pts on NIFTY).">
            <input
              type="number"
              min={1}
              max={12}
              value={form.s1_wing_steps}
              onChange={(e) => setForm({ ...form, s1_wing_steps: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="S2 Time Stop (min)" help="Close Long Straddle if move stalls and profit is <= 5% after this many minutes.">
            <input
              type="number"
              min={10}
              max={360}
              value={form.s2_time_stop_min}
              onChange={(e) => setForm({ ...form, s2_time_stop_min: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="S2 Trail Activate (0.20 = 20%)" help="Profit % of debit paid before the trailing profit lock activates on S2.">
            <input
              type="number"
              step="0.05"
              min={0.05}
              max={2}
              value={form.s2_trail_activate_pct}
              onChange={(e) => setForm({ ...form, s2_trail_activate_pct: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="S2 Trail Lock (0.55 = 55%)" help="Fraction of peak gain protected once trailing lock activates (0.55 keeps 55% of peak gain).">
            <input
              type="number"
              step="0.05"
              min={0.1}
              max={0.95}
              value={form.s2_trail_lock_pct}
              onChange={(e) => setForm({ ...form, s2_trail_lock_pct: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="S2 Combined SL (0.22 = 22%)" help="Hard combined stop-loss as fraction of debit paid for S2 Long Straddle.">
            <input
              type="number"
              step="0.02"
              min={0.05}
              max={0.9}
              value={form.s2_combined_stop_pct}
              onChange={(e) => setForm({ ...form, s2_combined_stop_pct: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="S3 Short Offset (steps)" help="How many strike steps OTM to sell the short leg of S3 Directional Spread (default 1).">
            <input
              type="number"
              min={0}
              max={8}
              value={form.s3_short_offset_steps}
              onChange={(e) => setForm({ ...form, s3_short_offset_steps: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="S3 Hedge Offset (steps)" help="How many strike steps OTM to buy the protective hedge leg of S3 (must exceed Short Offset, default 3).">
            <input
              type="number"
              min={1}
              max={12}
              value={form.s3_hedge_offset_steps}
              onChange={(e) => setForm({ ...form, s3_hedge_offset_steps: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="NRML Min DTE Exit" help={HELP.controls.dteExit}>
            <input
              type="number"
              min={0}
              value={form.nrml_min_dte_exit}
              onChange={(e) => setForm({ ...form, nrml_min_dte_exit: Number(e.target.value) })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="Entry Start (HH:MM IST)" help="Blocks fresh strategy and Phoenix recovery entries before this time in live-dry and replay to skip opening auction noise (default 09:20).">
            <input
              type="text"
              value={form.entry_start_hhmm}
              onChange={(e) => setForm({ ...form, entry_start_hhmm: e.target.value })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
          <Field label="MIS Exit (HH:MM IST)">
            <input
              type="text"
              value={form.intraday_exit_hhmm}
              onChange={(e) => setForm({ ...form, intraday_exit_hhmm: e.target.value })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5 items-start">
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-[11px] font-medium text-zinc-400">Universe Selection Mode</span>
              <div className="inline-flex rounded-xl bg-[#0D1119] p-0.5 border border-white/10">
                <button
                  type="button"
                  onClick={() => setForm({ ...form, scanner_enabled: true })}
                  className={`px-2.5 py-1 rounded-lg text-[10px] font-semibold transition-colors ${
                    form.scanner_enabled ? 'bg-indigo-600 text-white' : 'text-zinc-400 hover:text-zinc-200'
                  }`}
                >
                  Auto-Scan All {instruments.length || 52}
                </button>
                <button
                  type="button"
                  onClick={() => setForm({ ...form, scanner_enabled: false })}
                  className={`px-2.5 py-1 rounded-lg text-[10px] font-semibold transition-colors ${
                    !form.scanner_enabled ? 'bg-zinc-700 text-white' : 'text-zinc-400 hover:text-zinc-200'
                  }`}
                >
                  Single Symbol Override
                </button>
              </div>
            </div>
            {form.scanner_enabled ? (
              <div className="rounded-xl bg-emerald-500/8 border border-emerald-500/20 px-3 py-2 text-[11px] text-emerald-200">
                Automatically sweeps all {instruments.length || 52} NIFTY 50 &amp; Index underlyings and executes the best eligible `(Underlying + Strategy)` pair.
              </div>
            ) : (
              <Field label="Single Symbol Override">
                <select
                  value={form.underlying}
                  onChange={(e) => {
                    const sym = e.target.value;
                    const match = instruments.find((i) => i.symbol === sym);
                    setForm({
                      ...form,
                      underlying: sym,
                      lot_size: match?.default_lot_size || form.lot_size,
                    });
                  }}
                  className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs text-white"
                >
                  <optgroup label="Indices (Cash-Settled)">
                    {instruments.filter((i) => i.category === 'INDEX').map((i) => (
                      <option key={i.symbol} value={i.symbol}>
                        {i.symbol} — {i.display_name} (Lot {i.default_lot_size})
                      </option>
                    ))}
                  </optgroup>
                  <optgroup label="Top NIFTY 50 F&O Stocks (Physical Settlement)">
                    {instruments.filter((i) => i.category === 'STOCK').map((i) => (
                      <option key={i.symbol} value={i.symbol}>
                        {i.symbol} — {i.display_name} (Lot {i.default_lot_size})
                      </option>
                    ))}
                  </optgroup>
                </select>
              </Field>
            )}
          </div>
          <Field label="F&O Ban List (comma-separated)" help={HELP.controls.banList}>
            <input
              type="text"
              value={banText}
              onChange={(e) => setBanText(e.target.value)}
              placeholder="e.g. ZEEL, SAIL"
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
        </div>

        <label className="flex items-start gap-2.5 rounded-xl bg-white/[0.025] border border-white/8 px-3.5 py-3 text-xs text-zinc-200 cursor-pointer">
          <input
            type="checkbox"
            checked={!!form.replay_auto_unlock_next_day}
            onChange={(e) => setForm({ ...form, replay_auto_unlock_next_day: e.target.checked })}
            className="mt-0.5 accent-indigo-500"
          />
          <span>
            <span className="font-semibold text-white">Replay: Kill &amp; Auto-Unlock Next Day</span>
            <span className="block text-[11px] text-zinc-400 mt-0.5 leading-relaxed">
              In multi-day <strong>Replay</strong> mode only, the Kill Switch still squares off all legs and halts trading for the rest of the breached day, then automatically unlocks at the start of the next trading day so long backtests keep running. <strong>Never affects Live Dry-Run or Stress.</strong>
            </span>
          </span>
        </label>

        <div className="pt-4 border-t border-white/8 space-y-4">
          <div className="flex items-center gap-2">
            <h3 className="text-sm font-semibold text-white">v2 Scanner, Liquidity, Delivery &amp; Phoenix Controls</h3>
            <InfoTooltip title="Execution Guards" text={HELP.controls.liquidity} />
          </div>
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-3.5">
            <Field label="Max Concurrent Baskets" help="Number of simultaneous open strategy baskets across symbols (range 1–6; default 4 for ₹12.5L, e.g. 3 for ₹10L, 5 for ₹15L).">
              <input type="number" min={1} max={6} value={form.max_concurrent_baskets} onChange={(e) => setForm({ ...form, max_concurrent_baskets: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Phoenix Reserve %" help="Share of equity held back strictly for active Phoenix recovery rounds & MTM cushions so fresh Round-0 entries never starve recovery (default 30%).">
              <input type="number" min={0} max={60} step={5} value={form.phoenix_reserve_pct} onChange={(e) => setForm({ ...form, phoenix_reserve_pct: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Bhavcopy Archive Dir" help="Optional local folder of UDiFF Bhavcopy ZIP files (auto-detects KITEEDGE_BHAVCOPY_DIR, sibling repo, or <data_dir>/bhavcopy if blank).">
              <input type="text" placeholder="auto-detect" value={form.bhavcopy_dir || ''} onChange={(e) => setForm({ ...form, bhavcopy_dir: e.target.value })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Auto-Sync Bhavcopy" help="Runs once per trading day post-market (never during 09:15–15:45 IST, weekends, or NSE holidays) with at most 1 retry (+60m). Toggle off on Android to save data.">
              <label className="flex items-center gap-2 h-[34px] rounded-xl bg-[#0D1119] border border-white/10 px-3 text-xs text-zinc-200 cursor-pointer">
                <input type="checkbox" checked={!!form.bhavcopy_auto_sync} onChange={(e) => setForm({ ...form, bhavcopy_auto_sync: e.target.checked })} className="accent-emerald-500" />
                <span>{form.bhavcopy_auto_sync ? 'ON (Daily)' : 'OFF'}</span>
              </label>
            </Field>
            <Field label="Sync Time (HH:MM IST)" help="Time after NSE publishes daily UDiFF F&O Bhavcopy (default 19:00 IST).">
              <input type="text" value={form.bhavcopy_sync_hhmm || '19:00'} onChange={(e) => setForm({ ...form, bhavcopy_sync_hhmm: e.target.value })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Sync Lookback (days)" help="Missed calendar days checked on each sync (range 1–365, default 7) to fill weekday gaps automatically.">
              <input type="number" min={1} max={365} value={form.bhavcopy_sync_lookback_days ?? 7} onChange={(e) => setForm({ ...form, bhavcopy_sync_lookback_days: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Sync F&O Ban CSV" help="Fetches daily NSE fo_secban.csv into <bhavcopy_dir>/fo_ban_history.csv and merges today's banned stocks at runtime.">
              <label className="flex items-center gap-2 h-[34px] rounded-xl bg-[#0D1119] border border-white/10 px-3 text-xs text-zinc-200 cursor-pointer">
                <input type="checkbox" checked={!!form.bhavcopy_sync_fo_ban} onChange={(e) => setForm({ ...form, bhavcopy_sync_fo_ban: e.target.checked })} className="accent-indigo-500" />
                <span>{form.bhavcopy_sync_fo_ban ? 'ON' : 'OFF'}</span>
              </label>
            </Field>
            <div className="col-span-2 sm:col-span-3">
              <Field label="Bhavcopy URL Template" help="Configurable NSE UDiFF archive template supporting {YYYY}, {MM}, {DD}, and {YYYYMMDD}.">
                <input type="text" value={form.bhavcopy_sync_url_template || ''} onChange={(e) => setForm({ ...form, bhavcopy_sync_url_template: e.target.value })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
              </Field>
            </div>
            <div className="col-span-2 sm:col-span-1 flex items-end">
              <button
                type="button"
                onClick={async () => {
                  try {
                    await apiFetch('/api/bhavcopy/sync', { method: 'POST', body: JSON.stringify({ lookback_days: form.bhavcopy_sync_lookback_days || 7, sync_fo_ban: !!form.bhavcopy_sync_fo_ban }) });
                    onToast('success', 'Bhavcopy sync started in background (check Lab for progress).');
                    onRefresh();
                  } catch (e) {
                    onToast('warn', e instanceof Error ? e.message : 'Bhavcopy sync failed');
                  }
                }}
                className="w-full inline-flex items-center justify-center gap-1.5 h-[34px] rounded-xl bg-emerald-600/20 hover:bg-emerald-600/30 border border-emerald-500/35 px-3 text-xs font-semibold text-emerald-200 transition-colors"
              >
                <RefreshCw className="w-3.5 h-3.5" />
                Sync Bhavcopy Now
              </button>
            </div>
            <Field label="Scanner Interval (min)" help="Cadence for 2-stage NIFTY 50 scan in Live Dry-Run (1–60 min, default 5 min; 15 virtual min in Replay).">
              <input type="number" min={1} max={60} value={form.scanner_interval_min} onChange={(e) => setForm({ ...form, scanner_interval_min: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Min Scanner Score (0–100)" help="No trade is forced below this conviction score; engine stands aside in S0 Cash.">
              <input type="number" min={0} max={100} value={form.min_scanner_score} onChange={(e) => setForm({ ...form, min_scanner_score: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Max Spread % (Index)" help={HELP.controls.liquidity}>
              <input type="number" step="0.1" min={0.2} max={10} value={form.max_spread_pct_index} onChange={(e) => setForm({ ...form, max_spread_pct_index: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Max Spread % (Stock)" help="Higher spread tolerance for stock option books (default 2.5%).">
              <input type="number" step="0.1" min={0.2} max={15} value={form.max_spread_pct_stock} onChange={(e) => setForm({ ...form, max_spread_pct_stock: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Cheap Spread Cap (₹)" help="Tick-aware exception: when option LTP < ₹15, allows 2-tick NSE spreads up to this ₹ cap (default ₹0.25).">
              <input type="number" step="0.05" min={0.05} max={5} value={form.max_cheap_spread_pts} onChange={(e) => setForm({ ...form, max_cheap_spread_pts: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Min Option LTP (₹)" help="Skips dead deep-OTM strikes below this price (default ₹1.50).">
              <input type="number" step="0.25" min={0.1} max={20} value={form.min_option_ltp} onChange={(e) => setForm({ ...form, min_option_ltp: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Max LTP Deviation %" help="Rejects entry if sweep price deviates from LTP beyond this % (default 2.0%).">
              <input type="number" step="0.1" min={0.2} max={15} value={form.max_ltp_dev_pct} onChange={(e) => setForm({ ...form, max_ltp_dev_pct: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Phoenix Min Rounds" help={HELP.controls.phoenix}>
              <input type="number" min={1} max={8} value={form.phoenix_min_rounds} onChange={(e) => setForm({ ...form, phoenix_min_rounds: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Phoenix Min Trigger Loss (₹)" help="Skips short-strangle recovery on near-breakeven Round-0 exits below this loss (e.g. -₹28.47 after brokerage marks CLOSED_BREAKEVEN, default ₹500).">
              <input type="number" min={0} step={100} value={form.phoenix_min_trigger_loss_inr} onChange={(e) => setForm({ ...form, phoenix_min_trigger_loss_inr: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Phoenix Max Cycle Loss (₹)" help="Dedicated multi-week cycle risk cap for P2/P3/P4 Phoenix budgets, separate from intraday max_daily_loss_inr (default ₹1,00,000).">
              <input type="number" min={1000} step={1000} value={form.phoenix_max_cycle_loss_inr} onChange={(e) => setForm({ ...form, phoenix_max_cycle_loss_inr: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Stock Long Exit (E-N)" help={HELP.controls.delivery}>
              <input type="number" min={1} max={10} value={form.stock_long_exit_e_day} onChange={(e) => setForm({ ...form, stock_long_exit_e_day: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Stock Short Exit (E-N)" help="Exempt from E-4..E-2 ramp; closes at E-1 15:15 IST by default.">
              <input type="number" min={0} max={5} value={form.stock_short_exit_e_day} onChange={(e) => setForm({ ...form, stock_short_exit_e_day: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Index Min DTE Exit" help="Cash-settled index cutoff (default 1 DTE, range 0–2).">
              <input type="number" min={0} max={2} value={form.index_min_dte_exit} onChange={(e) => setForm({ ...form, index_min_dte_exit: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Live Cadence Mode" help="Scheduled (default) checks only at calm IST checkpoints and sleeps outside market hours; Continuous polls every N seconds.">
              <select
                value={form.live_cadence_mode}
                onChange={(e) => setForm({ ...form, live_cadence_mode: e.target.value as 'scheduled' | 'continuous' })}
                className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs text-white"
              >
                <option value="scheduled">Scheduled (Calm Positional)</option>
                <option value="continuous">Continuous Polling</option>
              </select>
            </Field>
            <Field label="Checkpoints (HH:MM IST)" help="Comma-separated IST checkpoints when Live Cadence is Scheduled (default 09:25, 12:30, 15:05).">
              <input
                type="text"
                value={checkpointsText}
                onChange={(e) => setCheckpointsText(e.target.value)}
                placeholder="09:25, 12:30, 15:05"
                className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
              />
            </Field>
            <Field label="EOD Decision (HH:MM IST)" help="Full Scanner + Entry/SL/MFE/Phoenix + delivery evaluation time (default 15:05 IST).">
              <input
                type="text"
                value={form.eod_decision_hhmm}
                onChange={(e) => setForm({ ...form, eod_decision_hhmm: e.target.value })}
                className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
              />
            </Field>
            <Field label="Live Poll Interval (s)" help="Batch market quote cadence when Live Cadence is Continuous (3–30s, default 5s).">
              <input type="number" min={3} max={30} value={form.live_poll_interval_sec} onChange={(e) => setForm({ ...form, live_poll_interval_sec: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Entry Timeout (s)" help="Cancel unfilled live LIMIT entry orders after this duration and fall back to #2.">
              <input type="number" min={3} max={120} value={form.entry_timeout_sec} onChange={(e) => setForm({ ...form, entry_timeout_sec: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="P5 Cost Min %" help="CFG_120251 lower cost band gate (default 2.0%).">
              <input type="number" step="0.1" value={form.p5_cost_pct_min} onChange={(e) => setForm({ ...form, p5_cost_pct_min: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="P5 Cost Max %" help="CFG_120251 upper cost band gate (default 4.0%).">
              <input type="number" step="0.1" value={form.p5_cost_pct_max} onChange={(e) => setForm({ ...form, p5_cost_pct_max: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="P5 Catastrophe SL %" help="Combined catastrophe stop for CFG_120251 checked before PT (default 0% for exact CFG_120251 parity; e.g. set 35 for a 35% catastrophe cap).">
              <input type="number" step="1" min={0} max={100} value={form.p5_comb_sl_pct} onChange={(e) => setForm({ ...form, p5_comb_sl_pct: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="Max Single Debit %" help="Caps any single long debit basket (P2, P3, P5, S2) at this % of equity/capital (default 20% = ₹2.5L on ₹12.5L).">
              <input type="number" step="1" min={1} max={100} value={form.max_single_debit_pct} onChange={(e) => setForm({ ...form, max_single_debit_pct: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
            <Field label="P5 Min Leg Volume" help="Minimum volume on both ATM CE & PE for CFG_120251 (default 20).">
              <input type="number" min={0} value={form.p5_min_leg_volume} onChange={(e) => setForm({ ...form, p5_min_leg_volume: Number(e.target.value) })} className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white" />
            </Field>
          </div>

          <div className="space-y-2">
            <div className="text-[11px] font-medium text-zinc-400">Enabled Strategies Pool (Primary P1–P5 + Legacy S1–S3)</div>
            <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
              {[...PRIMARY_STRATEGIES, ...LEGACY_STRATEGIES].map((sid) => {
                const checked = form.enabled_strategies?.[sid] ?? PRIMARY_STRATEGIES.includes(sid);
                return (
                  <label key={sid} className="flex items-center gap-2 rounded-xl bg-white/[0.02] border border-white/8 px-3 py-2 text-xs text-zinc-200 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={(e) =>
                        setForm({
                          ...form,
                          enabled_strategies: { ...(form.enabled_strategies || {}), [sid]: e.target.checked },
                        })
                      }
                      className="accent-indigo-500"
                    />
                    <span className="font-mono font-semibold text-white">{sid}</span>
                    <span className="text-[10px] text-zinc-400 truncate">{STRATEGY_META[sid].short}</span>
                  </label>
                );
              })}
            </div>
          </div>

          <label className="flex items-center gap-2.5 rounded-xl bg-white/[0.025] border border-white/8 px-3.5 py-2.5 text-xs text-zinc-200 cursor-pointer">
            <input
              type="checkbox"
              checked={!!form.eval_sl_eod_only}
              onChange={(e) => setForm({ ...form, eval_sl_eod_only: e.target.checked })}
              className="accent-indigo-500"
            />
            <span>Evaluate positional <strong>NRML leg stop-losses at EOD only</strong> ({form.eod_decision_hhmm || '15:05'} IST); mid-day checks keep Profit Targets + Hard Kill Switch active</span>
          </label>
          <label className="flex items-center gap-2.5 rounded-xl bg-white/[0.025] border border-white/8 px-3.5 py-2.5 text-xs text-zinc-200 cursor-pointer">
            <input
              type="checkbox"
              checked={!!form.use_market_order_liquid_exit}
              onChange={(e) => setForm({ ...form, use_market_order_liquid_exit: e.target.checked })}
              className="accent-amber-500"
            />
            <span>Allow <code>MARKET</code> exits with <code>--market-protection -1</code> on liquid index contracts (stock options always use Marketable LIMIT)</span>
          </label>
        </div>

        <button
          onClick={save}
          disabled={saving}
          className="inline-flex items-center gap-2 rounded-xl bg-indigo-600 hover:bg-indigo-500 disabled:opacity-50 px-5 py-2.5 text-xs font-semibold text-white transition-colors"
        >
          <Save className="w-4 h-4" />
          {saving ? 'Saving…' : 'Save Settings'}
        </button>
      </section>

      {/* Kite Session, Host Health & Portability */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-5">
        <section className="glass-card rounded-2xl p-5 space-y-3">
          <div className="flex items-center gap-2">
            <Smartphone className="w-4 h-4 text-emerald-400" />
            <h2 className="text-sm font-semibold text-white">Kite Session &amp; Host Node</h2>
          </div>

          <div className="text-xs space-y-1.5 text-zinc-400 font-mono">
            <div>Host: <span className="text-zinc-200">{state.host.hostname} ({state.host.os} · {state.host.arch})</span></div>
            <div>RAM: <span className="text-zinc-200">{state.host.used_ram_mb} / {state.host.total_ram_mb} MB</span> · Disk free: <span className="text-zinc-200">{state.host.disk_free_gb} GB</span></div>
            {state.host.battery_pct !== undefined && (
              <div className="inline-flex items-center gap-1.5">
                <BatteryCharging className="w-3.5 h-3.5 text-emerald-400" />
                <span>Battery: {state.host.battery_pct}%{state.host.charging ? ' (Charging)' : ''}{state.host.temp_c ? ` · ${state.host.temp_c}°C` : ''}</span>
              </div>
            )}
            <div>Access URL: <span className="text-indigo-300 break-all">{state.host.access_url}</span></div>
            <div>Data dir: <span className="text-zinc-300 break-all">{state.data_dir}</span></div>
            <div className="text-[11px] text-zinc-500 pt-1">{state.last_reconcile_msg}</div>
          </div>

          <div className="flex flex-wrap gap-2 pt-2">
            <button
              onClick={onOpenKiteModal}
              className="rounded-xl bg-emerald-600/20 hover:bg-emerald-600/30 border border-emerald-500/30 px-3 py-2 text-xs font-medium text-emerald-200"
            >
              Open Login / Doctor
            </button>
            <button
              onClick={reconcile}
              className="inline-flex items-center gap-1.5 rounded-xl bg-white/6 hover:bg-white/10 px-3 py-2 text-xs text-zinc-200"
            >
              <RefreshCw className="w-3.5 h-3.5" /> Reconcile
            </button>
            <button
              onClick={logout}
              className="inline-flex items-center gap-1.5 rounded-xl bg-rose-500/12 hover:bg-rose-500/20 px-3 py-2 text-xs text-rose-200"
            >
              <LogOut className="w-3.5 h-3.5" /> Logout
            </button>
          </div>
        </section>

        <section className="glass-card rounded-2xl p-5 space-y-3 flex flex-col justify-between">
          <div className="space-y-2">
            <h2 className="text-sm font-semibold text-white">Backup &amp; Portability</h2>
            <p className="text-xs text-zinc-400 leading-relaxed">
              100% of your SQLite history, Kite session config, API settings, Tailscale identity, and reports live in a single folder. Download a <code className="text-zinc-200">.tar.gz</code> archive to move cleanly to a new phone, laptop, or VPS.
            </p>
          </div>

          <div className="flex flex-wrap gap-2.5 pt-2">
            <button
              onClick={handleExport}
              className="inline-flex items-center gap-2 rounded-xl bg-indigo-600 hover:bg-indigo-500 px-4 py-2.5 text-xs font-semibold text-white"
            >
              <Download className="w-4 h-4" /> Export Full Backup (.tar.gz)
            </button>
            <input
              ref={fileRef}
              type="file"
              accept=".gz,.tar.gz"
              className="hidden"
              onChange={(e) => {
                const file = e.target.files?.[0];
                if (file) handleImport(file);
                e.target.value = '';
              }}
            />
            <button
              onClick={() => fileRef.current?.click()}
              className="inline-flex items-center gap-2 rounded-xl bg-white/6 hover:bg-white/12 border border-white/10 px-4 py-2.5 text-xs font-semibold text-zinc-100"
            >
              <Upload className="w-4 h-4" /> Import Restore
            </button>
            <button
              onClick={async () => {
                if (!window.confirm('Erase ALL trades, orders, equity curves, events, and reports across Live Dry, Replay, and Stress? (Kite login & settings stay safe.)')) return;
                try {
                  await apiFetch('/api/system/clear', { method: 'POST', body: JSON.stringify({ scope: 'all' }) });
                  onToast('success', 'All database history erased — fresh slate ready.');
                  onRefresh();
                } catch (e) {
                  onToast('error', e instanceof Error ? e.message : 'Clear failed');
                }
              }}
              className="inline-flex items-center gap-2 rounded-xl bg-rose-500/15 hover:bg-rose-500/25 border border-rose-500/30 px-4 py-2.5 text-xs font-semibold text-rose-200"
            >
              Reset All History
            </button>
          </div>
        </section>
      </div>
    </div>
  );
}

function Field({ label, help, children }: { label: string; help?: string; children: React.ReactNode }) {
  return (
    <label className="block space-y-1">
      <span className="text-[11px] font-medium text-zinc-400 inline-flex items-center">
        {label}
        {help && <InfoTooltip title={label} text={help} />}
      </span>
      {children}
    </label>
  );
}
