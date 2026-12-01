import { Link, NavLink, Outlet, useLocation } from 'react-router-dom';
import { useEffect, useState } from 'react';
import { ArrowRight } from 'lucide-react';
import { config } from '../config';
import { Headline } from '../components/marketing/Headline';

export function Brand({ dark = true }: { dark?: boolean }) {
  return (
    <Link to="/" className="brand" aria-label="Tollgate home">
      <svg width="26" height="26" viewBox="0 0 28 28" aria-hidden="true"><rect x="2" y="2" width="5" height="24" fill={dark ? '#F2F4F8' : '#0B0D12'} /><rect x="21" y="2" width="5" height="24" fill={dark ? '#F2F4F8' : '#0B0D12'} /><rect x="2" y="11" width="24" height="6" fill="#E8400C" /></svg>
      Tollgate
    </Link>
  );
}

/** Fixed top bar, always visible, links on the right (same pattern as the product pages we studied). */
function Nav() {
  const { pathname } = useLocation();
  const [scrolled, setSolid] = useState(false);
  const solid = scrolled || pathname !== '/';
  useEffect(() => { const f = () => setSolid(window.scrollY > 8); f(); window.addEventListener('scroll', f, { passive: true }); return () => window.removeEventListener('scroll', f); }, []);
  return (
    <header className={`mnav ${solid ? 'solid' : ''}`}>
      <Brand />
      <nav className="mnav-r" aria-label="Main">
        <NavLink to="/docs" className="mlink">Docs</NavLink>
        <NavLink to="/demo" className="mlink">Live demo</NavLink>
        <NavLink to="/changelog" className="mlink">Changelog</NavLink>
        <NavLink to="/login" className="mlink">Sign in</NavLink>
        <a className="mcta" href={config.githubUrl}>Star on GitHub<ArrowRight size={16} aria-hidden="true" /></a>
      </nav>
    </header>
  );
}

/** Closing band with grain and a slim bar under it. */
export function SiteFooter() {
  return (
    <footer className="foot">
      <div className="foot-band">
        <div className="foot-grain" aria-hidden="true" />
        <div className="foot-in">
          <Headline a="Roll out your first change." b="Undo your first mistake." size="xl" />
          <div className="foot-cta"><a className="mcta mcta-lg" href={config.githubUrl}>Star on GitHub<ArrowRight size={18} aria-hidden="true" /></a><Link className="flink" to="/docs">Read the docs <ArrowRight size={16} aria-hidden="true" /></Link></div>
          <span className="foot-note">Free and open source. Apache 2.0.</span>
        </div>
      </div>
      <div className="foot-bar">
        <span>© 2026 TOLLGATE</span>
        <nav aria-label="Footer"><Link to="/docs">Docs</Link><Link to="/demo">Demo</Link><Link to="/changelog">Changelog</Link><a href={config.githubUrl}>GitHub</a></nav>
      </div>
    </footer>
  );
}

export function MarketingLayout() {
  const { pathname, hash } = useLocation();
  useEffect(() => { if (!hash) window.scrollTo(0, 0); else document.getElementById(hash.slice(1))?.scrollIntoView(); }, [pathname, hash]);
  return (<div className="marketing"><Nav /><main><Outlet /></main><SiteFooter /></div>);
}
