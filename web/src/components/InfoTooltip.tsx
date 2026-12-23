import { useState, useRef, useEffect } from 'react';
import { HelpCircle } from 'lucide-react';

interface InfoTooltipProps {
  text: string;
  title?: string;
}

export function InfoTooltip({ text, title }: InfoTooltipProps) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLSpanElement>(null);

  useEffect(() => {
    if (!open) return;
    const onOutside = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener('mousedown', onOutside);
    return () => document.removeEventListener('mousedown', onOutside);
  }, [open]);

  return (
    <span ref={ref} className="relative inline-flex items-center align-middle ml-1">
      <button
        type="button"
        onClick={(e) => {
          e.stopPropagation();
          setOpen((v) => !v);
        }}
        onMouseEnter={() => setOpen(true)}
        onMouseLeave={() => setOpen(false)}
        aria-label={title || 'Help info'}
        className="text-zinc-500 hover:text-indigo-300 transition-colors focus:outline-none p-0.5 rounded-full"
      >
        <HelpCircle className="w-3.5 h-3.5" />
      </button>
      {open && (
        <span
          role="tooltip"
          className="fixed sm:absolute z-50 left-4 right-4 sm:left-1/2 sm:right-auto sm:-translate-x-1/2 bottom-20 sm:bottom-full sm:mb-2 sm:w-72 rounded-xl border border-white/10 bg-[#121622]/95 px-3.5 py-2.5 text-xs leading-relaxed text-zinc-200 shadow-2xl backdrop-blur-md pointer-events-none"
        >
          {title && <span className="block font-semibold text-white mb-1">{title}</span>}
          {text}
        </span>
      )}
    </span>
  );
}
