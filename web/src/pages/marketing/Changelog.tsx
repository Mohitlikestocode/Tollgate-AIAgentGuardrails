import { Headline, Eyebrow } from '../../components/marketing/Headline';
const LOG = [
  { v: '0.1.0', d: 'Planned first public release', items: ['Quiet test, staged rollout and automatic undo for rule changes', 'Gateway that speaks MCP', 'Console with live rollouts', 'Change Insights ranking'] }
];
export default function Changelog() {
  return (<div className="m-wrap doc-page"><Eyebrow>Changelog</Eyebrow><Headline as="h1" a="What changed," b="release by release." />
    {LOG.map(l => <article key={l.v} className="log"><h2 className="mono">{l.v}</h2><span className="muted">{l.d}</span><ul>{l.items.map(i => <li key={i}>{i}</li>)}</ul></article>)}</div>);
}
