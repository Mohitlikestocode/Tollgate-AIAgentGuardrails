import { Link, useNavigate, useParams } from 'react-router-dom';
import { Undo2 } from 'lucide-react';
import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Button, ErrorState, Pill, Skeleton, useToast } from '../../components/ui';
import { Section } from '../../components/ui/extra';
import { Sparkline } from '../../components/tollgate/Sparkline';
import { SuspectList } from '../../components/tollgate/SuspectList';
import { timeAgo } from '../../lib/format';
import { config } from '../../config';
export default function IncidentDetail() {
  const { id = '' } = useParams(); const { base, demo } = useConsole(); const nav = useNavigate(); const toast = useToast();
  const q = useAsync(() => api.getIncident(id), [id]);
  if (q.error) return <ErrorState error={q.error} retry={q.reload} />;
  const i = q.data; if (!i) return <Skeleton h={300} />;
  const top = i.suspects[0];
  return (
    <>
      <PageHead eyebrow={<><Pill tone={i.severity === 'high' ? 'bad' : 'warn'} dot>{i.severity} impact</Pill><span className="muted">Started {timeAgo(i.startedAt)}</span></>} title={i.title} sub={i.summary} />
      {top && <div className="alert alert-live"><div><b>Most likely cause: {top.label}</b><span>{top.reason}</span></div>{top.policyKey && <Button onClick={() => nav(`${base}/policies/${top.policyKey}`)}>Open the rule</Button>}{(demo || config.apiMode === 'mock') && <Button variant="danger" onClick={() => toast('Demo only. In the live app this starts a rollback of that change.', 'neutral')}><Undo2 size={15} />Undo that change</Button>}</div>}
      <Section title={i.metricLabel} aside={<span className="muted">The dashed line marks the first rule change</span>}><Sparkline data={i.series} marker={i.changeMarkerIndex} label={i.metricLabel} height={170} /></Section>
      <Section title="Most likely causes" aside={<span className="muted">{i.rankedBy === 'rule' ? 'Ordered by a simple rule. The trained model was not used.' : 'Ranked by the Change Insights model'}</span>} pad={false}><SuspectList suspects={i.suspects} onOpen={s => s.policyKey ? nav(`${base}/policies/${s.policyKey}`) : undefined} /></Section>
      <p className="foot-link"><Link to={`${base}/insights`}>All insights</Link></p>
    </>
  );
}
