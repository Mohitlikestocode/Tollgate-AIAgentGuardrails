export function timeAgo(iso: string, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (s < 45) return 'just now';
  const m = Math.round(s / 60); if (m < 60) return `${m} min ago`;
  const h = Math.round(m / 60); if (h < 24) return `${h} h ago`;
  const d = Math.round(h / 24); return `${d} d ago`;
}
export function inFuture(iso: string, now = Date.now()): string {
  const s = Math.max(0, Math.round((new Date(iso).getTime() - now) / 1000));
  const m = Math.round(s / 60); return m < 1 ? 'under a minute' : m < 60 ? `about ${m} min` : `about ${Math.round(m / 60)} h`;
}
export function stepLabel(step: number | 'shadow'): string { return step === 'shadow' ? 'Test quietly' : `${step}%`; }
export function fmtNum(n: number): string { return new Intl.NumberFormat('en').format(n); }
export function pct(n: number, digits = 1): string { return `${n.toFixed(digits)}%`; }
