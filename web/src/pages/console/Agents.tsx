import { useMemo, useState } from 'react';
import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Card, ErrorState, Pill, Skeleton } from '../../components/ui';
import { Chips, SearchInput, StatTile } from '../../components/ui/extra';
import { timeAgo } from '../../lib/format';
export default function Agents() {
  const { env } = useConsole(); const q = useAsync(() => api.listAgents(env), [env]);
  const [f, setF] = useState<'all' | 'on' | 'off'>('all'); const [s, setS] = useState('');
  const a = q.data ?? [];
  const rows = useMemo(() => a.filter(x => (f === 'all' || (f === 'on' ? x.connected : !x.connected)) && `${x.name} ${x.group} ${x.gateway}`.toLowerCase().includes(s.toLowerCase())), [a, f, s]);
  if (q.error) return <ErrorState error={q.error} retry={q.reload} />;
  return (
    <>
      <PageHead title="Agents" sub="Every agent that has connected through a gateway." />
      {!q.data ? <Skeleton h={200} /> : <>
        <div className="stats stats-3"><StatTile label="Connected now" value={a.filter(x => x.connected).length} hint={`of ${a.length} agents`} /><StatTile label="Offline" value={a.filter(x => !x.connected).length} hint="no heartbeat for 3 h" /><StatTile label="On a new rule" value={a.filter(x => x.onNewRule).length} hint="in a rollout" /></div>
        <div className="toolbar"><Chips value={f} onChange={setF} items={[{ id: 'all', label: 'All', count: a.length }, { id: 'on', label: 'Connected', count: a.filter(x => x.connected).length }, { id: 'off', label: 'Offline', count: a.filter(x => !x.connected).length }]} /><SearchInput value={s} onChange={setS} placeholder="Filter agents" /></div>
        <Card pad={false}><div className="tbl-wrap"><table className="tbl"><thead><tr><th>Agent</th><th>Group</th><th>Gateway</th><th>Rules version</th><th>Status</th><th>Last seen</th></tr></thead>
          <tbody>{rows.map(x => <tr key={x.id}><td><b className="mono">{x.name}</b></td><td>{x.group}</td><td className="mono">{x.gateway}</td><td className="mono">{x.bundleVersion}{x.onNewRule && <span className="tag">new rule</span>}</td><td>{x.connected ? <Pill tone="good" dot>Connected</Pill> : <Pill tone="warn" dot>Offline</Pill>}</td><td className="muted">{timeAgo(x.lastSeen)}</td></tr>)}</tbody></table></div></Card></>}
    </>
  );
}
