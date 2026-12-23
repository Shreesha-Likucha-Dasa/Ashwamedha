import type { EquityPoint } from '../types';

interface SparklineProps {
  points: EquityPoint[];
  height?: number;
  showBaseline?: boolean;
}

export function Sparkline({ points, height = 140, showBaseline = false }: SparklineProps) {
  if (!points || points.length < 2) {
    return (
      <div
        className="flex items-center justify-center rounded-xl border border-dashed border-white/10 text-xs text-zinc-500"
        style={{ height }}
      >
        Waiting for ticks or simulation data…
      </div>
    );
  }

  const width = 640;
  const padX = 8;
  const padY = 12;

  const vals = points.flatMap((p) => (showBaseline ? [p.mtm, p.baseline_mtm, 0] : [p.mtm, 0]));
  const minVal = Math.min(...vals);
  const maxVal = Math.max(...vals);
  const span = Math.max(100, maxVal - minVal);

  const xOf = (i: number) => padX + (i / (points.length - 1)) * (width - padX * 2);
  const yOf = (v: number) => padY + (1 - (v - minVal) / span) * (height - padY * 2);

  const linePath = points.map((p, i) => `${i === 0 ? 'M' : 'L'}${xOf(i).toFixed(1)},${yOf(p.mtm).toFixed(1)}`).join(' ');
  const basePath = showBaseline
    ? points.map((p, i) => `${i === 0 ? 'M' : 'L'}${xOf(i).toFixed(1)},${yOf(p.baseline_mtm).toFixed(1)}`).join(' ')
    : '';
  const zeroY = yOf(0);
  const last = points[points.length - 1];
  const isPositive = last.mtm >= 0;
  const stroke = isPositive ? '#10B981' : '#F43F5E';
  const fillId = isPositive ? 'kiteGradPos' : 'kiteGradNeg';
  const areaPath = `${linePath} L${xOf(points.length - 1).toFixed(1)},${height - padY} L${xOf(0).toFixed(1)},${height - padY} Z`;

  return (
    <svg viewBox={`0 0 ${width} ${height}`} className="w-full overflow-visible" style={{ height }} preserveAspectRatio="none">
      <defs>
        <linearGradient id={fillId} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor={stroke} stopOpacity="0.28" />
          <stop offset="100%" stopColor={stroke} stopOpacity="0.0" />
        </linearGradient>
      </defs>
      <line x1={padX} y1={zeroY} x2={width - padX} y2={zeroY} stroke="rgba(255,255,255,0.1)" strokeDasharray="4 4" />
      <path d={areaPath} fill={`url(#${fillId})`} />
      {showBaseline && (
        <path d={basePath} fill="none" stroke="rgba(161,161,170,0.45)" strokeWidth="1.5" strokeDasharray="5 4" />
      )}
      <path d={linePath} fill="none" stroke={stroke} strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" />
      <circle cx={xOf(points.length - 1)} cy={yOf(last.mtm)} r="3.5" fill={stroke} />
    </svg>
  );
}
