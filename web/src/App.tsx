import { useCallback, useEffect, useRef, useState } from 'react';
import { apiFetch, UnauthorizedError, wsUrl } from './lib/api';
import type { DashboardState, ExecutionMode, InstrumentInfo, ProductType, SelectionMode, StrategyID } from './types';
import { AuthGate } from './components/AuthGate';
import { Layout, type NavTab } from './components/Layout';
import { KiteLoginModal } from './components/KiteLoginModal';
import { ToastStack, type ToastItem } from './components/Toast';
import { OverviewView } from './views/OverviewView';
import { AIBrainView } from './views/AIBrainView';
import { LabView } from './views/LabView';
import { JournalView } from './views/JournalView';
import { SettingsView } from './views/SettingsView';

export function App() {
  const [unlocked, setUnlocked] = useState(true);
  const [state, setState] = useState<DashboardState | null>(null);
  const [instruments, setInstruments] = useState<InstrumentInfo[]>([]);
  const [tab, setTab] = useState<NavTab>('overview');
  const [kiteModalOpen, setKiteModalOpen] = useState(false);
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const toastIdRef = useRef(1);

  const pushToast = useCallback((kind: ToastItem['kind'], message: string) => {
    const id = toastIdRef.current++;
    setToasts((prev) => [...prev.slice(-3), { id, kind, message }]);
    setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
    }, 4500);
  }, []);

  const fetchState = useCallback(async () => {
    try {
      const next = await apiFetch<DashboardState>('/api/state');
      setState(next);
      setUnlocked(true);
    } catch (e) {
      if (e instanceof UnauthorizedError) {
        setUnlocked(false);
      }
    }
  }, []);

  useEffect(() => {
    fetchState();
  }, [fetchState]);

  useEffect(() => {
    if (!unlocked) return;
    apiFetch<InstrumentInfo[]>('/api/instruments')
      .then((list) => setInstruments(list))
      .catch(() => {});
  }, [unlocked]);

  useEffect(() => {
    if (!unlocked) return;
    let ws: WebSocket | null = null;
    let closed = false;
    let timer: ReturnType<typeof setTimeout>;

    const connect = () => {
      ws = new WebSocket(wsUrl('/api/ws'));
      ws.onmessage = () => {
        fetchState();
      };
      ws.onclose = () => {
        if (!closed) timer = setTimeout(connect, 2500);
      };
    };
    connect();
    const poll = setInterval(fetchState, 5000);
    return () => {
      closed = true;
      clearTimeout(timer);
      clearInterval(poll);
      ws?.close();
    };
  }, [unlocked, fetchState]);

  const handleSwitchMode = async (mode: ExecutionMode) => {
    try {
      const next = await apiFetch<DashboardState>('/api/mode', {
        method: 'POST',
        body: JSON.stringify({ mode }),
      });
      setState(next);
      pushToast('success', `Switched to ${mode} mode.`);
    } catch (e) {
      pushToast('error', e instanceof Error ? e.message : 'Mode switch failed');
    }
  };

  const handleUpdateControl = async (
    selection_mode: SelectionMode,
    manual_strategy: StrategyID,
    product: ProductType,
    expiry_mode?: 'auto_roll' | 'nearest' | 'next',
    scanner_enabled?: boolean
  ) => {
    try {
      const next = await apiFetch<DashboardState>('/api/strategy/control', {
        method: 'POST',
        body: JSON.stringify({ selection_mode, manual_strategy, product, expiry_mode, scanner_enabled }),
      });
      setState(next);
    } catch (e) {
      pushToast('error', e instanceof Error ? e.message : 'Update failed');
    }
  };

  const handleRunScan = async () => {
    try {
      await apiFetch('/api/scanner/run', { method: 'POST' });
      pushToast('success', 'NIFTY 50 2-stage scan completed.');
      fetchState();
    } catch (e) {
      pushToast('error', e instanceof Error ? e.message : 'Scan failed');
    }
  };

  const handleCheckNow = async () => {
    try {
      const res = await apiFetch<{ ok: boolean; error?: string; state: DashboardState }>('/api/live/check', {
        method: 'POST',
      });
      setState(res.state);
      if (res.ok) {
        pushToast('success', 'On-demand live check completed.');
      } else {
        pushToast('warn', res.error || 'Check skipped or session expired.');
      }
    } catch (e) {
      pushToast('error', e instanceof Error ? e.message : 'Check failed');
    }
  };

  const handleTripKill = async () => {
    try {
      await apiFetch('/api/kill-switch/trip', {
        method: 'POST',
        body: JSON.stringify({ reason: 'Emergency Kill Switch triggered from dashboard' }),
      });
      pushToast('warn', 'Kill Switch tripped — all legs squared off and trading locked.');
      fetchState();
    } catch (e) {
      pushToast('error', e instanceof Error ? e.message : 'Kill switch failed');
    }
  };

  const handleResetKill = async (acknowledged: boolean) => {
    try {
      await apiFetch('/api/kill-switch/reset', {
        method: 'POST',
        body: JSON.stringify({ acknowledged }),
      });
      pushToast('success', 'Kill Switch lock cleared.');
      fetchState();
    } catch (e) {
      pushToast('error', e instanceof Error ? e.message : 'Reset failed');
    }
  };

  const handleSwitchUnderlying = async (symbol: string) => {
    try {
      const next = await apiFetch<DashboardState>('/api/underlying', {
        method: 'POST',
        body: JSON.stringify({ symbol }),
      });
      setState(next);
      pushToast('success', `Switched underlying to ${symbol}.`);
    } catch (e) {
      pushToast('error', e instanceof Error ? e.message : 'Switch failed');
    }
  };

  const handleClearMode = async (scope: 'live-dry' | 'replay' | 'stress') => {
    try {
      const next = await apiFetch<DashboardState>('/api/system/clear', {
        method: 'POST',
        body: JSON.stringify({ scope }),
      });
      setState(next);
      pushToast('success', `Cleared ${scope} room data.`);
    } catch (e) {
      pushToast('error', e instanceof Error ? e.message : 'Clear failed');
    }
  };

  if (!unlocked) {
    return (
      <>
        <AuthGate onUnlocked={() => { setUnlocked(true); fetchState(); }} />
        <ToastStack items={toasts} onDismiss={(id) => setToasts((p) => p.filter((t) => t.id !== id))} />
      </>
    );
  }

  if (!state) {
    return (
      <div className="min-h-dvh flex items-center justify-center text-xs font-mono text-zinc-500">
        Connecting to KiteEdge…
      </div>
    );
  }

  return (
    <>
      <Layout
        activeTab={tab}
        onSelectTab={setTab}
        state={state}
        onOpenKiteModal={() => setKiteModalOpen(true)}
      >
        {tab === 'overview' && (
          <OverviewView
            state={state}
            instruments={instruments}
            onSwitchMode={handleSwitchMode}
            onSwitchUnderlying={handleSwitchUnderlying}
            onUpdateControl={handleUpdateControl}
            onRunScan={handleRunScan}
            onCheckNow={handleCheckNow}
            onTripKillSwitch={handleTripKill}
            onResetKillSwitch={handleResetKill}
            onClearMode={handleClearMode}
            onNavigateLab={() => setTab('lab')}
          />
        )}
        {tab === 'ai' && (
          <AIBrainView state={state} onRefresh={fetchState} onToast={pushToast} />
        )}
        {tab === 'lab' && (
          <LabView state={state} instruments={instruments} onRefresh={fetchState} onToast={pushToast} />
        )}
        {tab === 'journal' && <JournalView />}
        {tab === 'settings' && (
          <SettingsView
            state={state}
            instruments={instruments}
            onRefresh={fetchState}
            onOpenKiteModal={() => setKiteModalOpen(true)}
            onToast={pushToast}
          />
        )}
      </Layout>

      <KiteLoginModal
        open={kiteModalOpen}
        session={state.kite_session}
        onClose={() => setKiteModalOpen(false)}
        onUpdated={fetchState}
        onToast={pushToast}
      />
      <ToastStack items={toasts} onDismiss={(id) => setToasts((p) => p.filter((t) => t.id !== id))} />
    </>
  );
}

export default App;
