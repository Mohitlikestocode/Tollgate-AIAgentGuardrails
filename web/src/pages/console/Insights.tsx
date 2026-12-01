import { Link } from 'react-router-dom';
import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Card, EmptyState, ErrorState, Pill, Skeleton } from '../../components/ui';
import { Tiny } from '../../components/ui/extra';
import { timeAgo } from '../../lib/format';
export default function Insights() {
  const { base, env } = useConsole();
  const q = useAsync(() => api.listIncidents(env), [env]);
  return (
    <>
      <PageHead title="Insights" sub="When something changes, Tollgate ranks which rule change most likely caused it." />
      {q.error ? <ErrorState error={q.error} retry={q.reload} /> : q.loading ? <Skeleton h={120} /> : q.data!.length === 0 ? <Card><EmptyState title="All quiet." body="No unusual changes in the last 7 days." /></Card> :
        <div className="stack">{q.data!.map(i => (
          <Link key={i.id} to={`${base}/insights/${i.id}`} className="card inc">
            <div className="inc-l"><div className="inc-h"><Pill tone={i.severity === 'high' ? 'bad' : i.severity === 'medium' ? 'warn' : 'neutral'} dot>{i.severity} impact</Pill><Pill tone={i.status === 'open' ? 'live' : 'good'}>{i.status}</Pill><span className="muted">{timeAgo(i.startedAt)}</span></div>
              <h3>{i.title}</h3><p>{i.summary}</p>
              <div className="inc-s"><span className="muted">Most likely cause</span><b>{i.suspects[0]?.label}</b><span className="mono">{Math.round((i.suspects[0]?.score ?? 0) * 100)}%</span></div></div>
            <div className="inc-r"><Tiny data={i.series} tone="live" /><small className="muted">{i.metricLabel}</small></div>
          </Link>))}</div>}
    </>
  );
}
