import { Link } from 'react-router-dom';
import { ArrowRight } from 'lucide-react';
import { Laser } from '../../components/marketing/Laser';
import { Headline, Eyebrow } from '../../components/marketing/Headline';
import { ArchitectureSection } from '../../components/marketing/ArchitectureSection';
import { CheapSection } from '../../components/marketing/CheapSection';
import { LiveFlow } from '../../components/marketing/LiveFlow';
import { PlayableRollout } from '../../components/marketing/PlayableRollout';
import { EarlyAccess } from '../../components/marketing/EarlyAccess';
import { RuleRow } from '../../components/tollgate/RuleRow';
import { SuspectList } from '../../components/tollgate/SuspectList';
import { Sparkline } from '../../components/tollgate/Sparkline';
import { StarBorder, ClickSpark, SpotlightCard, ScrollReveal, CountUp, GradientText } from '../../components/reactbits';
import { config } from '../../config';
import { useState } from 'react';

const ACCENT = '#8FA0FF';

function StarButton({ big }: { big?: boolean }) {
  return (
    <ClickSpark color={ACCENT} style={{ width: 'auto', height: 'auto', display: 'inline-block' }}>
      <StarBorder as="a" href={config.githubUrl} theme="dark" color={ACCENT} radius={999} duration={3.5} thickness={1.5} glow={0.7}
        style={{ height: big ? 56 : 50, padding: '0 26px', fontSize: 16, fontWeight: 600 }}>
        <svg width="18" height="18" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M12 2l2.9 6.6 7.1.6-5.4 4.7 1.6 7-6.2-3.7-6.2 3.7 1.6-7L2 9.2l7.1-.6z" /></svg>
        Star on GitHub
      </StarBorder>
    </ClickSpark>
  );
}

const STEPS = [
  { tag: '01 TEST QUIETLY', h: 'See what a change would do first.', p: 'The new rule runs next to the old one on real traffic. Nothing is blocked yet. You get a list of every case where the two rules disagree.', viz: 'ring' },
  { tag: '02 ROLL OUT SLOWLY', h: 'Start with 1% of agents, then 5, 25, 100.', p: 'Each step only moves forward when the checks pass: wrongly blocked requests, new blocks, slowdown and errors.', viz: 'steps' },
  { tag: '03 UNDO AUTOMATICALLY', h: 'A failed check puts the old rule back.', p: 'The previous version goes back to every agent on its own. Nobody has to be paged at 3am to do it.', viz: 'fail' }
];
const PAINS = [
  { h: 'Reviews read the file, not the behaviour.', p: 'A rule can look fine in a pull request and still block half your customers.', v: ['Looks good to me', 'Approved', 'Merged'] },
  { h: 'One edit reaches every agent at once.', p: 'There is no "try it on a few" for most guardrails. It is all or nothing.', v: ['agent 1 ✓', 'agent 2 ✓', 'agent 3 ✓', '… 9,997 more'] },
  { h: 'You find out from a customer.', p: 'By the time someone files a ticket, the damage is hours old.', v: ['Tue 09:40  rule changed', 'Tue 14:12  first complaint', 'Wed 10:05  ticket escalated'] }
];
const FAQ = [
  ['Do I have to change my agents?', 'No. Point your agent\'s MCP server URL at the Tollgate gateway and nothing else changes. SDKs are optional.'],
  ['What does "test quietly" mean?', 'The new rule runs on real traffic next to the old one, but only the old rule can block anything. You see where they disagree.'],
  ['What happens if Tollgate itself is down?', 'Each rule says what to do: fail closed (block if the check cannot run) or fail open (let it through). You choose per rule.'],
  ['Does it work without the cloud?', 'Yes. Small setup is one docker compose command with only Postgres. The big setup uses Kubernetes, Kafka and ClickHouse.'],
  ['Is it really free?', 'The code is Apache 2.0. A hosted version is planned. Join the early access list to hear when it opens.']
];

function Viz({ t }: { t: string }) {
  if (t === 'ring') return <div className="viz"><div className="viz-ring" /></div>;
  if (t === 'steps') return <div className="viz"><div className="viz-steps"><span className="on">1%</span><span className="on">5%</span><span className="on">25%</span><span>100%</span></div></div>;
  return <div className="viz viz-fail"><span>Check failed: wrongly blocked 2.1%, limit 1.5%</span><span>Putting the old rule back on every agent</span></div>;
}

export default function Landing() {
  const [open, setOpen] = useState(0);
  return (
    <>
      {/* HERO: beam starts at the top edge and lands on the card */}
      <section className="hero" id="top">
        <div className="hero-laser" aria-hidden="true"><Laser surfaceId="hero-card" hostId="top" /></div>
        <div className="hero-copy">
          <Eyebrow>For teams that run AI agents</Eyebrow>
          <Headline as="h1" size="xl" a="Change your AI agent rules" b="without breaking anything." />
          <p>Tollgate tests every rule change quietly first, rolls it out to a few agents at a time, and undoes it by itself if something goes wrong.</p>
          <div className="cta-row"><StarButton /><span className="cmd mono">docker compose up</span></div>
        </div>
        <div className="hero-stage"><PlayableRollout id="hero-card" /></div>
      </section>

      <div className="m-wrap">
        {/* WORKS WITH */}
        <section className="strip" aria-label="Works with">
          <span className="eyebrow-mono">Works with</span>
          <ul>{['MCP servers', 'Microsoft Agent Framework', 'OpenFeature', 'Cedar permissions', 'OpenTelemetry', 'Kubernetes', 'Azure'].map(x => <li key={x}>{x}</li>)}</ul>
        </section>

        {/* PROBLEM */}
        <section className="m-sec" id="problem">
          <Eyebrow>The problem</Eyebrow>
          <Headline a="A rule change is a risky deploy." b="Nobody treats it like one." />
          <div className="grid3">
            {PAINS.map(p => (
              <div key={p.h} className="pain"><ul className="pain-v">{p.v.map(x => <li key={x}>{x}</li>)}</ul><h3>{p.h}</h3><p>{p.p}</p></div>
            ))}
          </div>
        </section>

        {/* HOW */}
        <section className="m-sec" id="how">
          <Eyebrow>How it works</Eyebrow>
          <Headline a="Three steps between an edit" b="and your agents." />
          <div className="grid3">
            {STEPS.map(s => (
              <SpotlightCard key={s.tag} theme="light" spotlightColor="#3847ff" intensity={0.12} spotlightSize={280} style={{ padding: 28, borderRadius: 16, display: 'flex', flexDirection: 'column', gap: 14 }}>
                <Viz t={s.viz} /><span className="step-tag">{s.tag}</span><h3 className="step-h">{s.h}</h3><p className="step-p">{s.p}</p>
              </SpotlightCard>
            ))}
          </div>
        </section>

        {/* MANIFESTO */}
        <section className="manifesto" aria-label="Why">
          <ScrollReveal baseOpacity={0.3} enableBlur baseRotation={2} blurStrength={4} textClassName="manifesto-text">
            A guardrail is code. Code gets tried on a few users before everyone. Your agent rules should get the same care, with the same safety net.
          </ScrollReveal>
        </section>

        {/* RULES */}
        <section className="m-sec split" id="rules">
          <div className="split-l">
            <Eyebrow>Rules</Eyebrow>
            <Headline a="Decide what each tool" b="is allowed to do." />
            <p className="lede">Allow it, hold it for a person, or block it. Anything you do not list follows your default. Every change goes through the same quiet test and slow rollout.</p>
            <Link className="flink dark" to="/demo/policies">See rules in the demo <ArrowRight size={16} aria-hidden="true" /></Link>
          </div>
          <div className="widget">
            <div className="widget-h"><b>support-agents</b><span className="mono">3 rules · 1 held</span></div>
            <RuleRow pattern="crm.refund(amount > 5000)" note="A person approves large refunds" fires={312} initial="hold" />
            <RuleRow pattern="http.request(unapproved hosts)" note="Only approved websites" fires={5310} initial="block" />
            <RuleRow pattern="chat.reply" note="Phone numbers are hidden" fires={18420} initial="allow" />
            <RuleRow pattern="db.delete(*)" note="Destructive tools need approval" fires={4} initial="hold" />
          </div>
        </section>

        {/* WHERE IT SITS */}
        <section className="m-sec" id="where">
          <Eyebrow>Where it sits</Eyebrow>
          <Headline a="It runs before the call does." b="Your agent never knows." />
          <LiveFlow />
          <p className="flow-note">Speaks MCP. Point the agent's server URL at the gateway and nothing else changes.</p>
        </section>

        <ArchitectureSection />

        <CheapSection />

        {/* INSIGHTS */}
        <section className="m-sec split" id="insights">
          <div className="split-l">
            <Eyebrow>Change Insights</Eyebrow>
            <Headline a="When something still goes wrong," b="it names the change." />
            <p className="lede">Blocked requests jumped on Tuesday. Six rules changed that week. Tollgate ranks them by how likely each one is the cause, then shows you the requests that changed.</p>
          </div>
          <div className="widget">
            <div className="widget-h"><b>Blocked requests, support agents</b><span className="mono">last 24 h</span></div>
            <div className="widget-pad"><Sparkline label="Blocked requests doubled after a rule changed" data={[4.1, 4.0, 4.2, 4.1, 3.9, 4.2, 4.3, 4.1, 4.2, 7.9, 8.4, 8.1, 8.6, 8.2, 8.5, 8.3]} marker={9} /></div>
            <SuspectList suspects={[
              { changeId: '1', policyKey: 'hide-phone-numbers', label: 'Hide customer phone numbers', score: 0.86, reason: 'Blocked 3x more replies right after the change.', changedAt: new Date(Date.now() - 30 * 3600e3).toISOString() },
              { changeId: '2', policyKey: 'allowed-websites', label: 'Approved websites only', score: 0.31, reason: 'Two internal sites newly blocked.', changedAt: new Date(Date.now() - 40 * 3600e3).toISOString() },
              { changeId: '3', policyKey: 'prompt-attack-filter', label: 'Prompt attack filter', score: 0.09, reason: 'No change for these agents.', changedAt: new Date(Date.now() - 70 * 3600e3).toISOString() }
            ]} />
            <p className="widget-note">Example data. Scores come from a model trained on your own change history.</p>
          </div>
        </section>

        {/* RUN IT */}
        <section className="m-sec" id="run">
          <Eyebrow>Run it</Eyebrow>
          <Headline a="Start on a laptop." b="Grow into Kubernetes." />
          <div className="grid2">
            <div className="mode"><span className="step-tag">SMALL SETUP</span><h3>One command.</h3><p>Only Postgres is needed. Good for trying it on a real agent, or for a small team.</p><div className="code mono">docker compose up</div></div>
            <div className="mode"><span className="step-tag">BIG SETUP</span><h3>Kubernetes when traffic grows.</h3><p>Kafka for events, ClickHouse for decisions, and a streaming relay designed to hold 100,000 open agent connections. Benchmarks will be published in the repo.</p><div className="code mono">helm install tollgate ./deploy/helm</div></div>
          </div>
          <dl className="numbers">
            <div><dt>groups of agents to roll out across</dt><dd><CountUp to={10000} separator="," duration={1.6} /></dd></div>
            <div><dt>rollout steps, each with checks</dt><dd><CountUp to={5} duration={1.2} /></dd></div>
            <div><dt>open connections the relay is designed for</dt><dd><CountUp to={100000} separator="," duration={1.8} /></dd></div>
          </dl>
        </section>

        {/* CONSOLE */}
        <section className="m-sec" id="console">
          <Eyebrow>Console</Eyebrow>
          <Headline a="See every rollout." b="Step in when you want to." />
          <div className="console-peek">
            <div className="cp-h"><b>Rollouts</b><span>3 active · 1 finished today</span></div>
            {[['Don\'t share customer phone numbers', 'Live on 25%', 'live', 25], ['Only approved websites for billing', 'Testing quietly', 'wait', 0], ['Refunds above 5,000 need a person', 'Done', 'good', 100]].map(([t, s, k, p]) => (
              <div className="cp-row" key={t as string}><div><b>{t}</b><span>{s}</span></div><div className="cp-bar"><i className={`k-${k}`} style={{ width: `${Math.max(3, p as number)}%` }} /></div></div>
            ))}
          </div>
          <div className="center"><Link className="flink dark" to="/demo">Open the live demo <ArrowRight size={16} aria-hidden="true" /></Link></div>
        </section>

        {/* OPEN SOURCE */}
        <section className="m-sec os" id="open-source">
          <div>
            <Eyebrow>Open source</Eyebrow>
            <Headline a="Built to be read." b="Apache 2.0, no strings." />
            <p className="lede"><GradientText colors={['#3847ff', '#8FA0FF', '#E8400C']} animationSpeed={9}>Every design choice is written down.</GradientText> Short decision records, reproducible benchmarks and a docs site that fits in your head.</p>
          </div>
          <ul className="checks">
            <li>Decision records for every big choice</li><li>Benchmarks you can rerun with one command</li><li>Works offline with a single docker compose file</li><li>Signed rule bundles, audit log for every change</li>
          </ul>
        </section>

        {/* FAQ */}
        <section className="m-sec" id="faq">
          <Eyebrow>Questions</Eyebrow>
          <Headline a="Before you try it." />
          <div className="faq">
            <div className="faq-count mono">{String(open + 1).padStart(2, '0')} / {String(FAQ.length).padStart(2, '0')}</div>
            {FAQ.map(([q, a], i) => (
              <div key={q} className={`faq-i ${open === i ? 'on' : ''}`}>
                <button aria-expanded={open === i} onClick={() => setOpen(i)}><span className="mono">{String(i + 1).padStart(2, '0')}</span>{q}</button>
                <div className="faq-a" hidden={open !== i}><p>{a}</p></div>
              </div>
            ))}
          </div>
        </section>

        <EarlyAccess />
      </div>
    </>
  );
}
