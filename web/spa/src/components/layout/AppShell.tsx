import { useCallback, useRef, useState, type ReactNode } from 'react';
import { Link, NavLink, useLocation } from 'react-router-dom';
import type { AssessmentCollaboration } from '../../api/assessments';
import { useAuth } from '../../contexts/AuthContext';
import { useLocale } from '../../contexts/LocaleContext';
import { useCountdown } from '../../contexts/CountdownContext';
import type { TranslationKey } from '../../i18n';
import { ClockIcon, KeyIcon, LogoutIcon, ShieldIcon, SunIcon, UserIcon } from '../icons/Icons';
import { ConfirmDialog } from '../ui/Dialog';
import { Menu, MenuItem, MenuSeparator } from '../ui/Menu';
import { CommandPalette } from './CommandPalette';
import { DisplayControls } from './DisplayControls';
import { ResourceCrumbContext } from './ResourceCrumb';
import { rememberVisit } from './recentCommands';
import { getNavGroupsForRole, resolveBreadcrumb } from './navigation';

const navPaths: Record<string, string> = {
  home: 'M3 3h7v9H3zM14 3h7v6h-7zM14 13h7v8h-7zM3 16h7v5H3z',
  problems: 'M12 6Q8 3 2 5v14q6-2 10 1 4-3 10-1V5q-6-2-10 1v14',
  assessments: 'M9 5H5v16h14V5h-4M9 3h6v4H9zM8 12h8m-8 4h5',
  submissions: 'M3 11a9 9 0 1 1 2 7M3 5v6h6m3-4v6l3 2',
  authoringProblems: 'M13 4H5a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2h13a2 2 0 0 0 2-2v-8M18 2l4 4-10 10-5 1 1-5Z',
  authoringAssessments: 'M4 5h16v16H4zM8 3v4m8-4v4M4 10h16m-12 5h4m-2-2v4',
  review: 'M14 3H5v18h14V8ZM14 3v5h5M8 14l3 3 5-6',
  adminOps: 'M2 12h5l3-9 4 18 3-9h5',
  adminNodes: 'M3 3h18v7H3zM3 14h18v7H3zM7 6.5h2m-2 11h2',
  adminUsers: 'M13 7.5a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0ZM3 20v-1a5 5 0 0 1 5-5h3a5 5 0 0 1 5 5v1m1-16a4 4 0 0 1 0 7m1 3q4 1 4 6',
  adminAudit: 'M12 2q4 3 9 3v6q0 7-9 11-9-4-9-11V5q5 0 9-3Zm-4 10 3 3 5-6',
  adminDiagnostics: 'M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0ZM15 15l6 6M10 7v3m0 3v.1',
};

const sidebarKey = 'simulsys.sidebarExpanded';

function readSidebarExpanded() {
  try {
    return window.localStorage.getItem(sidebarKey) === 'true';
  } catch {
    return false;
  }
}

interface AppShellProps {
  collaboration?: AssessmentCollaboration;
  children: ReactNode;
  countdownSlot?: ReactNode;
}

export function AppShell({ children, countdownSlot, collaboration }: AppShellProps) {
  const { user, logout } = useAuth();
  const { t } = useLocale();
  const location = useLocation();
  const countdown = useCountdown();
  const avatar = useRef<HTMLButtonElement>(null);
  const [confirmLogout, setConfirmLogout] = useState(false);
  const [loggingOut, setLoggingOut] = useState(false);
  const [logoutFailed, setLogoutFailed] = useState(false);
  const [expanded, setExpanded] = useState(readSidebarExpanded);
  const [resource, setResource] = useState<{ label: string; problemCode: boolean }>();
  const userId = user?.id;
  const publishCrumb = useCallback((crumb?: typeof resource) => {
    setResource(crumb);
    if (crumb && userId) rememberVisit(userId, location.pathname);
  }, [userId, location.pathname]);

  if (!user) return null;

  const navGroups = getNavGroupsForRole(user.global_role, collaboration);
  const breadcrumb = user.global_role === 'student' && location.pathname.startsWith('/authoring/problems/')
    ? resolveBreadcrumb('/') : resolveBreadcrumb(location.pathname);
  const roleLabelKey = `roles.${user.global_role}` as TranslationKey;
  const displayName = user.display_name || user.username;
  const toggleLabel = t(expanded ? 'nav.collapse' : 'nav.expand');

  function toggleSidebar() {
    setExpanded(!expanded);
    try {
      window.localStorage.setItem(sidebarKey, String(!expanded));
    } catch {
      // Keep the current view usable when browser storage is disabled.
    }
  }

  async function handleLogout() {
    setLoggingOut(true);
    setLogoutFailed(false);
    try {
      await logout();
    } catch {
      setLogoutFailed(true);
    } finally {
      setLoggingOut(false);
    }
  }

  return (
    <div className="va-shell" data-compact={!expanded}>
      <aside id="workspace-sidebar" className="va-sidebar" aria-label={t('brand.title')}>
        <div className="va-brand">{t('brand.title')}</div>
        <nav className="va-nav">
          {navGroups.map((group) => (
            <div key={group.id} className="va-nav-group">
              <div className="va-nav-label">{t(group.labelKey)}</div>
              {group.items.map((item) => (
                <NavLink key={item.id} to={item.to} className="va-nav-item" aria-label={t(item.labelKey)}>
                  <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor"
                    strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <path d={navPaths[item.id]} />
                  </svg>
                  <span>{t(item.labelKey)}</span>
                </NavLink>
              ))}
            </div>
          ))}
        </nav>
        <Menu side="right" label={<>@{user.username} · <span>{t(roleLabelKey)}</span></>} trigger={
          <button ref={avatar} type="button" className="va-account" data-testid="account-menu"
            aria-label={`${t('account.menu')} · ${displayName}`} title={`${t('account.menu')} · ${displayName}`}>
            <span className="va-avatar" aria-hidden="true">{displayName.match(/^./u)?.[0]}</span>
            <div>
              <strong>{displayName}</strong>
              <span>@{user.username}</span>
            </div>
            <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" aria-hidden="true">
              <path d="m5 6 3-3 3 3m-6 4 3 3 3-3" />
            </svg>
          </button>
        }>
          <MenuSeparator />
          <MenuItem asChild><Link to="/profile#profile"><UserIcon />{t('account.profile')}</Link></MenuItem>
          <MenuItem asChild><Link to="/profile#security"><ShieldIcon />{t('account.security')}</Link></MenuItem>
          <MenuItem asChild><Link to="/profile#tokens"><KeyIcon />{t('account.tokens')}</Link></MenuItem>
          <MenuItem asChild><Link to="/profile#preferences"><SunIcon />{t('account.preferences')}</Link></MenuItem>
          <MenuSeparator />
          <MenuItem danger onSelect={() => { setLogoutFailed(false); setConfirmLogout(true); }} data-testid="logout-button">
            <LogoutIcon />{t('topbar.signOut')}
          </MenuItem>
        </Menu>
        <ConfirmDialog open={confirmLogout} onClose={() => setConfirmLogout(false)} returnFocus={avatar}
          title={t('topbar.signOut')} description={t('account.logoutHint')} busy={loggingOut}
          error={logoutFailed ? t('account.logoutFailed') : null}
          confirmLabel={t('topbar.signOut')} onConfirm={handleLogout} />
      </aside>

      <div className="va-main">
        <header className="va-topbar">
          <div className="va-location">
            <button type="button" className="va-tool va-sidebar-toggle" aria-controls="workspace-sidebar"
              aria-expanded={expanded} aria-label={toggleLabel} title={toggleLabel} onClick={toggleSidebar}>
              <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor"
                strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <rect x="2" y="4" width="20" height="16" rx="3" />
                <path d="M9 4v16" />
                <path d={expanded ? 'm17 9-3 3 3 3' : 'm14 9 3 3-3 3'} />
              </svg>
            </button>
            <nav aria-label={t('home.breadcrumb')} className="va-crumbs">
              {breadcrumb.groupLabelKey && <span>{t(breadcrumb.groupLabelKey)}</span>}
              {resource && breadcrumb.parent && breadcrumb.itemLabelKey ? <>
                <span><Link to={breadcrumb.parent}>{t(breadcrumb.itemLabelKey)}</Link></span>
                <strong aria-current="page" title={resource.label} data-problem-code={resource.problemCode || undefined}>
                  {resource.label}
                </strong>
              </> : <strong aria-current="page">{breadcrumb.itemLabelKey ? t(breadcrumb.itemLabelKey) : t('brand.title')}</strong>}
            </nav>
          </div>
          <div className="va-tools">
            {!countdown.active?.timed && countdownSlot == null && (
              <CommandPalette key={user.id + location.key} userId={user.id} role={user.global_role} />
            )}
            <div
              data-testid="topbar-countdown-slot"
              className={`badge mono ${countdown.active ? (countdown.expired ? 'countdown-expired' : 'countdown-active') : ''}`}
              hidden={!countdown.active && countdownSlot == null}
              title={t('topbar.countdownTitle')}
            >
              <ClockIcon size={14} />
              <span>{countdownSlot ?? (countdown.expired ? t('assessments.countdownExpiredShort') :
                (countdown.formatted ?? t('topbar.countdownPlaceholder')))}</span>
            </div>
            <DisplayControls />
          </div>
        </header>
        <main className="va-content"><ResourceCrumbContext value={publishCrumb}>{children}</ResourceCrumbContext></main>
      </div>
    </div>
  );
}
