import { useState } from 'react';
import { Headline, Eyebrow } from '../../components/marketing/Headline';
const SECTIONS = [
  { id: 'quickstart', t: 'Quickstart', body: <><p>Start Tollgate and your first rollout in two minutes.</p><pre className="code mono">{`git clone https://github.com/Mohitlikestocode/Tollgate-AIAgentGuardrails
cd Tollgate-AIAgentGuardrails && docker compose up`}</pre><p>Open the console, point your agent at the gateway, and every rule starts in test-quietly mode.</p></> },
  { id: 'concepts', t: 'Concepts', body: <><p><b>Test quietly (shadow).</b> The new rule runs next to the old one. Only the old one can block.</p><p><b>Rollout steps.</b> 1%, 5%, 25% then 100% of agents. A step moves forward only when its checks pass.</p><p><b>Checks (gates).</b> Limits on wrongly blocked requests, extra blocks, slowdown and errors. "Not enough data" never counts as a pass.</p><p><b>Undo (rollback).</b> The previous signed version goes back to every gateway.</p></> },
  { id: 'rules', t: 'Writing a rule', body: <><pre className="code mono">{`apiVersion: tollgate/v1
kind: Guardrail
metadata:
  key: hide-phone-numbers
spec:
  type: content_rule
  action: redact
  failureMode: closed`}</pre><p>failureMode says what to do if the check cannot run: closed blocks, open lets it through.</p></> },
  { id: 'mcp', t: 'Connect an agent (MCP)', body: <><p>Point the agent's MCP server URL at the gateway. Nothing else changes.</p><pre className="code mono">https://gateway.example.com/mcp/&lt;server-name&gt;</pre></> },
  { id: 'deploy', t: 'Run on Kubernetes', body: <><pre className="code mono">helm install tollgate ./deploy/helm</pre><p>Adds Kafka for events and ClickHouse for decisions.</p></> }
];
export default function Docs() {
  const [id, setId] = useState('quickstart'); const s = SECTIONS.find(x => x.id === id)!;
  return (
    <div className="m-wrap doc-page"><Eyebrow>Docs</Eyebrow><Headline as="h1" a="Everything you need" b="to roll out safely." />
      <div className="doc-grid"><nav className="doc-nav" aria-label="Docs">{SECTIONS.map(x => <button key={x.id} className={x.id === id ? 'on' : ''} onClick={() => setId(x.id)}>{x.t}</button>)}</nav>
        <article className="doc-body"><h2>{s.t}</h2>{s.body}</article></div></div>
  );
}
