import { useEffect, useRef, useState } from 'react';
import { Eyebrow, Headline } from './Headline';

const reduce = typeof window !== 'undefined' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

type N = { id: string; x: number; y: number; w?: number; t: string; s: string; lang?: string };
const W = 160, H = 64;
const NODES: N[] = [
  { id: 'console', x: 20, y: 30, t: 'Console and tg', s: 'You edit a rule', lang: 'TS' },
  { id: 'api', x: 250, y: 30, t: 'policy-api', s: 'Rules, rollouts, audit', lang: 'C#' },
  { id: 'comp', x: 480, y: 30, t: 'compiler', s: 'Checks and signs', lang: 'Go' },
  { id: 'agent', x: 710, y: 30, t: 'Your agent', s: 'Claude, Copilot, own', lang: '' },
  { id: 'pg', x: 250, y: 170, t: 'PostgreSQL', s: 'Saved state', lang: '' },
  { id: 'relay', x: 480, y: 170, t: 'relay', s: 'Delivers rules', lang: 'Go' },
  { id: 'gw', x: 710, y: 170, t: 'gateway', s: 'The checkpoint', lang: 'Go' },
  { id: 'tool', x: 920, y: 170, t: 'Real tool', s: 'Email, refunds', lang: '' },
  { id: 'ctrl', x: 250, y: 310, t: 'controller', s: 'Moves or undoes', lang: 'C#' },
  { id: 'judge', x: 480, y: 310, t: 'canary-judge', s: 'Is the new rule worse?', lang: 'Go' },
];
const byId = Object.fromEntries(NODES.map(n => [n.id, n]));
const cx = (n: N) => n.x + W / 2, cy = (n: N) => n.y + H / 2;
/** Straight line between two boxes, trimmed to their borders. */
function edge(a: string, b: string) {
  const A = byId[a]!, B = byId[b]!;
  const dx = cx(B) - cx(A), dy = cy(B) - cy(A);
  const k = (n: N, sx: number, sy: number) => { const tx = sx === 0 ? Infinity : (W / 2) / Math.abs(sx), ty = sy === 0 ? Infinity : (H / 2) / Math.abs(sy); const t = Math.min(tx, ty); return [cx(n) + sx * t + (sx === 0 ? 0 : 0), cy(n) + sy * t]; };
  const [x1, y1] = k(A, dx, dy), [x2, y2] = k(B, -dx, -dy);
  const off = 6, len = Math.hypot(x2 - x1, y2 - y1) || 1, ux = (x2 - x1) / len, uy = (y2 - y1) / len;
  return `M${x1 + ux * 4},${y1 + uy * 4} L${x2 - ux * off},${y2 - uy * off}`;
}
type Step = { tag: string; nodes: string[]; edges: [string, string][]; p: string };
const STEPS: Step[] = [
  { tag: 'A rule change goes out', nodes: ['console', 'api', 'comp', 'pg', 'relay', 'gw'], edges: [['console', 'api'], ['api', 'comp'], ['api', 'pg'], ['pg', 'relay'], ['relay', 'gw']],
    p: 'You edit a rule. policy-api asks the compiler to check and sign it, saves it, and the relay pushes it to every gateway. The gateway checks the signature before it uses the rule.' },
  { tag: 'One tool call', nodes: ['agent', 'gw', 'tool'], edges: [['agent', 'gw'], ['gw', 'tool']],
    p: 'The agent asks the gateway, not the tool. If the rules allow it, the gateway calls the tool, checks the answer too, and hands back a reply with personal data removed.' },
  { tag: 'Results come back', nodes: ['gw', 'relay', 'ctrl', 'judge'], edges: [['gw', 'relay'], ['relay', 'ctrl'], ['ctrl', 'judge']],
    p: 'The gateway reports what it decided, never the contents of the call. The controller asks the canary-judge if the new rule is worse, then moves the rollout on, waits, or undoes it.' },
];

export function ArchitectureSection() {
  const [i, setI] = useState(0);
  const [auto, setAuto] = useState(!reduce);
  const [on, setOn] = useState(true);
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const io = new IntersectionObserver(e => setOn(e[0]!.isIntersecting), { threshold: 0.25 });
    if (ref.current) io.observe(ref.current); return () => io.disconnect();
  }, []);
  useEffect(() => {
    if (!auto || !on) return;
    const t = window.setTimeout(() => setI(x => (x + 1) % STEPS.length), 5200);
    return () => window.clearTimeout(t);
  }, [i, auto, on]);
  const s = STEPS[i]!;
  return (
    <section className="m-sec" id="architecture" ref={ref}>
      <Eyebrow>How it is built</Eyebrow>
      <Headline a="Seven small services." b="One clear path through them." />
      <p className="lede">A C# control plane decides. Go services deliver rules and do the checking. Python handles the two learning parts. Pick a step to see what moves.</p>

      <div className="arch">
        <div className="arch-tabs" role="tablist" aria-label="Architecture steps">
          {STEPS.map((x, k) => (
            <button key={x.tag} role="tab" aria-selected={i === k} className={i === k ? 'on' : ''} onClick={() => { setI(k); setAuto(false); }}>
              <span className="mono">{String(k + 1).padStart(2, '0')}</span>{x.tag}
            </button>
          ))}
        </div>
        <svg className="arch-svg" viewBox="0 0 1100 400" role="img" aria-label={`Diagram: ${s.tag}. ${s.p}`}>
          <defs><marker id="ah" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="currentColor" /></marker></defs>
          {[...new Map(STEPS.flatMap(st => st.edges).map(([a, b]) => [[a, b].sort().join('-'), [a, b]] as const)).values()].map(([a, b], k) => <path key={`b${k}`} d={edge(a!, b!)} className="arch-e base" />)}
          {s.edges.map(([a, b], k) => <path key={`${i}-${k}`} d={edge(a, b)} className="arch-e hot" markerEnd="url(#ah)" style={{ animationDelay: `${k * 0.35}s` }} />)}
          {NODES.map(n => {
            const hot = s.nodes.includes(n.id);
            return (
              <g key={n.id} className={`arch-n ${hot ? 'hot' : ''}`} transform={`translate(${n.x},${n.y})`}>
                <rect width={W} height={H} rx={12} />
                <text x={14} y={27} className="t">{n.t}</text>
                <text x={14} y={48} className="s">{n.s}</text>
                {n.lang && <text x={W - 12} y={20} className="l" textAnchor="end">{n.lang}</text>}
              </g>
            );
          })}
        </svg>
        <p className="arch-cap" key={i}>{s.p}</p>
      </div>

      <div className="arch-pieces">
        {[['C#', '.NET 10', 'policy-api', 'The brain: rules, rollouts, audit log, sign-in'], ['Go', '', 'compiler, relay, gateway, canary-judge', 'Check, sign, deliver, enforce and judge'], ['Python', '', 'classifier, ranker', 'Spot injected instructions. Rank which change caused a spike'], ['TypeScript', 'React', 'console', 'The web screens you are looking at']].map(([l, v, n, d]) => (
          <div key={l as string}><b className="mono">{l}{v ? ` · ${v}` : ''}</b><span>{n}</span><p>{d}</p></div>
        ))}
      </div>
      <p className="widget-note arch-foot">The gateway keeps a copy of the rules on disk, so checks carry on if the control plane is down. The classifier is trained on made-up data and the ranker on simulated incidents, so treat both as demos until real data exists.</p>
    </section>
  );
}
