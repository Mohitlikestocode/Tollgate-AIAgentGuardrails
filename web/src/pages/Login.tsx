import { useEffect, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { ArrowRight } from 'lucide-react';
import { CohortField } from '../components/tollgate/CohortField';
import { Brand } from '../layouts/MarketingLayout';
import { config } from '../config';

/** Sign-in. Backend: OIDC (Microsoft Entra ID, GitHub) and email link. See HANDOFF.md "Auth". */
export default function Login() {
  const nav = useNavigate();
  const [email, setEmail] = useState('');
  const [pct, setPct] = useState(1);
  const [adminToken, setAdminToken] = useState('');
  const live = config.apiMode === 'live';
  useEffect(() => { const t = setInterval(() => setPct(p => (p >= 100 ? 1 : p === 1 ? 5 : p === 5 ? 25 : 100)), 1700); return () => clearInterval(t); }, []);
  const go = () => nav(config.open.app ? '/app/home' : '/demo/home');
  // Live mode: the Lite backend has one admin and signs in with its token. TODO(phase-2b): OIDC and roles.
  const signInWithToken = () => {
    try { localStorage.setItem('tollgate.token', adminToken.trim()); } catch { /* storage blocked: the next request will say so */ }
    nav('/app/home');
  };
  return (
    <div className="login">
      <aside className="login-art">
        <Brand />
        <div className="login-art-mid">
          <div className="login-field"><CohortField percent={pct} shadow height={168} label="Dots filling in as a rule rolls out" /></div>
          <h2>Ship every rule change like a deploy.</h2>
          <p>Test quietly, widen in steps, and let the checks undo it for you.</p>
        </div>
        <span className="mono login-foot">Open source. Apache 2.0.</span>
      </aside>
      <main className="login-form">
        <div className="login-box">
          <h1>Sign in to Tollgate</h1>
          <p className="muted">{live ? 'Paste the admin token from your .env file.' : config.open.app ? 'Use your work account.' : 'The hosted version is not open yet. Sign in to look around on example data.'}</p>
          {live ? (
            <form onSubmit={e => { e.preventDefault(); signInWithToken(); }}>
              <label className="field-l">Admin token<input type="password" value={adminToken} onChange={e => setAdminToken(e.target.value)} placeholder="TG_ADMIN_TOKEN from your .env" autoComplete="off" required /></label>
              <button className="btn btn-primary btn-md wide" type="submit">Sign in <ArrowRight size={16} aria-hidden="true" /></button>
            </form>
          ) : (<>
          <button className="oidc" onClick={go}><svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true"><path fill="#f25022" d="M2 2h9.5v9.5H2z" /><path fill="#7fba00" d="M12.5 2H22v9.5h-9.5z" /><path fill="#00a4ef" d="M2 12.5h9.5V22H2z" /><path fill="#ffb900" d="M12.5 12.5H22V22h-9.5z" /></svg>Continue with Microsoft</button>
          <button className="oidc" onClick={go}><svg width="18" height="18" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M12 .297c-6.63 0-12 5.373-12 12 0 5.303 3.438 9.8 8.205 11.385.6.113.82-.258.82-.577 0-.285-.01-1.04-.015-2.04-3.338.724-4.042-1.61-4.042-1.61C4.422 18.07 3.633 17.7 3.633 17.7c-1.087-.744.084-.729.084-.729 1.205.084 1.838 1.236 1.838 1.236 1.07 1.835 2.809 1.305 3.495.998.108-.776.417-1.305.76-1.605-2.665-.3-5.466-1.332-5.466-5.93 0-1.31.465-2.38 1.235-3.22-.135-.303-.54-1.523.105-3.176 0 0 1.005-.322 3.3 1.23.96-.267 1.98-.399 3-.405 1.02.006 2.04.138 3 .405 2.28-1.552 3.285-1.23 3.285-1.23.645 1.653.24 2.873.12 3.176.765.84 1.23 1.91 1.23 3.22 0 4.61-2.805 5.625-5.475 5.92.42.36.81 1.096.81 2.22 0 1.606-.015 2.896-.015 3.286 0 .315.21.69.825.57C20.565 22.092 24 17.592 24 12.297c0-6.627-5.373-12-12-12" /></svg>Continue with GitHub</button>
          <div className="or"><span>or</span></div>
          <form onSubmit={e => { e.preventDefault(); go(); }}>
            <label className="field-l">Work email<input type="email" value={email} onChange={e => setEmail(e.target.value)} placeholder="you@company.com" autoComplete="email" /></label>
            <button className="btn btn-primary btn-md wide" type="submit">Email me a sign-in link <ArrowRight size={16} aria-hidden="true" /></button>
          </form>
          </>)}
          <p className="login-small">New here? <Link to="/demo/home">Explore the live demo</Link> or <Link to="/docs">read the docs</Link>.</p>
        </div>
      </main>
    </div>
  );
}
