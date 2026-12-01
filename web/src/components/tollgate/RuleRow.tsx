import { useState } from 'react';
type Mode = 'allow' | 'hold' | 'block';
const L: Record<Mode, string> = { allow: 'Allow', hold: 'Hold', block: 'Block' };
/** The Allow / Hold / Block segmented control used on the landing page and the policy screen. */
export function RuleRow({ pattern, note, fires, initial }: { pattern: string; note: string; fires: number; initial: Mode }) {
  const [m, setM] = useState<Mode>(initial);
  return (
    <div className="rule">
      <div className="rule-t"><code>{pattern}</code><span>{note}</span></div>
      <div className="seg" role="radiogroup" aria-label={`Action for ${pattern}`}>{(['allow', 'hold', 'block'] as Mode[]).map(x => <button key={x} role="radio" aria-checked={m === x} className={`${m === x ? 'on on-' + x : ''}`} onClick={() => setM(x)}>{L[x]}</button>)}</div>
      <span className="mono rule-n">{fires}<small> fires</small></span>
    </div>
  );
}
