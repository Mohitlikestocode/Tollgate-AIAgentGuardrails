import { createContext, useCallback, useContext, useEffect, useRef, useState, type ButtonHTMLAttributes, type ReactNode } from 'react';
import { Link, type LinkProps } from 'react-router-dom';
import { AlertTriangle, Inbox } from 'lucide-react';

type Variant = 'primary' | 'accent' | 'ghost' | 'danger' | 'light';
const vcls = (v: Variant, size: 'sm' | 'md' | 'lg') => `btn btn-${v} btn-${size}`;

export function Button({ variant = 'ghost', size = 'md', className = '', ...p }: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: Variant; size?: 'sm' | 'md' | 'lg' }) {
  return <button type="button" className={`${vcls(variant, size)} ${className}`} {...p} />;
}
export function ButtonLink({ variant = 'ghost', size = 'md', className = '', ...p }: LinkProps & { variant?: Variant; size?: 'sm' | 'md' | 'lg' }) {
  return <Link className={`${vcls(variant, size)} ${className}`} {...p} />;
}

export type Tone = 'neutral' | 'info' | 'good' | 'warn' | 'bad' | 'live';
export function Pill({ tone = 'neutral', children, dot }: { tone?: Tone; children: ReactNode; dot?: boolean }) {
  return <span className={`pill pill-${tone}`}>{dot && <i className="pill-dot" />}{children}</span>;
}

export function Card({ children, className = '', pad = true }: { children: ReactNode; className?: string; pad?: boolean }) {
  return <section className={`card ${pad ? 'card-pad' : ''} ${className}`}>{children}</section>;
}
export function Skeleton({ h = 16, w = '100%' }: { h?: number; w?: number | string }) { return <span className="skeleton" style={{ height: h, width: w }} aria-hidden="true" />; }

export function EmptyState({ title, body, action }: { title: string; body: string; action?: ReactNode }) {
  return <div className="state"><Inbox size={22} aria-hidden="true" /><b>{title}</b><p>{body}</p>{action}</div>;
}
export function ErrorState({ error, retry }: { error: Error; retry?: () => void }) {
  return <div className="state state-bad" role="alert"><AlertTriangle size={22} aria-hidden="true" /><b>That did not load.</b><p>{error.message}</p>{retry && <Button onClick={retry}>Try again</Button>}</div>;
}

/* Dialog: native <dialog> for focus trapping and Escape for free. */
export function Dialog({ open, onClose, title, children, footer }: { open: boolean; onClose: () => void; title: string; children: ReactNode; footer?: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => { const d = ref.current; if (!d) return; if (open && !d.open) d.showModal(); if (!open && d.open) d.close(); }, [open]);
  return (
    <dialog ref={ref} className="dialog" onClose={onClose} onClick={e => { if (e.target === ref.current) onClose(); }}>
      <div className="dialog-in"><h2>{title}</h2><div>{children}</div>{footer && <div className="dialog-foot">{footer}</div>}</div>
    </dialog>
  );
}

/* Toasts */
type Toast = { id: number; text: string; tone: 'good' | 'bad' | 'neutral' };
const ToastCtx = createContext<(t: string, tone?: Toast['tone']) => void>(() => {});
export const useToast = () => useContext(ToastCtx);
export function ToastProvider({ children }: { children: ReactNode }) {
  const [list, setList] = useState<Toast[]>([]);
  const push = useCallback((text: string, tone: Toast['tone'] = 'neutral') => {
    const id = Date.now() + Math.random(); setList(l => [...l, { id, text, tone }]);
    setTimeout(() => setList(l => l.filter(t => t.id !== id)), 4200);
  }, []);
  return <ToastCtx.Provider value={push}>{children}<div className="toasts" role="status" aria-live="polite">{list.map(t => <div key={t.id} className={`toast toast-${t.tone}`}>{t.text}</div>)}</div></ToastCtx.Provider>;
}

export function Tabs<T extends string>({ value, onChange, items }: { value: T; onChange: (v: T) => void; items: { id: T; label: string }[] }) {
  return <div className="tabs" role="tablist">{items.map(i => <button key={i.id} role="tab" aria-selected={value === i.id} className={value === i.id ? 'on' : ''} onClick={() => onChange(i.id)}>{i.label}</button>)}</div>;
}
