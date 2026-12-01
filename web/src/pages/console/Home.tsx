import { Link } from 'react-router-dom';
import { AlertTriangle, ArrowRight, Check } from 'lucide-react';
import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Avatar, MiniField, Section, StatTile } from '../../components/ui/extra';
import { ErrorState, Pill, Skeleton } from '../../components/ui';
import { fmtNum, inFuture, timeAgo } from '../../lib/format';
import { statusTone, statusWord } from './Rollouts';

const greet = () => { const h = new Date().getHours(); return h < 12 ? 'Good morning' : h < 18 ? 'Good afternoon' : 'Good evening'; };

export default function HomePage() {
  const { base, env } = useConsole();
  const ov = useAsync(() => api.getOverview(env), [env]);
  const ro = useAsync(() => api.listRollouts(env), [env]);
  const inc = useAsync(() => api.listIncidents(env), [env]);
  const au = useAsync(() => api.listAudit(), []);
  if (ov.error) return <ErrorState error={ov.error} retry={ov.reload} />;
  const o = ov.data;
  const active = (ro.data ?? []).filter(r => ['shadow', 'canary', 'paused'].includes(r.status));
  const open = (inc.data ?? []).filter(i => i.status === 'open');
  const first = o?.user.name.split(' ')[0] ?? '';
  return (
    <>
      <PageHead title={`${greet()}${first ? `, ${first}` : ''}`} sub="Here is what is rolling out and what needs a look." />
      {open.map(i => (
        <Link key={i.id} to={`${base}/insights/${i.id}`} className="alert alert-warn">
          <AlertTriangle size={18} aria-hidden="true" /><div><b>{i.title}</b><span>Tollgate thinks <b>{i.suspects[0]?.label}</b> is the most likely cause ({Math.round((i.suspects[0]?.score ?? 0) * 100)}%).</span></div><span className="alert-go">See why <ArrowRight size={15} /></span>
        </Link>
      ))}
      <div className="stats">
        {o ? <>
          <StatTile label="Decisions, last 24 h" value={fmtNum(o.decisions24h)} series={o.decisionsSeries} delta="+6.2%" good hint="vs yesterday" />
          <StatTile label="Blocked share" value={`${((o.blocked24h / o.decisions24h) * 100).toFixed(1)}%`} series={o.blockedSeries} tone="live" delta="+1.4 pt" hint="vs yesterday" />
          <StatTile label="Waiting for a person" value={o.heldForApproval} delta={o.heldForApproval ? 'needs approval' : undefined} good={false} hint={o.heldForApproval ? undefined : 'nothing waiting'} />
          <StatTile label="Agents connected" value={`${o.agentsConnected} of ${o.agentsTotal}`} hint="1 offline for 3 h" />
        </> : [0, 1, 2, 3].map(i => <div key={i} className="stat"><Skeleton h={14} w={90} /><Skeleton h={30} w={120} /></div>)}
      </div>
      <div className="grid-home">
        <Section title="Rolling out now" aside={<Link className="link-s" to={`${base}/rollouts`}>All rollouts</Link>} pad={false}>
          {!ro.data ? <div className="sec-b"><Skeleton h={60} /></div> : active.length === 0 ? <div className="sec-b muted">Nothing is rolling out. Start one from a rule.</div> :
            <ul className="rows">{active.map(r => {
              const pct = r.steps[r.stepIndex] === 'shadow' ? 0 : (r.steps[r.stepIndex] as number);
              return (
                <li key={r.id}><Link to={`${base}/rollouts/${r.id}`} className="roll">
                  <div className="roll-t"><b>{r.title}</b><span className="muted mono">{r.policyKey} · v{r.fromVersion} to v{r.toVersion}</span></div>
                  <MiniField percent={pct} shadow={r.status === 'shadow'} />
                  <div className="roll-s"><Pill tone={statusTone[r.status]} dot>{statusWord(r)}</Pill>{r.nextStepEta && <small className="muted">next step {inFuture(r.nextStepEta)}</small>}</div>
                </Link></li>
              );
            })}</ul>}
        </Section>
        <Section title="Recent activity" aside={<Link className="link-s" to={`${base}/audit`}>Audit log</Link>} pad={false}>
          <ul className="feed">{(au.data ?? []).slice(0, 5).map(a => (
            <li key={a.id}><Avatar name={a.actor} size={26} /><div><span><b>{a.actor}</b> {a.action}</span><small className="muted mono">{a.target}</small></div><time className="muted">{timeAgo(a.ts)}</time></li>
          ))}</ul>
        </Section>
      </div>
      <Section title="Getting started" aside={<span className="muted">3 of 4 done</span>}>
        <ol className="todo">
          {[['Connect your first agent', true], ['Write a rule', true], ['Run it quietly on real traffic', true], ['Roll it out to everyone', false]].map(([t, d]) => <li key={t as string} className={d ? 'done' : ''}><span>{d ? <Check size={13} /> : ''}</span>{t as string}</li>)}
        </ol>
      </Section>
    </>
  );
}
