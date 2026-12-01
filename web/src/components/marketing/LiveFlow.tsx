import { useEffect, useRef, useState } from 'react';

const reduce = typeof window !== 'undefined' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
const CALLS = [
  { call: 'Edit src/app.ts', out: 0, why: 'Matches no rule. Allowed.' },
  { call: 'Refund 9,200', out: 1, why: 'Over the limit. Waiting for a person.' },
  { call: 'Open evil.example', out: 2, why: 'Not on the allowed list. Blocked.' },
  { call: 'Read README.md', out: 0, why: 'Matches no rule. Allowed.' },
];
const OUTS = [
  { k: 'allow', t: 'Allowed', s: 'Edit src/app.ts runs' },
  { k: 'hold', t: 'Held', s: 'Refund of 9,200 waits for a person' },
  { k: 'block', t: 'Blocked', s: 'Open evil.example never runs' },
];

/** Agent -> gateway -> outcome. A call travels through and lights up where it lands. */
export function LiveFlow() {
  const [i, setI] = useState(0);
  const [ph, setPh] = useState(reduce ? 3 : 0); // 0 to gateway, 1 checking, 2 to outcome, 3 landed
  const [log, setLog] = useState<number[]>([]);
  const ref = useRef<HTMLDivElement>(null);
  const [on, setOn] = useState(true);
  useEffect(() => {
    const io = new IntersectionObserver(e => setOn(e[0]!.isIntersecting), { threshold: 0.2 });
    if (ref.current) io.observe(ref.current); return () => io.disconnect();
  }, []);
  useEffect(() => {
    if (reduce || !on) return;
    const ms = [800, 700, 800, 1500][ph]!;
    const t = window.setTimeout(() => {
      if (ph === 3) { setLog(l => [i, ...l].slice(0, 3)); setI(x => (x + 1) % CALLS.length); setPh(0); }
      else setPh(p => p + 1);
    }, ms);
    return () => window.clearTimeout(t);
  }, [ph, i, on]);
  const c = CALLS[i]!;
  return (
    <div className="lf" ref={ref}>
      <div className="flow">
        <div className="flow-node"><b>Your agent</b><span>Copilot, your own</span>
          <em className={`lf-chip ${ph === 0 ? 'go' : ph === 3 || ph === 2 || ph === 1 ? 'gone' : ''}`} key={`c${i}`}>{c.call}</em></div>
        <div className={`flow-wire ${ph === 0 ? 'act' : ''}`} aria-hidden="true"><i /></div>
        <div className={`flow-node flow-key ${ph === 1 ? 'think' : ''}`}><b>Tollgate gateway</b><span>{ph === 1 ? 'Checking your rules...' : 'Checks every call against your rules'}</span></div>
        <div className={`flow-wire ${ph === 2 ? 'act' : ''}`} aria-hidden="true"><i /></div>
        <div className="flow-out">
          {OUTS.map((o, k) => <div key={o.k} className={`out out-${o.k} ${ph >= 2 && c.out === k ? 'lit' : ''} ${ph >= 2 && c.out !== k ? 'dim' : ''}`}><b>{o.t}</b><span>{o.s}</span></div>)}
        </div>
      </div>
      <div className="lf-log" aria-live="off">
        <span className="lf-now"><i />{ph >= 2 ? c.why : `${c.call} arrives...`}</span>
        <ul>{log.map((n, k) => <li key={`${n}-${k}`} className={`t-${OUTS[CALLS[n]!.out]!.k}`}><span>{CALLS[n]!.call}</span><b>{OUTS[CALLS[n]!.out]!.t}</b></li>)}</ul>
      </div>
    </div>
  );
}
