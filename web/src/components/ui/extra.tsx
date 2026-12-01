import { useState, type ReactNode } from 'react';
import { Search, TrendingDown, TrendingUp } from 'lucide-react';

const HUES = ['#3847ff', '#0a7a55', '#c8340a', '#7a3ff2', '#0b7285', '#b3261e'];
const initials = (n: string) => n.split(/[\s._-]+/).filter(Boolean).slice(0, 2).map(s => s[0]!.toUpperCase()).join('');
export function Avatar({ name, size = 28 }: { name: string; size?: number }) {
  const h = HUES[[...name].reduce((a, c) => a + c.charCodeAt(0), 0) % HUES.length];
  return <span className="avatar" style={{ width: size, height: size, background: h, fontSize: size * 0.4 }} aria-hidden="true">{name === 'controller' ? '⚙' : initials(name)}</span>;
}
export function Kbd({ children }: { children: ReactNode }) { return <kbd className="kbd">{children}</kbd>; }

export function SearchInput({ value, onChange, placeholder }: { value: string; onChange: (v: string) => void; placeholder: string }) {
  return <label className="sinput"><Search size={15} aria-hidden="true" /><input value={value} onChange={e => onChange(e.target.value)} placeholder={placeholder} aria-label={placeholder} /></label>;
}

export function Chips<T extends string>({ value, onChange, items }: { value: T; onChange: (v: T) => void; items: { id: T; label: string; count?: number }[] }) {
  return <div className="chips" role="tablist">{items.map(i => <button key={i.id} role="tab" aria-selected={value === i.id} className={value === i.id ? 'on' : ''} onClick={() => onChange(i.id)}>{i.label}{i.count !== undefined && <span>{i.count}</span>}</button>)}</div>;
}

/** Tiny line chart for stat tiles. */
export function Tiny({ data, tone = 'accent' }: { data: number[]; tone?: 'accent' | 'live' | 'good' }) {
  const w = 120, h = 36, max = Math.max(...data), min = Math.min(...data);
  const x = (i: number) => (i / (data.length - 1)) * w, y = (v: number) => h - 3 - ((v - min) / (max - min || 1)) * (h - 6);
  const d = data.map((v, i) => `${i ? 'L' : 'M'}${x(i).toFixed(1)},${y(v).toFixed(1)}`).join(' ');
  return <svg className={`tiny tiny-${tone}`} viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" aria-hidden="true"><path d={`${d} L${w},${h} L0,${h} Z`} className="tiny-a" /><path d={d} className="tiny-l" /></svg>;
}

export function StatTile({ label, value, delta, good, series, tone, hint }: { label: string; value: ReactNode; delta?: string; good?: boolean; series?: number[]; tone?: 'accent' | 'live' | 'good'; hint?: string }) {
  const up = delta?.startsWith('+');
  return (
    <div className="stat">
      <span className="stat-l">{label}</span>
      <div className="stat-row"><b className="stat-v">{value}</b>{series && <Tiny data={series} tone={tone} />}</div>
      <div className="stat-f">
        {delta && <span className={`delta ${good ? 'delta-good' : 'delta-bad'}`}>{/^[+-]/.test(delta) && (up ? <TrendingUp size={13} /> : <TrendingDown size={13} />)}{delta}</span>}
        {hint && <span className="muted">{hint}</span>}
      </div>
    </div>
  );
}

/** One-row dot strip. Used in lists to show how far a rollout has reached. */
export function MiniField({ percent, shadow, bad }: { percent: number; shadow?: boolean; bad?: boolean }) {
  const n = 28, on = percent > 0 ? Math.max(1, Math.round((percent / 100) * n)) : 0;
  return <span className={`mini ${bad ? 'mini-bad' : ''}`} role="img" aria-label={`${percent}% of agents`}>{Array.from({ length: n }, (_, i) => <i key={i} className={i < on ? 'on' : shadow ? 'ring' : ''} />)}</span>;
}

export function Section({ title, aside, children, pad = true }: { title: string; aside?: ReactNode; children: ReactNode; pad?: boolean }) {
  return <section className="card sec"><header className="sec-h"><h2>{title}</h2>{aside && <div>{aside}</div>}</header><div className={pad ? 'sec-b' : ''}>{children}</div></section>;
}

export function CopyButton({ text, label = 'Copy' }: { text: string; label?: string }) {
  const [ok, setOk] = useState(false);
  return <button className="btn btn-ghost btn-sm" onClick={() => { try { navigator.clipboard.writeText(text); } catch { /* ignore */ } setOk(true); setTimeout(() => setOk(false), 1400); }}>{ok ? 'Copied' : label}</button>;
}
