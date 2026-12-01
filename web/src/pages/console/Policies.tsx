import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { Ban, Banknote, FileLock2, ShieldAlert } from 'lucide-react';
import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Card, ErrorState, Pill, Skeleton } from '../../components/ui';
import { Chips, SearchInput } from '../../components/ui/extra';
import { fmtNum } from '../../lib/format';
import type { GuardrailType } from '../../lib/types';

const TYPE: Record<GuardrailType, { label: string; icon: typeof Ban }> = { content_rule: { label: 'Content', icon: FileLock2 }, tool_permission: { label: 'Tool permission', icon: Ban }, prompt_injection: { label: 'Prompt attack', icon: ShieldAlert }, budget: { label: 'Spend limit', icon: Banknote } };
export default function Policies() {
  const { base, env } = useConsole();
  const q = useAsync(() => api.listPolicies(env), [env]);
  const [f, setF] = useState<'all' | GuardrailType>('all');
  const [s, setS] = useState('');
  const all = q.data ?? [];
  const rows = useMemo(() => all.filter(p => (f === 'all' || p.type === f) && `${p.title} ${p.key}`.toLowerCase().includes(s.toLowerCase())), [all, f, s]);
  const max = Math.max(1, ...all.map(p => p.firesLast7d));
  return (
    <>
      <PageHead title="Rules" sub="Each rule has versions. A new version goes live only through a rollout." />
      <div className="toolbar">
        <Chips value={f} onChange={setF} items={[{ id: 'all', label: 'All', count: all.length }, ...(Object.keys(TYPE) as GuardrailType[]).map(t => ({ id: t, label: TYPE[t].label, count: all.filter(p => p.type === t).length }))]} />
        <SearchInput value={s} onChange={setS} placeholder="Filter rules" />
      </div>
      {q.error ? <ErrorState error={q.error} retry={q.reload} /> : q.loading ? <Card><div className="sec-b"><Skeleton h={18} /><br /><Skeleton h={18} /></div></Card> :
        <Card pad={false}>
          <div className="thead t-pol"><span>Rule</span><span>Live</span><span>Fired in 7 days</span><span>If it cannot run</span><span>Status</span></div>
          <ul className="rows">{rows.map(p => { const T = TYPE[p.type]; return (
            <li key={p.key}><Link to={`${base}/policies/${p.key}`} className="trow t-pol">
              <div className="row-main with-ico"><span className="ico"><T.icon size={17} aria-hidden="true" /></span><div><b>{p.title}</b><span className="muted">{p.description}</span></div></div>
              <span className="mono" data-l="Live version">v{p.activeVersion}</span>
              <div className="fires" data-l="Fired in 7 days"><i style={{ width: `${Math.max(4, (p.firesLast7d / max) * 100)}%` }} /><span className="mono">{fmtNum(p.firesLast7d)}</span></div>
              <span data-l="If it cannot run">{p.failureMode === 'closed' ? 'Block' : 'Allow'}</span>
              <div>{p.activeRolloutId ? <Pill tone="live" dot>Rolling out</Pill> : <Pill tone="good" dot>Live</Pill>}</div>
            </Link></li>); })}</ul>
        </Card>}
    </>
  );
}
