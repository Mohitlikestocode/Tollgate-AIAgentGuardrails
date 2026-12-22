import { Headline, Eyebrow } from '../../components/marketing/Headline';
const LOG = [
  { v: '0.1.0-dev', d: 'In-progress public release', items: [
    'Shadow mode, staged rollout, statistical gates and automatic rollback for every rule change',
    'MCP gateway that enforces rules next to the agents, with a local copy so checks carry on if the control plane is down',
    'Console with live rollouts, rules, incidents, insights and the audit log',
    'Change Insights: a LightGBM ranker that names which recent change most likely caused a spike',
    'Prompt-injection classifier trained in Python, exported to ONNX and served from Go',
    'Microsoft Entra ID sign-in (PKCE in the console, JWT in the C#/.NET API) with Viewer, Editor, Approver and Admin roles',
    'A Microsoft Agent Framework example agent that calls its tools through the gateway',
    'Terraform for Azure Container Apps and PostgreSQL, validated only'
  ] }
];
export default function Changelog() {
  return (<div className="m-wrap doc-page"><Eyebrow>Changelog</Eyebrow><Headline as="h1" a="What changed," b="release by release." />
    {LOG.map(l => <article key={l.v} className="log"><h2 className="mono">{l.v}</h2><span className="muted">{l.d}</span><ul>{l.items.map(i => <li key={i}>{i}</li>)}</ul></article>)}</div>);
}
