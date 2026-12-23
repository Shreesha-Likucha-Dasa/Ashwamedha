import { CheckCircle2, AlertTriangle, XCircle, X } from 'lucide-react';

export interface ToastItem {
  id: number;
  kind: 'success' | 'warn' | 'error';
  message: string;
}

export function ToastStack({ items, onDismiss }: { items: ToastItem[]; onDismiss: (id: number) => void }) {
  if (items.length === 0) return null;
  return (
    <div className="fixed top-4 right-4 z-[60] flex flex-col gap-2 max-w-sm w-[calc(100vw-2rem)]">
      {items.map((t) => {
        const Icon = t.kind === 'success' ? CheckCircle2 : t.kind === 'warn' ? AlertTriangle : XCircle;
        const color =
          t.kind === 'success'
            ? 'border-emerald-500/30 text-emerald-200'
            : t.kind === 'warn'
            ? 'border-amber-500/30 text-amber-200'
            : 'border-rose-500/30 text-rose-200';
        return (
          <div
            key={t.id}
            className={`glass-card flex items-start gap-2.5 rounded-xl px-3.5 py-2.5 text-xs shadow-xl border ${color}`}
          >
            <Icon className="w-4 h-4 shrink-0 mt-0.5" />
            <span className="flex-1 leading-relaxed">{t.message}</span>
            <button onClick={() => onDismiss(t.id)} className="text-zinc-500 hover:text-zinc-200">
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
