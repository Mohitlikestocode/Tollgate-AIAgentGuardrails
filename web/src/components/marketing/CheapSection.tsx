import { useEffect, useRef, useState } from 'react';
import { Eyebrow, Headline } from './Headline';

const reduce = typeof window !== 'undefined' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

/** Animated bars that fill when the block scrolls into view. Widths are an illustration of "who does the work", not measurements. */
function useInView<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  const [on, setOn] = useState(reduce);
  useEffect(() => {
    if (reduce || !ref.current) return;
    const io = new IntersectionObserver(e => { if (e[0]!.isIntersecting) { setOn(true); io.disconnect(); } }, { threshold: 0.3 });
    io.observe(ref.current); return () => io.disconnect();
  }, []);
  return [ref, on] as const;
}

const WAYS = [
  { n: '01', h: 'Checks run next to the agent', p: 'Each gateway or SDK keeps the rules in memory. A check never calls our server, so server cost follows how often you change a rule, not how many calls your agents make.' },
  { n: '02', h: 'Cheap checks go first', p: 'Permission and budget checks take microseconds. The small attack classifier runs on a plain CPU and only when a rule asks for it. No AI judge on every call.' },
  { n: '03', h: 'Changes are pushed, not polled', p: 'A few relay servers send a small update to many connected agents. Nobody asks "anything new?" every few seconds, so the same machine can serve far more agents.' },
  { n: '04', h: 'A small team needs only Postgres', p: 'Kafka and ClickHouse show up only when traffic needs them. The hosted demo is built to fit free tiers.' },
];

export function CheapSection() {
  const [ref, on] = useInView<HTMLDivElement>();
  return (
    <section className="m-sec" id="cheap">
      <Eyebrow>Cost</Eyebrow>
      <Headline a="Cheap to run," b="by design." />
      <p className="lede">Most of the work happens next to your agent, not on our servers. Here is why that keeps the bill small, and what we have measured so far.</p>

      <div className="cheap" ref={ref}>
        <div className="cheap-cmp">
          <div className="cheap-col">
            <span className="step-tag">A SERVER THAT CHECKS EVERY CALL</span>
            <div className="cheap-lines">
              <div><span>Agent calls</span><i className={on ? 'on' : ''} style={{ ['--w' as string]: '100%' }} /></div>
              <div><span>Server work</span><i className={`hot ${on ? 'on' : ''}`} style={{ ['--w' as string]: '100%' }} /></div>
            </div>
            <p>Every tool call waits for a trip to the server. More calls means more servers.</p>
          </div>
          <div className="cheap-col key">
            <span className="step-tag">TOLLGATE</span>
            <div className="cheap-lines">
              <div><span>Agent calls</span><i className={on ? 'on' : ''} style={{ ['--w' as string]: '100%' }} /></div>
              <div><span>Server work</span><i className={`ok ${on ? 'on' : ''}`} style={{ ['--w' as string]: '8%' }} /></div>
            </div>
            <p>Checks run locally. The server only works when a rule changes.</p>
          </div>
        </div>
        <p className="cheap-note">Illustration of where the work happens. The bar lengths are not measurements.</p>
      </div>

      <div className="grid2 cheap-ways">
        {WAYS.map(w => <div key={w.n} className="mode"><span className="step-tag">{w.n}</span><h3>{w.h}</h3><p>{w.p}</p></div>)}
      </div>

      <div className="cheap-proof">
        <div className="cheap-proof-h"><b>Measured so far</b><span className="mono">one machine, one run each, not a capacity promise</span></div>
        <dl className="numbers">
          <div><dt>SDK clients that all picked up a new rule in 226 ms or less, each checking the signature</dt><dd>10,000</dd></div>
          <div><dt>connections held open by one relay in a 25,000 attempt run (24,287 opened)</dt><dd>24,287</dd></div>
          <div><dt>updates lost in the 10,000 client run</dt><dd>0</dd></div>
        </dl>
        <p className="widget-note">Not measured yet: cost per million checks, and the cost of the CPU classifier compared with an AI judge on every call. Those benchmarks are on the list, and no figure will appear here before it is measured. Raw results are in the repo under bench/results.</p>
      </div>
    </section>
  );
}
