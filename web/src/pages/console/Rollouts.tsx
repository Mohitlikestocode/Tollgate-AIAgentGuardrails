import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Card, EmptyState, ErrorState, Pill, Skeleton, type Tone } from '../../components/ui';
import { Avatar, Chips, MiniField, SearchInput } from '../../components/ui/extra';
import { timeAgo } from '../../lib/format';
import type { GateResult, Rollout, RolloutStatus } from '../../lib/types';

export const statusTone: Record<RolloutStatus, Tone> = { draft: 'neutral', shadow: 'info', canary: 'live', paused: 'warn', completed: 'good', rolled_back: 'bad' };
export const statusWord = (r: Rollout) => ({ draft: 'Draft', shadow: 'Testing quietly', canary: `Live on ${r.steps[r.stepIndex]}%`, paused: 'Paused', completed: 'Done', rolled_back: 'Rolled back' }[r.status]);
const ACTIVE: RolloutStatus[] = ['draft', 'shadow', 'canary', 'paused'];

/** How close a gate is to its limit, 0 to 1. Used for the four bars in the Checks column. */
const headroom = (g: GateResult) => g.value === null ? null : Math.min(1, Math.abs(g.value) / (g.limit || 1));

function Checks({ gates }: { gates: GateResult[] }) {
  const worst = gates.reduce<GateResult | null>((a, g) => (g.status === 'fail' ? g : a && headroom(a)! >= (headroom(g) ?? 0) ? a : g.value === null ? a : g), null);
  const failing = gates.some(g => g.status === 'fail');
  const anyValue = gates.some(g => g.value !== null);
  return (
    <div className="checks" title={gates.map(g => `${g.label}: ${g.value === null ? 'waiting' : `${g.value}${g.unit} of ${g.limit}${g.unit}`}`).join('\n')}>
      <span className="checks-bars" aria-hidden="true">
        {gates.map(g => { const h = headroom(g); return <i key={g.metric} className={g.status === 'fail' ? 'bad' : h === null ? 'wait' : h > 0.75 ? 'warn' : 'ok'} style={h === null ? undefined : { ['--h' as string]: `${Math.max(8, h * 100)}%` }} />; })}
      </span>
      <small className="mono muted">
        {!anyValue ? 'collecting' : failing ? 'over the limit' : worst ? `${Math.round(headroom(worst)! * 100)}% of limit` : 'within limits'}
      </small>
    </div>
  );
}

export default function Rollouts() {
  const { base, env } = useConsole();
  const [tab, setTab] = useState<'active' | 'finished' | 'all'>('active');
  const [q, setQ] = useState('');
  const data = useAsync(() => api.listRollouts(env), [env]);
  const all = data.data ?? [];
  const rows = useMemo(() => all.filter(r => (tab === 'all' || (tab === 'active' ? ACTIVE.includes(r.status) : !ACTIVE.includes(r.status))) && `${r.title} ${r.policyKey} ${r.author}`.toLowerCase().includes(q.toLowerCase())), [all, tab, q]);

  const live = all.filter(r => ACTIVE.includes(r.status));
  const shipped = all.filter(r => r.status === 'completed');
  const undone = all.filter(r => r.status === 'rolled_back');
  const hours = (r: Rollout) => (Date.parse(r.updatedAt) - Date.parse(r.startedAt)) / 3_600_000;
  const median = shipped.length ? [...shipped.map(hours)].sort((a, b) => a - b)[Math.floor(shipped.length / 2)]! : 0;

  return (
    <>
      <PageHead title="Rollouts" sub="Every rule change in progress, and how it went." />

      <div className="ro-sum">
        <div><span>In flight</span><b>{live.length}</b><small>{live.filter(r => r.status === 'shadow').length} still testing quietly</small></div>
        <div><span>Reached everyone</span><b>{shipped.length}</b><small>passed every check on the way</small></div>
        <div><span>Undone by the controller</span><b className={undone.length ? 'bad' : ''}>{undone.length}</b><small>caught before a step widened</small></div>
        <div><span>Typical time to full</span><b>{median >= 24 ? `${(median / 24).toFixed(1)} d` : `${Math.round(median)} h`}</b><small>start to live on every agent</small></div>
      </div>

      <div className="toolbar">
        <Chips value={tab} onChange={setTab} items={[{ id: 'active', label: 'Active', count: live.length }, { id: 'finished', label: 'Finished', count: all.length - live.length }, { id: 'all', label: 'All', count: all.length }]} />
        <SearchInput value={q} onChange={setQ} placeholder="Filter by name, rule or person" />
      </div>

      {data.error ? <ErrorState error={data.error} retry={data.reload} /> : data.loading ? <Card pad={false}><div className="sec-b"><Skeleton h={18} /><br /><Skeleton h={18} /><br /><Skeleton h={18} /></div></Card>
        : rows.length === 0 ? <Card><EmptyState title="No rollouts here." body="Start one from a rule's page. Changes go quiet first, then widen in steps." /></Card>
        : <Card pad={false}>
            <div className="thead t-ro"><span>Change</span><span>Reach</span><span>Checks</span><span>Status</span><span>Started</span></div>
            <ul className="rows">{rows.map(r => {
              const pct = r.steps[r.stepIndex] === 'shadow' ? 0 : (r.steps[r.stepIndex] as number);
              return (
                <li key={r.id}><Link to={`${base}/rollouts/${r.id}`} className="trow t-ro">
                  <div className="row-main"><b>{r.title}</b><span className="mono muted">{r.policyKey} · v{r.fromVersion} to v{r.toVersion}</span></div>
                  <div className="reach" data-l="Reach"><MiniField percent={r.status === 'rolled_back' ? 0 : pct} shadow={r.status === 'shadow'} bad={r.status === 'rolled_back'} /><small className="mono muted">{r.agentsOnNew.toLocaleString()} / {r.agentsTotal.toLocaleString()}</small></div>
                  <div data-l="Checks"><Checks gates={r.gates} /></div>
                  <div data-l="Status"><Pill tone={statusTone[r.status]} dot>{statusWord(r)}</Pill></div>
                  <div className="who" data-l="Started"><Avatar name={r.author} size={24} /><span className="muted">{timeAgo(r.startedAt)}</span></div>
                </Link></li>
              );
            })}</ul></Card>}
    </>
  );
}
