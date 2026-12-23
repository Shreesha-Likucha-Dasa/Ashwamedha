import { useEffect, useRef, useState } from 'react';
import { X, Shield, Terminal, Stethoscope, CheckCircle2, AlertTriangle, Loader2, ChevronDown, ChevronUp } from 'lucide-react';
import { Terminal as XTerm } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import { apiFetch, wsUrl } from '../lib/api';
import type { KiteSessionStatus } from '../types';

interface KiteLoginModalProps {
  open: boolean;
  session: KiteSessionStatus;
  onClose: () => void;
  onUpdated: () => void;
  onToast: (kind: 'success' | 'warn' | 'error', msg: string) => void;
}

interface PromptState {
  field: string;
  label: string;
  secret: boolean;
}

export function KiteLoginModal({ open, session, onClose, onUpdated, onToast }: KiteLoginModalProps) {
  const [userId, setUserId] = useState(session.user_id || '');
  const [fieldVal, setFieldVal] = useState('');
  const [connected, setConnected] = useState(false);
  const [prompt, setPrompt] = useState<PromptState | null>(null);
  const [statusMsg, setStatusMsg] = useState('');
  const [loginDone, setLoginDone] = useState<{ ok: boolean; label: string } | null>(null);
  const [showTerm, setShowTerm] = useState(false);
  const [doctorLoading, setDoctorLoading] = useState(false);
  const [doctorOut, setDoctorOut] = useState('');

  const wsRef = useRef<WebSocket | null>(null);
  const termContainerRef = useRef<HTMLDivElement>(null);
  const xtermRef = useRef<XTerm | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const outputBufferRef = useRef<string[]>([]);

  useEffect(() => {
    if (!open) {
      cleanupWS();
      setPrompt(null);
      setLoginDone(null);
      setStatusMsg('');
      setFieldVal('');
      setShowTerm(false);
    }
    return () => cleanupWS();
  }, [open]);

  useEffect(() => {
    if (!open || !showTerm || !termContainerRef.current) return;
    if (xtermRef.current) {
      fitRef.current?.fit();
      return;
    }
    const term = new XTerm({
      theme: { background: '#07090D', foreground: '#E4E4E7', cursor: '#6366F1' },
      fontFamily: 'JetBrains Mono, monospace',
      fontSize: 12,
      convertEol: true,
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(termContainerRef.current);
    fit.fit();
    for (const chunk of outputBufferRef.current) term.write(chunk);
    term.onData((data) => {
      if (wsRef.current?.readyState === WebSocket.OPEN) {
        wsRef.current.send(JSON.stringify({ type: 'input', data }));
      }
    });
    xtermRef.current = term;
    fitRef.current = fit;
    return () => {
      term.dispose();
      xtermRef.current = null;
      fitRef.current = null;
    };
  }, [open, showTerm]);

  const cleanupWS = () => {
    if (wsRef.current) {
      try {
        wsRef.current.close();
      } catch {
        // ignore
      }
      wsRef.current = null;
    }
    setConnected(false);
  };

  const startLogin = () => {
    cleanupWS();
    outputBufferRef.current = [];
    setLoginDone(null);
    setPrompt(null);
    setStatusMsg('Connecting to secure PTY running `kite auth login`…');

    const url = wsUrl(`/api/kite/login-ws?user_id=${encodeURIComponent(userId.trim())}`);
    const ws = new WebSocket(url);
    wsRef.current = ws;

    ws.onopen = () => setConnected(true);
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data);
        if (msg.type === 'output' && msg.data) {
          outputBufferRef.current.push(msg.data);
          xtermRef.current?.write(msg.data);
        } else if (msg.type === 'status') {
          setStatusMsg(msg.label || '');
        } else if (msg.type === 'prompt') {
          setPrompt({ field: msg.field, label: msg.label, secret: !!msg.secret });
          setFieldVal('');
        } else if (msg.type === 'error') {
          setLoginDone({ ok: false, label: msg.label || 'PTY error' });
          setShowTerm(true);
        } else if (msg.type === 'done') {
          setLoginDone({ ok: !!msg.success, label: msg.label || 'Session finished' });
          setPrompt(null);
          cleanupWS();
          if (msg.success) {
            onToast('success', 'Kite session refreshed successfully!');
            onUpdated();
          }
        }
      } catch {
        // ignore malformed message
      }
    };
    ws.onerror = () => {
      setStatusMsg('WebSocket connection error.');
      setConnected(false);
    };
    ws.onclose = () => setConnected(false);
  };

  const sendAnswer = () => {
    if (!wsRef.current || wsRef.current.readyState !== WebSocket.OPEN) return;
    const val = fieldVal;
    setFieldVal(''); // Immediately drop secret from UI state.
    wsRef.current.send(JSON.stringify({ type: 'answer', field: prompt?.field || 'input', value: val }));
  };

  const runDoctor = async () => {
    setDoctorLoading(true);
    try {
      const res = await apiFetch<{ ok: boolean; raw: string; error?: string }>('/api/kite/doctor', { method: 'POST' });
      setDoctorOut(res.raw || res.error || JSON.stringify(res, null, 2));
      onToast(res.ok ? 'success' : 'warn', res.ok ? 'Kite Doctor passed!' : 'Kite Doctor flagged an issue.');
      onUpdated();
    } catch (e) {
      setDoctorOut(e instanceof Error ? e.message : 'Doctor failed');
    } finally {
      setDoctorLoading(false);
    }
  };

  if (!open) return null;

  return (
    <div className="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-black/70 backdrop-blur-sm p-0 sm:p-4">
      <div className="glass-card w-full sm:max-w-lg rounded-t-3xl sm:rounded-2xl max-h-[90dvh] flex flex-col overflow-hidden shadow-2xl border border-white/10">
        {/* Header */}
        <div className="flex items-center justify-between px-5 py-4 border-b border-white/8">
          <div className="flex items-center gap-2.5">
            <div className="w-8 h-8 rounded-lg bg-emerald-500/15 border border-emerald-500/25 flex items-center justify-center">
              <Shield className="w-4 h-4 text-emerald-400" />
            </div>
            <div>
              <h2 className="text-sm font-semibold text-white">Kite Session Login</h2>
              <p className="text-[11px] text-zinc-400">
                Credentials stream directly to PTY &amp; are never logged or saved
              </p>
            </div>
          </div>
          <button onClick={onClose} className="p-1.5 rounded-lg text-zinc-400 hover:text-white hover:bg-white/5">
            <X className="w-4 h-4" />
          </button>
        </div>

        {/* Body */}
        <div className="p-5 space-y-4 overflow-y-auto">
          <div className="flex items-center justify-between rounded-xl bg-white/[0.03] border border-white/8 px-3.5 py-2.5 text-xs">
            <div className="flex items-center gap-2">
              <span className={`w-2 h-2 rounded-full ${session.connected ? 'bg-emerald-400' : 'bg-amber-400'}`} />
              <span className="text-zinc-200 font-medium">
                {session.connected ? `Connected${session.user_id ? ` • ${session.user_id}` : ''}` : 'Session Expired / Logged Out'}
              </span>
            </div>
            <button
              onClick={runDoctor}
              disabled={doctorLoading}
              className="inline-flex items-center gap-1.5 rounded-lg bg-white/6 hover:bg-white/10 px-2.5 py-1 text-[11px] font-medium text-zinc-200 transition-colors"
            >
              {doctorLoading ? <Loader2 className="w-3 h-3 animate-spin" /> : <Stethoscope className="w-3 h-3" />}
              Run Doctor
            </button>
          </div>

          {/* Guided Form Mode */}
          {!connected && !loginDone && (
            <div className="space-y-3">
              <div>
                <label className="block text-xs font-medium text-zinc-300 mb-1.5">Zerodha Client ID (optional)</label>
                <input
                  type="text"
                  value={userId}
                  onChange={(e) => setUserId(e.target.value.toUpperCase())}
                  placeholder="e.g. AB1234"
                  className="w-full rounded-xl bg-[#0D1119] border border-white/10 px-3 py-2.5 text-sm font-mono text-white placeholder:text-zinc-600 focus:outline-none focus:border-indigo-500/60"
                />
              </div>
              <button
                onClick={startLogin}
                className="w-full rounded-xl bg-indigo-600 hover:bg-indigo-500 px-4 py-2.5 text-sm font-medium text-white transition-colors"
              >
                Start Secure Login / Refresh Token
              </button>
            </div>
          )}

          {connected && (
            <div className="rounded-xl bg-indigo-500/8 border border-indigo-500/20 p-4 space-y-3">
              <div className="flex items-center gap-2 text-xs text-indigo-200">
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                <span>{statusMsg || 'Waiting for next Kite prompt…'}</span>
              </div>

              {prompt && (
                <div className="space-y-2">
                  <label className="block text-xs font-medium text-white">{prompt.label}</label>
                  <div className="flex gap-2">
                    <input
                      type={prompt.secret ? 'password' : 'text'}
                      value={fieldVal}
                      onChange={(e) => setFieldVal(e.target.value)}
                      onKeyDown={(e) => e.key === 'Enter' && sendAnswer()}
                      autoFocus
                      placeholder={
                        prompt.field === 'password'
                          ? 'Enter Kite password'
                          : prompt.field === 'otp'
                          ? 'Enter 6-digit TOTP / SMS OTP'
                          : prompt.field === 'method'
                          ? 'Press Enter or enter choice'
                          : 'Enter value'
                      }
                      className="flex-1 rounded-xl bg-[#090B10] border border-white/15 px-3 py-2 text-sm font-mono text-white focus:outline-none focus:border-indigo-400"
                    />
                    <button
                      onClick={sendAnswer}
                      className="rounded-xl bg-emerald-600 hover:bg-emerald-500 px-4 py-2 text-xs font-semibold text-white"
                    >
                      Send
                    </button>
                  </div>
                </div>
              )}
            </div>
          )}

          {loginDone && (
            <div
              className={`rounded-xl border px-3.5 py-3 text-xs flex items-start gap-2.5 ${
                loginDone.ok
                  ? 'bg-emerald-500/10 border-emerald-500/25 text-emerald-200'
                  : 'bg-amber-500/10 border-amber-500/25 text-amber-200'
              }`}
            >
              {loginDone.ok ? (
                <CheckCircle2 className="w-4 h-4 shrink-0 mt-0.5" />
              ) : (
                <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5" />
              )}
              <div className="space-y-2 flex-1">
                <p>{loginDone.label}</p>
                {!loginDone.ok && (
                  <button
                    onClick={startLogin}
                    className="rounded-lg bg-white/10 hover:bg-white/15 px-2.5 py-1 text-[11px] font-medium text-white"
                  >
                    Try Again
                  </button>
                )}
              </div>
            </div>
          )}

          {doctorOut && (
            <div className="space-y-1.5">
              <div className="text-[11px] font-medium text-zinc-400">Doctor Diagnostic Output</div>
              <pre className="rounded-xl bg-[#07090D] border border-white/8 p-3 text-[11px] font-mono text-zinc-300 overflow-x-auto max-h-40">
                {doctorOut}
              </pre>
            </div>
          )}

          {/* Expandable xterm.js fallback */}
          <div className="border-t border-white/8 pt-3">
            <button
              type="button"
              onClick={() => setShowTerm((v) => !v)}
              className="flex items-center justify-between w-full text-xs text-zinc-400 hover:text-zinc-200"
            >
              <span className="inline-flex items-center gap-1.5">
                <Terminal className="w-3.5 h-3.5" />
                Terminal Fallback (xterm.js)
              </span>
              {showTerm ? <ChevronUp className="w-4 h-4" /> : <ChevronDown className="w-4 h-4" />}
            </button>
            {showTerm && (
              <div className="mt-2.5 rounded-xl overflow-hidden border border-white/10 bg-[#07090D] p-2">
                <div ref={termContainerRef} className="h-48 w-full" />
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
