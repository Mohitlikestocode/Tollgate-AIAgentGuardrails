import type { GateResult } from '../../lib/types';
const U = (u: string) => (u === 'pt' ? ' pt' : u === 'ms' ? ' ms' : u);
/** One check. The bar is scaled so the allowed limit always sits at the tick mark. */
export function GateRow({ g }: { g: GateResult }) {
  const waiting = g.value === null;
  const ratio = waiting ? 0 : (g.value as number) / g.limit;
  const tone = g.status === 'fail' ? 'bad' : waiting ? 'wait' : ratio > 0.8 ? 'warn' : 'good';
  return (
    <div className="gate">
      <div className="gate-row"><span>{g.label}</span><span className={`mono gate-v gate-${tone}`}>{waiting ? 'waiting for data' : `${g.value}${U(g.unit)}`}</span></div>
      <div className="gate-bar" role="meter" aria-valuemin={0} aria-valuemax={g.limit} aria-valuenow={g.value ?? 0} aria-label={g.label}>
        <i className={`gb-${tone}`} style={{ width: `${Math.min(100, ratio * 75)}%` }} /><b className="gate-tick" />
      </div>
      <small><span>Allowed up to {g.limit}{U(g.unit)}</span>{!waiting && <span className="muted">{Math.round(ratio * 100)}% of the limit</span>}</small>
    </div>
  );
}
