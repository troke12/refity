import { useEffect, useState } from 'react';
import { Link, NavLink, useLocation, useNavigate } from 'react-router-dom';
import { Boxes, ChevronRight, HardDrive, History, LogOut, Moon, ShieldCheck, Sun, UserRound } from 'lucide-react';
import { authAPI, isAdmin } from '../services/api';
import { IconButton } from './ui';
import Logo from './Logo';

// Administration, in sections with a tab per page.
const SECTIONS = [
  { label: 'Storage', icon: HardDrive, tabs: [['/cleanup', 'Cleanup'], ['/trash', 'Trash'], ['/backups', 'Backups'], ['/second-copy', 'Second copy'], ['/docker-hub', 'Docker Hub']] },
  { label: 'Security', icon: ShieldCheck, tabs: [['/tokens', 'Tokens'], ['/users', 'Users'], ['/vulnerabilities', 'Vulnerabilities']] },
  { label: 'Activity', icon: History, tabs: [['/activity', 'History'], ['/webhooks', 'Webhooks']] },
];

function ThemeToggle() {
  const [theme, setTheme] = useState(document.documentElement.dataset.theme);
  const next = theme === 'dark' ? 'light' : 'dark';

  useEffect(() => {
    // public/theme.js follows the system theme; show the matching icon.
    const media = window.matchMedia('(prefers-color-scheme: dark)');
    const sync = () => setTheme(document.documentElement.dataset.theme);
    media.addEventListener('change', sync);
    return () => media.removeEventListener('change', sync);
  }, []);

  const change = () => {
    document.documentElement.dataset.theme = next;
    localStorage.setItem('theme', next);
    setTheme(next);
  };
  return <IconButton label={`Switch to ${next} theme`} icon={theme === 'dark' ? Sun : Moon} onClick={change} />;
}

function Shell({ title, crumbs = [], heading, summary, actions, children }) {
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const section = SECTIONS.find((s) => s.tabs.some(([to]) => to === pathname));

  useEffect(() => {
    document.title = `${title} · Refity`;
  }, [title]);

  const logout = async () => {
    try {
      await authAPI.logout();
    } catch {
      // The local token is already gone; an expired token makes the server call fail harmlessly.
    }
    navigate('/login');
  };

  return (
    <>
      <a className="skip-link" href="#content">Skip to content</a>
      <header className="topbar">
        <div className="topbar-inner">
          <Link to="/" className="topbar-brand" aria-label="Refity, registry overview"><Logo /></Link>
          <nav aria-label="Main">
            <NavLink to="/" className={({ isActive }) => (isActive || crumbs.length > 0 ? 'active' : undefined)} end>
              <Boxes aria-hidden="true" /><span>Registry</span>
            </NavLink>
            {isAdmin() && SECTIONS.map((s) => (
              <Link key={s.label} to={s.tabs[0][0]} className={s === section ? 'active' : undefined} aria-current={s === section ? 'true' : undefined}>
                <s.icon aria-hidden="true" /><span>{s.label}</span>
              </Link>
            ))}
            <NavLink to="/profile"><UserRound aria-hidden="true" /><span>Account</span></NavLink>
          </nav>
          <ThemeToggle />
          <IconButton label="Sign out" icon={LogOut} onClick={logout} />
        </div>
      </header>
      <main id="content" className="page">
        {section && (
          <nav className="tabs" aria-label={section.label}>
            {section.tabs.map(([to, label]) => <NavLink key={to} to={to}>{label}</NavLink>)}
          </nav>
        )}
        <div className="page-head">
          <div>
            {crumbs.length > 0 && (
              <nav className="crumbs" aria-label="Breadcrumb">
                {crumbs.map((c) => (
                  <span key={c.to}><Link to={c.to}>{c.label}</Link><ChevronRight aria-hidden="true" /></span>
                ))}
              </nav>
            )}
            <h1>{heading || title}</h1>
            {summary && <p className="page-summary">{summary}</p>}
          </div>
          {actions && <div className="page-actions">{actions}</div>}
        </div>
        {children}
      </main>
    </>
  );
}

export default Shell;
