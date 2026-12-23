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
import { HELP } from '../data/helpText';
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
  const [saving, setSaving] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    apiFetch<Settings>('/api/settings')
      .then((s) => {
        setForm(s);
        setBanText((s.fno_ban_list || []).join(', '));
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
        <h2 className="text-sm font-semibold text-white">Risk Caps &amp; Strategy Parameters</h2>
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
          <Field label="Max Daily Loss (₹)" help={HELP.controls.maxDailyLoss}>
            <input
              type="number"
              value={form.max_daily_loss_inr}
              onChange={(e) => setForm({ ...form, max_daily_loss_inr: Number(e.target.value) })}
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
          <Field label="MIS Exit (HH:MM IST)">
            <input
              type="text"
              value={form.intraday_exit_hhmm}
              onChange={(e) => setForm({ ...form, intraday_exit_hhmm: e.target.value })}
              className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2 text-xs font-mono text-white"
            />
          </Field>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
          <Field label="Underlying Index / NIFTY 50 Stock">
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
