import { useEffect, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { Pause, Play, Undo2, FastForward, GitCompareArrows } from 'lucide-react';
import { api } from '../../api';
import type { Impact } from '../../lib/types';
import { useAsync, useRolloutStream } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Button, Dialog, EmptyState, ErrorState, Pill, Skeleton, useToast } from '../../components/ui';
import { Avatar, Chips, Section } from '../../components/ui/extra';
import { CohortField, FieldLegend } from '../../components/tollgate/CohortField';
import { StageTrack } from '../../components/tollgate/StageTrack';
import { GateRow } from '../../components/tollgate/GateRow';
import { DisagreementTable } from '../../components/tollgate/DisagreementTable';
import { StreamStatus } from '../../components/tollgate/StreamStatus';
import { statusTone, statusWord } from './Rollouts';
import { inFuture, timeAgo, fmtNum } from '../../lib/format';

/** "37 of 1,204 calls differ: 2 newly blocked, 35 otherwise", leaving out the parts that are zero. */
function impactWords(i: Impact): string {
  const parts = [[i.newlyBlocked, 'newly blocked'], [i.newlyAllowed, 'newly allowed'], [i.otherChanges, 'changed in other ways']] as const;
  const said = parts.filter(([n]) => n > 0).map(([n, w]) => `${fmtNum(n)} ${w}`).join(', ');
  return `${fmtNum(i.changed)} of ${fmtNum(i.compared)} calls differ${said ? `: ${said}` : ''}`;
}

export default function RolloutDetail() {
  const { id = '' } = useParams();
  const { base, demo } = useConsole();
  const toast = useToast();
  const { rollout: r, setRollout, state } = useRolloutStream(id);
  const dis = useAsync(() => api.listDisagreements(id), [id, r?.status]);
  const imp = useAsync(() => api.getImpact(id), [id, r?.status]);
  const ev = useAsync(() => api.listRolloutEvents(id), [id, r?.generation]);
  const [tab, setTab] = useState<'overview' | 'disagree' | 'history'>('overview');
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => { document.title = r ? `${r.title} · Tollgate` : 'Rollout · Tollgate'; }, [r]);

  const act = async (fn: () => Promise<typeof r>, ok: string) => {
    setBusy(true);
    try { const n = await fn(); if (n) setRollout(n); toast(ok, 'good'); } catch (e) { toast((e as Error).message, 'bad'); } finally { setBusy(false); }
  };
  if (!r) return state === 'connecting' ? <><Skeleton h={34} w={360} /><br /><Skeleton h={180} /></> : <ErrorState error={new Error('Rollout not found')} />;
  const pct = r.steps[r.stepIndex] === 'shadow' ? 0 : (r.steps[r.stepIndex] as number);
  const active = r.status === 'canary' || r.status === 'shadow';
  const nDis = dis.data?.length ?? 0;
  return (
    <>
      <PageHead
        eyebrow={<><Pill tone={statusTone[r.status]} dot>{statusWord(r)}</Pill><span className="mono muted">{r.id}</span><StreamStatus state={state} /></>}
        title={r.title}
        sub={<>{r.summary}</>}
        actions={<>
          {r.status === 'paused' ? <Button disabled={busy} onClick={() => act(() => api.resumeRollout(id), 'Resumed.')}><Play size={15} />Resume</Button> : <Button disabled={busy || !active} onClick={() => act(() => api.pauseRollout(id), 'Paused. Nothing will advance until you resume.')}><Pause size={15} />Pause</Button>}
          <Button disabled={busy || !(active || r.status === 'paused')} onClick={() => act(() => api.promoteRollout(id), 'Moved to the next step.')}><FastForward size={15} />Next step</Button>
          <Button variant="danger" disabled={busy || r.status === 'rolled_back' || r.status === 'completed'} onClick={() => setConfirm(true)}><Undo2 size={15} />Roll back</Button>
        </>} />

      <section className="card hero-card">
        <div className="hero-meta">
          <div><small>Rule</small><b className="mono">{r.policyKey}</b></div>
          <div><small>Version</small><b className="mono">v{r.fromVersion} <i>to</i> v{r.toVersion}</b></div>
          <div><small>Started</small><b>{timeAgo(r.startedAt)}</b></div>
          <div><small>By</small><b className="who"><Avatar name={r.author} size={20} />{r.author}</b></div>
          <div><small>Next step</small><b>{r.status === 'canary' && r.nextStepEta ? `in ${inFuture(r.nextStepEta)}` : r.status === 'shadow' ? 'when checks pass' : 'none'}</b></div>
        </div>
        <StageTrack steps={r.steps} index={r.stepIndex} status={r.status} />
      </section>

      <Chips value={tab} onChange={setTab} items={[{ id: 'overview', label: 'Overview' }, { id: 'disagree', label: 'Disagreements', count: nDis }, { id: 'history', label: 'History', count: ev.data?.length }]} />

      {tab === 'overview' && (
        <>
          <div className="grid-2">
            <Section title="Your agents" aside={<span className="mono muted">{fmtNum(r.agentsOnNew)} of {fmtNum(r.agentsTotal)} on the new rule</span>}>
              <CohortField percent={r.status === 'rolled_back' ? 0 : r.status === 'completed' ? 100 : pct} shadow={r.status !== 'completed' && r.status !== 'rolled_back'} height={216} />
              <FieldLegend />
              {demo && <p className="note">Numbers move a little every few seconds in the demo.</p>}
            </Section>
            <Section title="Checks before each step" aside={<span className="muted">Only the controller moves a rollout forward</span>}>
              <div className="gates">{r.gates.map(g => <GateRow key={g.metric} g={g} />)}</div>
            </Section>
          </div>

          {imp.data && imp.data.compared > 0 && (
            <Section title="What the new rule would change" aside={<button className="link-s" onClick={() => setTab('disagree')}>See every call</button>}>
              <p className="note imp-lede">Both versions judged the same {fmtNum(imp.data.compared)} calls. The old one decided; the new one only watched. This is the difference.</p>
              <div className="imp-n">
                <div><b>{fmtNum(imp.data.changed)}</b><span>decided differently</span></div>
                <div><b className={imp.data.newlyBlocked ? 'bad' : ''}>{fmtNum(imp.data.newlyBlocked)}</b><span>would be newly blocked</span></div>
                <div><b>{fmtNum(imp.data.newlyAllowed)}</b><span>would be newly allowed</span></div>
                <div><b>{((imp.data.changed / imp.data.compared) * 100).toFixed(1)}%</b><span>of all calls affected</span></div>
              </div>
              <ul className="imp-g">{imp.data.groups.map(g => (
                <li key={`${g.agent}-${g.tool}-${g.phase}`}>
                  <span className="mono">{g.agent}</span>
                  <span className="muted">calling</span><span className="mono">{g.tool}</span>
                  <span className="imp-d">{g.oldDecision} <i>to</i> {g.newDecision}</span>
                  <span className="mono muted imp-c">{fmtNum(g.calls)} calls</span>
                </li>
              ))}</ul>
            </Section>
          )}
        </>
      )}
      {tab === 'disagree' && (
        <Section title="Where the new rule disagrees with the old one" aside={<span className="muted">{imp.data && imp.data.compared > 0 ? impactWords(imp.data) : 'Since this rollout started'}</span>} pad={false}>
          {nDis ? <DisagreementTable rows={dis.data!} /> : <EmptyState title="Nothing disagrees." body={r.status === 'completed' || r.status === 'rolled_back' ? 'This rollout is finished.' : 'No requests have been decided differently yet.'} />}
        </Section>
      )}
      {tab === 'history' && (
        <Section title="History">
          <ol className="timeline">{(ev.data ?? []).map(e => <li key={e.id} className={`tl-${e.kind}`}><i /><div><b>{e.message}</b><span className="muted">{e.actor} · {timeAgo(e.ts)}</span></div></li>)}</ol>
        </Section>
      )}
      <p className="foot-link"><GitCompareArrows size={15} aria-hidden="true" /><Link to={`${base}/policies/${r.policyKey}`}>Open the rule</Link></p>
      <Dialog open={confirm} onClose={() => setConfirm(false)} title="Roll back this change?"
        footer={<><Button onClick={() => setConfirm(false)}>Keep going</Button><Button variant="danger" onClick={() => { setConfirm(false); act(() => api.rollbackRollout(id), 'Rolled back. The old rule is live on every agent.'); }}>Roll back</Button></>}>
        <p>The old rule (version {r.fromVersion}) goes back to every agent. You can start this change again later.</p>
      </Dialog>
    </>
  );
}
