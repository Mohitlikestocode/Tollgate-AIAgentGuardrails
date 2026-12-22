import { useEffect, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { ArrowRight, Info } from 'lucide-react';
import { CohortField } from '../components/tollgate/CohortField';
import { Brand } from '../layouts/MarketingLayout';
import { config } from '../config';
import { completeSignIn, oidcConfig, startSignIn } from '../lib/msal';

/** Sign-in. Backends: Microsoft Entra ID (PKCE), or a local admin token in Lite mode. */
export default function Login() {
  const nav = useNavigate();
  const [email, setEmail] = useState('');
  const [pct, setPct] = useState(1);
  const [adminToken, setAdminToken] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const live = config.apiMode === 'live';
  const cfg = oidcConfig();
  useEffect(() => { const t = setInterval(() => setPct(p => (p >= 100 ? 1 : p === 1 ? 5 : p === 5 ? 25 : 100)), 1700); return () => clearInterval(t); }, []);
  // After Microsoft redirects back here, trade the code for a token.
  useEffect(() => {
    if (!cfg || !location.hash) return;
    setBusy(true);
    completeSignIn(cfg)
      .then(r => { if (!r) return; localStorage.setItem('tollgate.token', r.token); nav(r.returnTo, { replace: true }); })
      .catch(e => setError(e.message))
      .finally(() => setBusy(false));
  }, [cfg, nav]);
  const go = () => nav(config.open.app ? '/app/home' : '/demo/home');
  const signInWithToken = () => {
    try { localStorage.setItem('tollgate.token', adminToken.trim()); } catch { /* storage blocked: the next request will say so */ }
    nav('/app/home');
  };
  const signInWithMicrosoft = async () => {
    setError(null); setBusy(true);
    try { await startSignIn(cfg!); } catch (e) { setError((e as Error).message); setBusy(false); }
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
          <p className="muted">{live && !cfg ? 'Paste the admin token from your .env file, or set VITE_OIDC_CLIENT_ID to turn on Microsoft sign-in.' : live && cfg ? 'Use your work account.' : config.open.app ? 'Use your work account.' : 'The hosted version is not open yet. Sign in to look around on example data.'}</p>
          {error && <div className="alert alert-live" role="alert"><Info size={16} aria-hidden="true" /><div><b>Could not sign you in</b><span>{error}</span></div></div>}

          {live && cfg && (
            <button className="oidc" onClick={signInWithMicrosoft} disabled={busy}>
              <MsSquares /> {busy ? 'Opening Microsoft…' : 'Continue with Microsoft'}
            </button>
          )}
          {!live && (<>
            <button className="oidc" onClick={go}><MsSquares />Continue with Microsoft</button>
            <button className="oidc" onClick={go}><GitHubMark />Continue with GitHub</button>
          </>)}

          {(live || !live) && <div className="or"><span>or</span></div>}

          {live ? (
            <form onSubmit={e => { e.preventDefault(); signInWithToken(); }}>
              <label className="field-l">Admin token<input type="password" value={adminToken} onChange={e => setAdminToken(e.target.value)} placeholder="TG_ADMIN_TOKEN from your .env" autoComplete="off" required /></label>
              <button className="btn btn-primary btn-md wide" type="submit">Sign in with the admin token <ArrowRight size={16} aria-hidden="true" /></button>
            </form>
          ) : (
            <form onSubmit={e => { e.preventDefault(); go(); }}>
              <label className="field-l">Work email<input type="email" value={email} onChange={e => setEmail(e.target.value)} placeholder="you@company.com" autoComplete="email" /></label>
              <button className="btn btn-primary btn-md wide" type="submit">Email me a sign-in link <ArrowRight size={16} aria-hidden="true" /></button>
            </form>
          )}
          <p className="login-small">New here? <Link to="/demo/home">Explore the live demo</Link> or <Link to="/docs">read the docs</Link>.</p>
        </div>
      </main>
    </div>
  );
}

function MsSquares() {
  return <svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true"><path fill="#f25022" d="M2 2h9.5v9.5H2z" /><path fill="#7fba00" d="M12.5 2H22v9.5h-9.5z" /><path fill="#00a4ef" d="M2 12.5h9.5V22H2z" /><path fill="#ffb900" d="M12.5 12.5H22V22h-9.5z" /></svg>;
}
function GitHubMark() {
  return <svg width="18" height="18" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M12 .297c-6.63 0-12 5.373-12 12 0 5.303 3.438 9.8 8.205 11.385.6.113.82-.258.82-.577 0-.285-.01-1.04-.015-2.04-3.338.724-4.042-1.61-4.042-1.61C4.422 18.07 3.633 17.7 3.633 17.7c-1.087-.744.084-.729.084-.729 1.205.084 1.838 1.236 1.838 1.236 1.07 1.835 2.809 1.305 3.495.998.108-.776.417-1.305.76-1.605-2.665-.3-5.466-1.332-5.466-5.93 0-1.31.465-2.38 1.235-3.22-.135-.303-.54-1.523.105-3.176 0 0 1.005-.322 3.3 1.23.96-.267 1.98-.399 3-.405 1.02.006 2.04.138 3 .405 2.28-1.552 3.285-1.23 3.285-1.23.645 1.653.24 2.873.12 3.176.765.84 1.23 1.91 1.23 3.22 0 4.61-2.805 5.625-5.475 5.92.42.36.81 1.096.81 2.22 0 1.606-.015 2.896-.015 3.286 0 .315.21.69.825.57C20.565 22.092 24 17.592 24 12.297c0-6.627-5.373-12-12-12" /></svg>;
}
