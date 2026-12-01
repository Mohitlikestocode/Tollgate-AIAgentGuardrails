import { useState } from 'react';
import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Button, Dialog, ErrorState, Pill, Skeleton, useToast } from '../../components/ui';
import { Avatar, Chips, CopyButton, Section } from '../../components/ui/extra';
import { timeAgo } from '../../lib/format';
export default function Settings() {
  const { env } = useConsole(); const toast = useToast();
  const [tab, setTab] = useState<'keys' | 'members' | 'workspace'>('keys');
  const keys = useAsync(() => api.listKeys(env), [env]); const members = useAsync(() => api.listMembers(), []);
  const [dlg, setDlg] = useState(false); const [name, setName] = useState(''); const [secret, setSecret] = useState('');
  const create = async () => { try { const r = await api.createKey(env, name || 'New key'); setSecret(r.secret); keys.reload(); toast('Key created. Copy it now. It is shown once.', 'good'); } catch (e) { toast((e as Error).message, 'bad'); } };
  return (
    <>
      <PageHead title="Settings" sub="Keys that gateways use, who can do what, and workspace defaults." />
      <Chips value={tab} onChange={setTab} items={[{ id: 'keys', label: 'Access keys' }, { id: 'members', label: 'Members' }, { id: 'workspace', label: 'Workspace' }]} />
      {tab === 'keys' && (keys.error ? <ErrorState error={keys.error} retry={keys.reload} /> : !keys.data ? <Skeleton h={120} /> :
        <Section title="Access keys" aside={<Button variant="primary" size="sm" onClick={() => { setSecret(''); setName(''); setDlg(true); }}>Create key</Button>} pad={false}>
          <ul className="rows">{keys.data.map(k => <li key={k.id} className="row static"><div className="row-main"><b>{k.name}</b><span className="mono muted">{k.prefix}…</span></div><Pill tone="neutral">{k.env}</Pill><span className="muted">{k.lastUsed ? `Used ${timeAgo(k.lastUsed)}` : 'Never used'}</span></li>)}</ul></Section>)}
      {tab === 'members' && (!members.data ? <Skeleton h={120} /> :
        <Section title="Members" aside={<Button size="sm" onClick={() => toast('Demo only. Invites need the backend.', 'neutral')}>Invite</Button>} pad={false}>
          <ul className="rows">{members.data.map(m => <li key={m.id} className="row static"><div className="row-main with-ico"><Avatar name={m.name} size={34} /><div><b>{m.name}</b><span className="muted">{m.email}</span></div></div><Pill tone={m.role === 'admin' ? 'info' : 'neutral'}>{m.role}</Pill></li>)}</ul></Section>)}
      {tab === 'workspace' && (
        <div className="stack">
          <Section title="Defaults for new rules">
            <div className="setting"><div><b>If a check cannot run</b><span className="muted">What a new rule does when Tollgate cannot evaluate it.</span></div><div className="seg"><button className="on on-block" aria-checked>Block</button><button>Allow</button></div></div>
            <div className="setting"><div><b>Minimum requests per step</b><span className="muted">A step never advances on less data than this.</span></div><input className="num" defaultValue={2000} aria-label="Minimum requests per step" /></div>
            <div className="setting"><div><b>Minimum time per step</b><span className="muted">Each step waits at least this long.</span></div><input className="num" defaultValue="30 min" aria-label="Minimum time per step" /></div>
          </Section>
          <Section title="Danger zone"><div className="setting"><div><b>Roll back everything</b><span className="muted">Puts the previous version of every active rollout back on all agents.</span></div><Button variant="danger" onClick={() => toast('Demo only.', 'neutral')}>Roll back all</Button></div></Section>
        </div>
      )}
      <Dialog open={dlg} onClose={() => setDlg(false)} title="Create an access key" footer={<><Button onClick={() => setDlg(false)}>Close</Button>{!secret && <Button variant="primary" onClick={create}>Create</Button>}</>}>
        {secret ? <><p>Copy this key now. It is only shown once.</p><code className="secret mono">{secret}</code><CopyButton text={secret} /></> : <label className="field-l">Name<input value={name} onChange={e => setName(e.target.value)} placeholder="Support gateway" /></label>}
      </Dialog>
    </>
  );
}
