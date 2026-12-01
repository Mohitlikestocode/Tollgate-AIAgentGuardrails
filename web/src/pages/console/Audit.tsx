import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { PageHead } from '../../layouts/ConsoleLayout';
import { Card, ErrorState, Skeleton } from '../../components/ui';
import { Avatar } from '../../components/ui/extra';
import { timeAgo } from '../../lib/format';
export default function Audit() {
  const q = useAsync(() => api.listAudit(), []);
  if (q.error) return <ErrorState error={q.error} retry={q.reload} />;
  return (<><PageHead title="Audit log" sub="Who did what. Entries cannot be edited or deleted." />
    {!q.data ? <Skeleton h={200} /> : <Card pad={false}><div className="thead t-aud"><span>Who</span><span>What</span><span>Target</span><span>When</span></div>
      <ul className="rows">{q.data.map(e => <li key={e.id} className="trow t-aud"><span className="who"><Avatar name={e.actor} size={24} /><b>{e.actor}</b></span><span>{e.action}</span><span className="mono muted">{e.target}</span><span className="muted">{timeAgo(e.ts)}</span></li>)}</ul></Card>}</>);
}
