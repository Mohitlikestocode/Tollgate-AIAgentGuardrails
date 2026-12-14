import { useEffect, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { Rocket, Play } from 'lucide-react';
import { api } from '../../api';
import { useAsync } from '../../api/hooks';
import { useConsole, PageHead } from '../../layouts/ConsoleLayout';
import { Button, Dialog, ErrorState, Pill, Skeleton, useToast } from '../../components/ui';
import { Avatar, Chips, Section } from '../../components/ui/extra';
import { CodeEditor } from '../../components/tollgate/CodeEditor';
import { PolicyDiff } from '../../components/tollgate/PolicyDiff';
import { RuleRow } from '../../components/tollgate/RuleRow';
import { timeAgo, fmtNum } from '../../lib/format';
import type { PreviewResult, RolloutStep, ValidationResult } from '../../lib/types';

export default function PolicyDetail() {
  const { key = '' } = useParams();
  const { base, env, demo } = useConsole();
  const nav = useNavigate(); const toast = useToast();
  const q = useAsync(() => api.getPolicy(key), [key]);
  const [tab, setTab] = useState<'edit' | 'versions'>('edit');
  const [spec, setSpec] = useState('');
  const [val, setVal] = useState<ValidationResult | null>(null);
  const [prev, setPrev] = useState<PreviewResult | null>(null);
  const [running, setRunning] = useState(false);
  const [dlg, setDlg] = useState(false);
  const [steps, setSteps] = useState<RolloutStep[]>(['shadow', 1, 5, 25, 100]);
  const p = q.data; const latest = p?.versions[0];
  useEffect(() => { if (latest) setSpec(latest.spec); }, [latest?.version]);
  useEffect(() => { if (!p) return; const t = setTimeout(() => api.validatePolicy(key, spec).then(setVal), 250); return () => clearTimeout(t); }, [spec, key, p]);

  if (q.error) return <ErrorState error={q.error} retry={q.reload} />;
  if (!p || !latest) return <Skeleton h={300} />;
  const live = p.versions.find(v => v.version === p.activeVersion) ?? latest;
  const changed = spec !== live.spec;
  const start = async () => {
    try { const r = await api.startRollout({ policyKey: key, version: latest.version, steps, env }); toast('Rollout started in test-quietly mode.', 'good'); setDlg(false); nav(`${base}/rollouts/${r.id}`); }
    catch (e) { toast((e as Error).message, 'bad'); }
  };
  const toggle = (s: RolloutStep) => setSteps(cur => (s === 'shadow' ? cur : cur.includes(s) ? cur.filter(x => x !== s) : ([...cur, s].sort((a, b) => Number(a === 'shadow' ? -1 : a) - Number(b === 'shadow' ? -1 : b)) as RolloutStep[])));
  const runPreview = async () => { setRunning(true); try { setPrev(await api.previewPolicy(key, spec)); } finally { setRunning(false); } };
  return (
    <>
      <PageHead eyebrow={<><Pill tone="good" dot>v{p.activeVersion} live</Pill><span className="mono muted">{p.key}</span></>} title={p.title} sub={p.description}
        actions={<Button variant="primary" onClick={() => setDlg(true)} disabled={latest.version === p.activeVersion && !changed}><Rocket size={15} />Roll out v{latest.version}</Button>} />
      <Chips value={tab} onChange={setTab} items={[{ id: 'edit', label: 'Edit and preview' }, { id: 'versions', label: 'Versions', count: p.versions.length }]} />
      {tab === 'edit' ? (
        <div className="grid-2 wide">
          <Section title="Rule file" aside={<span className="muted">{demo ? 'Edits are not saved in the demo' : 'Saved as a draft on publish'}</span>} pad={false}>
            <CodeEditor value={spec} onChange={setSpec} issues={val?.issues} />
            <div className="issues">{val && val.issues.length === 0 && <span className="ok">Valid. {changed ? 'Differs from the live version.' : 'Same as the live version.'}</span>}{val?.issues.map((i, n) => <div key={n} className={`issue ${i.severity}`}>Line {i.line}: {i.message}</div>)}</div>
          </Section>
          <div className="stack">
            <PolicyDiff before={live.spec} after={spec} />
            <Section title="What would this have done last week?" aside={<Button size="sm" onClick={runPreview} disabled={running}><Play size={13} />{running ? 'Running' : 'Run preview'}</Button>}>
              {prev && prev.evaluated === 0 ? <p className="muted">There are no stored calls to run this on, so there is nothing to show. Start a rollout: it watches first, and lists the calls your edit would change. Nothing is blocked.</p> : prev ? <dl className="prev"><div><dt>Requests checked</dt><dd>{fmtNum(prev.evaluated)}</dd></div><div><dt>Would be hidden</dt><dd>{fmtNum(prev.wouldRedact)}</dd></div><div><dt>Would be blocked</dt><dd>{fmtNum(prev.wouldBlock)}</dd></div></dl> : <p className="muted">Runs your edit against recent traffic. Nothing is blocked.</p>}
            </Section>
            <Section title="What each tool may do" pad={false}><RuleRow pattern={p.key} note="Current default for this rule" fires={p.firesLast7d} initial="allow" /></Section>
          </div>
        </div>
      ) : (
        <Section title="Version history" pad={false}>
          <ul className="rows">{p.versions.map(v => <li key={v.version} className="row static"><div className="row-main"><b>Version {v.version}</b><span className="muted">{v.note}</span></div><span className="mono muted">{v.hash}</span><span className="who muted"><Avatar name={v.author} size={22} />{v.author} · {timeAgo(v.createdAt)}</span>{v.version === p.activeVersion && <Pill tone="good" dot>Live</Pill>}</li>)}</ul>
        </Section>
      )}
      <p className="foot-link"><Link to={`${base}/rollouts`}>See rollouts for this rule</Link></p>
      <Dialog open={dlg} onClose={() => setDlg(false)} title={`Roll out version ${latest.version}`} footer={<><Button onClick={() => setDlg(false)}>Cancel</Button><Button variant="primary" onClick={start}>Start in test-quietly mode</Button></>}>
        <p>It starts by watching only. You choose the steps it can move through.</p>
        <div className="steps-pick">{([1, 5, 25] as const).map(s => <label key={s}><input type="checkbox" checked={steps.includes(s)} onChange={() => toggle(s)} />{s}%</label>)}<label><input type="checkbox" checked disabled />100%</label></div>
        <p className="muted">Each step needs its checks to pass before it moves on. At least {fmtNum(2000)} requests per step.</p>
      </Dialog>
    </>
  );
}
