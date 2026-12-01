import { useCallback, useEffect, useRef, useState } from 'react';
import { CohortField, FieldLegend } from '../tollgate/CohortField';

const PCTS = [0, 1, 5, 25, 100];
const LABELS = ['Quiet test', '1%', '5%', '25%', '100%'];
const reduce = typeof window !== 'undefined' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

/** Smoothly count a number toward its target. */
function useTween(target: number, ms = 800) {
  const [v, setV] = useState(target);
  const from = useRef(target);
  useEffect(() => {
    if (reduce) { setV(target); return; }
    const start = performance.now(), a = from.current;
    let raf = 0;
    const step = (t: number) => {
      const k = Math.min(1, (t - start) / ms), e = 1 - Math.pow(1 - k, 3);
      const n = a + (target - a) * e; from.current = n; setV(n);
      if (k < 1) raf = requestAnimationFrame(step);
    };
    raf = requestAnimationFrame(step);
    return () => cancelAnimationFrame(raf);
  }, [target, ms]);
  return v;
}
/** A value that drifts a little so the card feels live. */
function useDrift(base: number, amp: number, on: boolean) {
  const [v, setV] = useState(base);
  useEffect(() => { setV(base); }, [base]);
  useEffect(() => {
    if (!on || reduce) return;
    const t = window.setInterval(() => setV(base + (Math.random() - 0.5) * amp), 1100);
    return () => window.clearInterval(t);
  }, [base, amp, on]);
  return v;
}

/** The hero card. It plays a rollout on a loop. "Break it" fails a check so visitors see the automatic undo. */
export function PlayableRollout({ id }: { id: string }) {
  const [stage, setStage] = useState(reduce ? 3 : 0);
  const [phase, setPhase] = useState<'run' | 'failing' | 'rolled'>('run');
  const [checked, setChecked] = useState(48213);
  const [onScreen, setOnScreen] = useState(true);
  const timer = useRef<number>();
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const io = new IntersectionObserver(e => setOnScreen(e[0]!.isIntersecting), { threshold: 0.2 });
    if (ref.current) io.observe(ref.current); return () => io.disconnect();
  }, []);
  useEffect(() => {
    if (phase !== 'run' || reduce || !onScreen) return;
    timer.current = window.setTimeout(() => setStage(s => (s < 4 ? s + 1 : 0)), stage === 4 ? 3400 : 2100);
    return () => window.clearTimeout(timer.current);
  }, [stage, phase, onScreen]);
  useEffect(() => {
    if (phase !== 'rolled' || reduce) return;
    const t = window.setTimeout(() => { setPhase('run'); setStage(0); }, 4200);
    return () => window.clearTimeout(t);
  }, [phase]);
  useEffect(() => {
    if (!onScreen || reduce) return;
    const t = window.setInterval(() => setChecked(c => c + 20 + Math.floor(Math.random() * 40)), 900);
    return () => window.clearInterval(t);
  }, [onScreen]);

  const failedAt = phase !== 'run';
  const pct = failedAt ? 0 : PCTS[stage]!;
  const shown = useTween(pct, 900);
  const live = phase === 'run' && stage > 0;
  const hidden = live || (phase === 'failing');           // number is hidden while the new rule is on
  const wrongly = useDrift(failedAt ? 2.1 : 0.7, failedAt ? 0 : 0.2, onScreen);
  const extra = useDrift(0.4, 0.14, onScreen && !failedAt);
  const slow = useDrift(3.1, 0.7, onScreen && !failedAt);
  const checkedShown = useTween(checked, 500);

  const fail = () => { if (phase !== 'run') return; window.clearTimeout(timer.current); setPhase('failing'); window.setTimeout(() => setPhase('rolled'), 1500); };
  const replay = () => { window.clearTimeout(timer.current); setPhase('run'); setStage(0); };

  const line = phase === 'failing' ? { t: 'bad', m: 'Check failed. Wrongly blocked 2.1%, limit 1.5%.' }
    : phase === 'rolled' ? { t: 'good', m: 'Old rule is back on every agent. Nobody was paged.' }
    : stage === 0 ? { t: '', m: 'Testing quietly. Nothing is blocked yet.' }
    : stage === 4 ? { t: 'good', m: 'Every check passed. Live on all agents.' }
    : { t: '', m: `Checks passed. Live on ${PCTS[stage]}% of agents.` };

  return (
    <div className="lr" id={id} ref={ref}>
      <header className="lr-top">
        <div className="lr-id">
          <span className={`lr-badge ${failedAt ? 'bad' : stage === 0 ? 'wait' : ''}`}><i />{failedAt ? (phase === 'failing' ? 'Failing' : 'Rolled back') : stage === 0 ? 'Testing quietly' : stage === 4 ? 'Complete' : 'Live rollout'}</span>
          <b>Hide phone numbers</b>
        </div>
        <div className="lr-big" aria-label={`${pct}% of agents`}><span>{Math.round(shown)}</span><small>%</small><em>of agents</em></div>
      </header>

      <div className="lr-rail" role="list">
        <div className="lr-rail-line"><i style={{ width: `${failedAt ? 0 : (stage / 4) * 100}%` }} /></div>
        {LABELS.map((l, i) => <div role="listitem" key={l} className={`lr-node ${!failedAt && i < stage ? 'done' : ''} ${!failedAt && i === stage ? 'now' : ''} ${phase === 'failing' && i === stage ? 'bad' : ''}`}><i />{l}</div>)}
      </div>

      <div className="lr-body">
        <div className="lr-left">
          <div className="lr-field" key={`${stage}-${phase}`}>
            <CohortField percent={pct} shadow={phase !== 'rolled' && stage < 4} bad={phase === 'failing'} height={180} label="Dots showing how many of your agents use the new rule" />
            {!reduce && <i className="lr-sweep" aria-hidden="true" />}
          </div>
          <FieldLegend />
        </div>

        <div className="lr-right">
          <div className={`lr-msg ${hidden ? 'on' : ''}`}>
            <span className="lr-msg-l">{hidden ? 'With the new rule' : failedAt ? 'Old rule is back' : 'Today'}</span>
            <p>Sure, you can reach Dana on <span className="lr-num"><span className="lr-num-real">+1 415 555 0142</span><span className="lr-num-mask" aria-hidden="true">••• ••• ••••</span></span></p>
            <small>{hidden ? 'Phone number hidden before it leaves.' : 'Phone number shown to the customer.'}</small>
          </div>
          <div className="lr-checks">
            <Meter label="Wrongly blocked" v={`${wrongly.toFixed(1)}%`} ratio={wrongly / 1.5} bad={failedAt} />
            <Meter label="Extra blocks" v={`+${Math.max(0, extra).toFixed(1)}%`} ratio={extra / 2} />
            <Meter label="Slowdown" v={`${Math.max(0, slow).toFixed(1)} ms`} ratio={slow / 5} />
          </div>
          <span className="lr-count mono">{Math.round(checkedShown).toLocaleString()} requests checked</span>
        </div>
      </div>

      <footer className="lr-foot">
        <span key={line.m} className={`lr-line ${line.t}`} aria-live="polite"><i />{line.m}</span>
        <div><button className="cbtn danger" onClick={fail} disabled={phase !== 'run'}>Break it</button><button className="cbtn" onClick={replay}>Replay</button></div>
      </footer>
    </div>
  );
}
function Meter({ label, v, ratio, bad }: { label: string; v: string; ratio: number; bad?: boolean }) {
  const r = Math.max(0, Math.min(1.3, ratio));
  const tone = bad || r > 1 ? 'bad' : r > 0.8 ? 'warn' : 'good';
  return (
    <div className="lr-meter"><div><span>{label}</span><b className={`mono t-${tone}`}>{v}</b></div>
      <div className="lr-bar"><i className={`t-${tone}`} style={{ width: `${Math.min(100, r * 75)}%` }} /><u /></div></div>
  );
}
