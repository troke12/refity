import { useEffect, useState } from 'react';
import { Link, NavLink, useNavigate } from 'react-router-dom';
import { Boxes, ChevronRight, LogOut, Moon, Recycle, Sun, UserRound } from 'lucide-react';
import { authAPI, isAdmin } from '../services/api';
import { IconButton } from './ui';
import Logo from './Logo';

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
            {isAdmin() && <NavLink to="/cleanup"><Recycle aria-hidden="true" /><span>Cleanup</span></NavLink>}
            <NavLink to="/profile"><UserRound aria-hidden="true" /><span>Account</span></NavLink>
          </nav>
          <ThemeToggle />
          <IconButton label="Sign out" icon={LogOut} onClick={logout} />
        </div>
      </header>
      <main id="content" className="page">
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
