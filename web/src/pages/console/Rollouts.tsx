import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Card, EmptyState, ErrorState, Pill, Skeleton, type Tone } from '../../components/ui';
import { Avatar, Chips, MiniField, SearchInput } from '../../components/ui/extra';
import { timeAgo } from '../../lib/format';
import type { Rollout, RolloutStatus } from '../../lib/types';

export const statusTone: Record<RolloutStatus, Tone> = { draft: 'neutral', shadow: 'info', canary: 'live', paused: 'warn', completed: 'good', rolled_back: 'bad' };
export const statusWord = (r: Rollout) => ({ draft: 'Draft', shadow: 'Testing quietly', canary: `Live on ${r.steps[r.stepIndex]}%`, paused: 'Paused', completed: 'Done', rolled_back: 'Rolled back' }[r.status]);
const ACTIVE: RolloutStatus[] = ['draft', 'shadow', 'canary', 'paused'];

export default function Rollouts() {
  const { base, env } = useConsole();
  const [tab, setTab] = useState<'active' | 'finished' | 'all'>('active');
  const [q, setQ] = useState('');
  const data = useAsync(() => api.listRollouts(env), [env]);
  const all = data.data ?? [];
  const rows = useMemo(() => all.filter(r => (tab === 'all' || (tab === 'active' ? ACTIVE.includes(r.status) : !ACTIVE.includes(r.status))) && `${r.title} ${r.policyKey} ${r.author}`.toLowerCase().includes(q.toLowerCase())), [all, tab, q]);
  return (
    <>
      <PageHead title="Rollouts" sub="Every rule change in progress, and how it went." />
      <div className="toolbar">
        <Chips value={tab} onChange={setTab} items={[{ id: 'active', label: 'Active', count: all.filter(r => ACTIVE.includes(r.status)).length }, { id: 'finished', label: 'Finished', count: all.filter(r => !ACTIVE.includes(r.status)).length }, { id: 'all', label: 'All', count: all.length }]} />
        <SearchInput value={q} onChange={setQ} placeholder="Filter by name, rule or person" />
      </div>
      {data.error ? <ErrorState error={data.error} retry={data.reload} /> : data.loading ? <Card pad={false}><div className="sec-b"><Skeleton h={18} /><br /><Skeleton h={18} /><br /><Skeleton h={18} /></div></Card>
        : rows.length === 0 ? <Card><EmptyState title="No rollouts here." body="Start one from a rule's page. Changes go quiet first, then widen in steps." /></Card>
        : <Card pad={false}>
            <div className="thead"><span>Change</span><span>Reach</span><span>Status</span><span>Started</span></div>
            <ul className="rows">{rows.map(r => {
              const pct = r.steps[r.stepIndex] === 'shadow' ? 0 : (r.steps[r.stepIndex] as number);
              return (
                <li key={r.id}><Link to={`${base}/rollouts/${r.id}`} className="trow">
                  <div className="row-main"><b>{r.title}</b><span className="mono muted">{r.policyKey} · v{r.fromVersion} to v{r.toVersion}</span></div>
                  <div className="reach"><MiniField percent={r.status === 'rolled_back' ? 0 : pct} shadow={r.status === 'shadow'} bad={r.status === 'rolled_back'} /><small className="mono muted">{r.agentsOnNew.toLocaleString()} / {r.agentsTotal.toLocaleString()}</small></div>
                  <div><Pill tone={statusTone[r.status]} dot>{statusWord(r)}</Pill></div>
                  <div className="who"><Avatar name={r.author} size={24} /><span className="muted">{timeAgo(r.startedAt)}</span></div>
                </Link></li>
              );
            })}</ul></Card>}
    </>
  );
}
