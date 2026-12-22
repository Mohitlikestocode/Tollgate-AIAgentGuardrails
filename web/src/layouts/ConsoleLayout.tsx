import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom';
import { Command } from 'cmdk';
import { Bell, Bot, ChevronsUpDown, CircleHelp, Home, LogOut, Moon, Rocket, ScrollText, Search, Settings, ShieldCheck, Sun, Zap, ArrowLeft } from 'lucide-react';
import { ToastProvider } from '../components/ui';
import { Avatar, Kbd } from '../components/ui/extra';
import { Brand } from './MarketingLayout';
import { api } from '../api';
import { useAsync } from '../api/hooks';
import type { Env } from '../lib/types';

interface Ctx { base: string; env: Env; setEnv: (e: Env) => void; demo: boolean }
const C = createContext<Ctx>({ base: '/demo', env: 'prod', setEnv: () => {}, demo: true });
export const useConsole = () => useContext(C);

type NavItem = { to: string; label: string; icon: typeof Home; badge?: 'rollouts' | 'incidents' };
const GROUPS: { label: string; items: NavItem[] }[] = [
  { label: 'Overview', items: [{ to: 'home', label: 'Home', icon: Home }] },
  { label: 'Ship', items: [{ to: 'rollouts', label: 'Rollouts', icon: Rocket, badge: 'rollouts' }, { to: 'policies', label: 'Rules', icon: ShieldCheck }] },
  { label: 'Observe', items: [{ to: 'insights', label: 'Insights', icon: Zap, badge: 'incidents' }, { to: 'agents', label: 'Agents', icon: Bot }] },
  { label: 'Govern', items: [{ to: 'audit', label: 'Audit log', icon: ScrollText }, { to: 'settings', label: 'Settings', icon: Settings }] }
];
const FLAT = GROUPS.flatMap(g => g.items);
const ENV_LABEL: Record<Env, string> = { dev: 'Development', staging: 'Staging', prod: 'Production' };

function Crumbs({ base }: { base: string }) {
  const { pathname } = useLocation();
  const parts = pathname.slice(base.length).split('/').filter(Boolean);
  const name = (p: string) => FLAT.find(i => i.to === p)?.label ?? p;
  return (
    <nav className="crumbs" aria-label="Breadcrumb">
      {parts.map((p, i) => <span key={i}>{i > 0 && <i>/</i>}{i < parts.length - 1 ? <Link to={`${base}/${parts.slice(0, i + 1).join('/')}`}>{name(p)}</Link> : <b className={i ? 'mono' : ''}>{name(p)}</b>}</span>)}
    </nav>
  );
}

export function ConsoleLayout({ base, demo }: { base: string; demo: boolean }) {
  const nav = useNavigate();
  const loc = useLocation();
  // Live mode needs a sign-in. Without a token every panel 401s and the whole page is a wall of "Bad Gateway", which
  // is not the first impression we want. If the user lands on /app/* without one, send them to /login.
  useEffect(() => {
    if (demo) return;
    try { if (!localStorage.getItem('tollgate.token')) nav('/login', { replace: true }); } catch { /* storage blocked */ }
  }, [demo, nav]);
  const [env, setEnv] = useState<Env>('prod');
  const [theme, setTheme] = useState<'light' | 'dark'>(() => { try { return (localStorage.getItem('tg.theme') as 'light' | 'dark') ?? 'light'; } catch { return 'light'; } });
  const [cmd, setCmd] = useState(false);
  const [menu, setMenu] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);
  const roll = useAsync(() => api.listRollouts(env), [env]);
  const inc = useAsync(() => api.listIncidents(env), [env]);
  const ov = useAsync(() => api.getOverview(env), [env]);
  const badges: Record<string, number> = {
    rollouts: (roll.data ?? []).filter(r => ['shadow', 'canary', 'paused'].includes(r.status)).length,
    incidents: (inc.data ?? []).filter(i => i.status === 'open').length
  };
  useEffect(() => { document.documentElement.dataset.theme = theme; try { localStorage.setItem('tg.theme', theme); } catch { /* ignore */ } return () => { delete document.documentElement.dataset.theme; }; }, [theme]);
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); setCmd(o => !o); }
      if (e.key === '/' && !(e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement)) { e.preventDefault(); setCmd(true); }
    };
    window.addEventListener('keydown', k); return () => window.removeEventListener('keydown', k);
  }, []);
  useEffect(() => { setMenu(false); }, [loc.pathname]);
  useEffect(() => { const f = (e: MouseEvent) => { if (menuRef.current && !menuRef.current.contains(e.target as Node)) setMenu(false); }; document.addEventListener('mousedown', f); return () => document.removeEventListener('mousedown', f); }, []);
  const go = (p: string) => { setCmd(false); nav(`${base}/${p}`); };
  const user = ov.data?.user ?? { name: 'Priya Nair', role: 'Admin' };
  return (
    <C.Provider value={{ base, env, setEnv, demo }}>
      <ToastProvider>
        <div className="app">
          <aside className="side">
            <div className="side-top"><Brand /></div>
            <button className="ws" onClick={() => setCmd(true)} aria-label="Workspace"><span className="ws-mark">{(ov.data?.workspace ?? 'A')[0]}</span><span className="ws-t"><b>{ov.data?.workspace ?? 'Workspace'}</b><small>{ENV_LABEL[env]}</small></span><ChevronsUpDown size={15} aria-hidden="true" /></button>
            <nav aria-label="Console">
              {GROUPS.map(g => (
                <div key={g.label} className="side-g"><span className="side-gl">{g.label}</span>
                  {g.items.map(n => <NavLink key={n.to} to={`${base}/${n.to}`} className="side-i"><n.icon size={17} aria-hidden="true" />{n.label}{n.badge && badges[n.badge] > 0 && <span className="side-b">{badges[n.badge]}</span>}</NavLink>)}
                </div>
              ))}
            </nav>
            <div className="side-bot">
              {demo && <Link to="/" className="side-i"><ArrowLeft size={17} aria-hidden="true" />Back to site</Link>}
              <div className="side-user" ref={menuRef}>
                <button onClick={() => setMenu(m => !m)} aria-haspopup="menu" aria-expanded={menu}><Avatar name={user.name} size={32} /><span><b>{user.name}</b><small>{user.role}</small></span></button>
                {menu && <div className="pop" role="menu"><Link role="menuitem" to={`${base}/settings`}><Settings size={15} />Settings</Link><Link role="menuitem" to="/login"><LogOut size={15} />Sign out</Link></div>}
              </div>
            </div>
          </aside>
          <div className="main">
            {demo && <div className="demo-bar" role="note"><b>Demo</b> You are looking at example data. Nothing here is saved.</div>}
            <header className="top">
              <Crumbs base={base} />
              <button className="search" onClick={() => setCmd(true)} aria-label="Open command menu"><Search size={15} aria-hidden="true" />Search or jump to<Kbd>⌘K</Kbd></button>
              <div className="top-r">
                <div className="envsw" role="radiogroup" aria-label="Environment">
                  {(['dev', 'staging', 'prod'] as Env[]).map(e => <button key={e} role="radio" aria-checked={env === e} className={`${env === e ? 'on' : ''} e-${e}`} onClick={() => setEnv(e)}><i />{e}</button>)}
                </div>
                <Link to={`${base}/insights`} className="icon-btn" aria-label="Notifications">{badges.incidents > 0 && <span className="ping" />}<Bell size={17} /></Link>
                <Link to="/docs" className="icon-btn hide-m" aria-label="Help"><CircleHelp size={17} /></Link>
                <button className="icon-btn" onClick={() => setTheme(t => (t === 'light' ? 'dark' : 'light'))} aria-label={`Switch to ${theme === 'light' ? 'dark' : 'light'} theme`}>{theme === 'light' ? <Moon size={17} /> : <Sun size={17} />}</button>
              </div>
            </header>
            <div className="page" key={loc.pathname}><Outlet /></div>
          </div>
          <Command.Dialog open={cmd} onOpenChange={setCmd} label="Command menu" className="cmdk">
            <Command.Input placeholder="Type a page or action" />
            <Command.List>
              <Command.Empty>Nothing matches that.</Command.Empty>
              <Command.Group heading="Go to">{FLAT.map(n => <Command.Item key={n.to} onSelect={() => go(n.to)}><n.icon size={16} aria-hidden="true" />{n.label}</Command.Item>)}</Command.Group>
              <Command.Group heading="Rollouts">{(roll.data ?? []).map(r => <Command.Item key={r.id} value={`${r.title} ${r.id}`} onSelect={() => go(`rollouts/${r.id}`)}><Rocket size={16} aria-hidden="true" />{r.title}</Command.Item>)}</Command.Group>
              <Command.Group heading="Actions">
                <Command.Item onSelect={() => { setTheme(t => (t === 'light' ? 'dark' : 'light')); setCmd(false); }}>{theme === 'light' ? <Moon size={16} /> : <Sun size={16} />}Switch theme</Command.Item>
                <Command.Item onSelect={() => go('policies')}><ShieldCheck size={16} />Start a rollout from a rule</Command.Item>
              </Command.Group>
            </Command.List>
          </Command.Dialog>
        </div>
      </ToastProvider>
    </C.Provider>
  );
}
export function PageHead({ title, sub, actions, eyebrow }: { title: string; sub?: ReactNode; actions?: ReactNode; eyebrow?: ReactNode }) {
  return <header className="phead"><div>{eyebrow && <div className="phead-e">{eyebrow}</div>}<h1>{title}</h1>{sub && <p>{sub}</p>}</div>{actions && <div className="phead-a">{actions}</div>}</header>;
}
