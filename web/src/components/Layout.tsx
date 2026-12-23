import { useState, type ReactNode } from 'react';
import {
  Activity,
  BrainCircuit,
  FlaskConical,
  BookOpen,
  Settings,
  ShieldCheck,
  PanelLeftClose,
  PanelLeftOpen,
  AlertOctagon,
} from 'lucide-react';
import type { DashboardState } from '../types';

export type NavTab = 'overview' | 'ai' | 'lab' | 'journal' | 'settings';

const NAV_ITEMS: { id: NavTab; label: string; shortLabel: string; icon: typeof Activity }[] = [
  { id: 'overview', label: 'Overview', shortLabel: 'Home', icon: Activity },
  { id: 'ai', label: 'AI Brain', shortLabel: 'AI Brain', icon: BrainCircuit },
  { id: 'lab', label: 'Lab (Replay & Stress)', shortLabel: 'Lab', icon: FlaskConical },
  { id: 'journal', label: 'Journal & Reports', shortLabel: 'Journal', icon: BookOpen },
  { id: 'settings', label: 'Settings', shortLabel: 'Settings', icon: Settings },
];

interface LayoutProps {
  activeTab: NavTab;
  onSelectTab: (t: NavTab) => void;
  state: DashboardState;
  onOpenKiteModal: () => void;
  children: ReactNode;
}

export function Layout({ activeTab, onSelectTab, state, onOpenKiteModal, children }: LayoutProps) {
  const [collapsed, setCollapsed] = useState(false);

  const kiteConnected = state.kite_session.connected;
  const kitePillLabel = kiteConnected
    ? `Connected${state.kite_session.user_id ? ` • ${state.kite_session.user_id}` : ''}`
    : 'Session Expired — Refresh';

  return (
    <div className="min-h-dvh flex flex-col md:flex-row">
      {/* Desktop Collapsible Left Rail */}
      <aside
        className={`hidden md:flex flex-col shrink-0 border-r border-white/6 bg-[#0B0E15]/80 backdrop-blur-md transition-all duration-200 sticky top-0 h-dvh ${
          collapsed ? 'w-[68px]' : 'w-[228px]'
        }`}
      >
        <div className="flex items-center justify-between px-4 h-16 border-b border-white/6">
          <div className="flex items-center gap-2.5 overflow-hidden">
            <div className="w-8 h-8 rounded-xl bg-emerald-500/15 border border-emerald-500/30 flex items-center justify-center shrink-0">
              <ShieldCheck className="w-4 h-4 text-emerald-400" />
            </div>
            {!collapsed && (
              <div className="truncate">
                <div className="text-sm font-semibold tracking-tight text-white">KiteEdge</div>
                <div className="text-[10px] text-zinc-500 font-medium tracking-wide uppercase">Hybrid Engine</div>
              </div>
            )}
          </div>
          {!collapsed && (
            <button
              onClick={() => setCollapsed(true)}
              className="text-zinc-500 hover:text-zinc-200 p-1 rounded-lg"
              aria-label="Collapse sidebar"
            >
              <PanelLeftClose className="w-4 h-4" />
            </button>
          )}
        </div>

        <nav className="flex-1 p-3 space-y-1">
          {NAV_ITEMS.map(({ id, label, icon: Icon }) => {
            const active = activeTab === id;
            return (
              <button
                key={id}
                onClick={() => onSelectTab(id)}
                title={collapsed ? label : undefined}
                className={`w-full flex items-center gap-3 px-3 py-2.5 rounded-xl text-sm font-medium transition-colors ${
                  active
                    ? 'bg-indigo-500/15 text-indigo-200 border border-indigo-500/25'
                    : 'text-zinc-400 hover:text-zinc-100 hover:bg-white/[0.04] border border-transparent'
                }`}
              >
                <Icon className={`w-4 h-4 shrink-0 ${active ? 'text-indigo-300' : ''}`} />
                {!collapsed && <span className="truncate">{label}</span>}
              </button>
            );
          })}
        </nav>

        <div className="p-3 border-t border-white/6 space-y-2">
          {collapsed && (
            <button
              onClick={() => setCollapsed(false)}
              className="w-full flex items-center justify-center p-2 text-zinc-500 hover:text-zinc-200 rounded-xl hover:bg-white/5"
              aria-label="Expand sidebar"
            >
              <PanelLeftOpen className="w-4 h-4" />
            </button>
          )}
          {!collapsed && (
            <div className="rounded-xl bg-white/[0.03] border border-white/6 px-3 py-2.5 text-[11px] space-y-1">
              <div className="flex items-center justify-between text-zinc-400">
                <span>Safety Lock</span>
                <span className={state.effective_dry_run ? 'text-amber-300 font-semibold' : 'text-rose-400 font-semibold'}>
                  {state.effective_dry_run ? 'DRY-RUN' : 'LIVE'}
                </span>
              </div>
              <div className="flex items-center justify-between text-zinc-500 font-mono text-[10px]">
                <span>{state.host.hostname}</span>
                {state.host.battery_pct !== undefined && <span>{state.host.battery_pct}%</span>}
              </div>
            </div>
          )}
        </div>
      </aside>

      {/* Main Content Area */}
      <div className="flex-1 flex flex-col min-w-0">
        {/* Sticky Top Header Bar */}
        <header className="sticky top-0 z-30 h-14 md:h-16 px-4 md:px-6 flex items-center justify-between gap-3 border-b border-white/6 bg-[#090B10]/85 backdrop-blur-md pt-safe">
          <div className="flex items-center gap-2.5 min-w-0">
            <div className="md:hidden w-7 h-7 rounded-lg bg-emerald-500/15 border border-emerald-500/30 flex items-center justify-center shrink-0">
              <ShieldCheck className="w-4 h-4 text-emerald-400" />
            </div>
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <span className="text-sm font-semibold text-white truncate">
                  {NAV_ITEMS.find((n) => n.id === activeTab)?.label}
                </span>
                <span
                  className={`hidden sm:inline-flex items-center px-2 py-0.5 rounded-full text-[10px] font-semibold tracking-wide ${
                    state.effective_dry_run
                      ? 'bg-amber-500/15 text-amber-300 border border-amber-500/25'
                      : 'bg-rose-500/15 text-rose-300 border border-rose-500/25'
                  }`}
                >
                  {state.effective_dry_run ? 'DRY-RUN SAFE' : 'UNSAFE LIVE'}
                </span>
                {state.kill_switch.tripped && (
                  <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-semibold bg-rose-500/20 text-rose-300 border border-rose-500/30">
                    <AlertOctagon className="w-3 h-3" />
                    LOCKED
                  </span>
                )}
              </div>
              <div className="text-[11px] text-zinc-500 font-mono truncate">
                {state.is_virtual_clock ? 'VIRTUAL ' : ''}
                {state.now_ist}
              </div>
            </div>
          </div>

          <button
            onClick={onOpenKiteModal}
            className={`shrink-0 inline-flex items-center gap-2 rounded-full px-3 py-1.5 text-xs font-medium border transition-colors ${
              kiteConnected
                ? 'bg-emerald-500/10 border-emerald-500/25 text-emerald-200 hover:bg-emerald-500/15'
                : 'bg-amber-500/10 border-amber-500/30 text-amber-200 hover:bg-amber-500/20'
            }`}
          >
            <span className={`w-2 h-2 rounded-full ${kiteConnected ? 'bg-emerald-400' : 'bg-amber-400 animate-pulse'}`} />
            <span className="hidden sm:inline">{kitePillLabel}</span>
            <span className="sm:hidden">{kiteConnected ? state.kite_session.user_id || 'Kite OK' : 'Login'}</span>
          </button>
        </header>

        {/* Scrollable View Body */}
        <main className="flex-1 px-4 md:px-6 py-5 pb-24 md:pb-8 max-w-6xl w-full mx-auto space-y-5">
          {children}
        </main>
      </div>

      {/* Mobile Thumb-Friendly Bottom Tab Bar */}
      <nav className="md:hidden fixed bottom-0 inset-x-0 z-30 border-t border-white/8 bg-[#0B0E15]/92 backdrop-blur-lg pb-safe">
        <div className="grid grid-cols-5 h-14 px-1">
          {NAV_ITEMS.map(({ id, shortLabel, icon: Icon }) => {
            const active = activeTab === id;
            return (
              <button
                key={id}
                onClick={() => onSelectTab(id)}
                className={`flex flex-col items-center justify-center gap-0.5 text-[10px] font-medium transition-colors ${
                  active ? 'text-indigo-300' : 'text-zinc-500'
                }`}
              >
                <Icon className={`w-[18px] h-[18px] ${active ? 'text-indigo-400' : ''}`} />
                <span>{shortLabel}</span>
              </button>
            );
          })}
        </div>
      </nav>
    </div>
  );
}
