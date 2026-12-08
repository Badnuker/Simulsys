import { useState, type ReactNode } from 'react';
import { NavLink, useLocation, useNavigate } from 'react-router-dom';
import { useAuth } from '../../contexts/AuthContext';
import { useLocale } from '../../contexts/LocaleContext';
import { useCountdown } from '../../contexts/CountdownContext';
import { useTheme } from '../../contexts/ThemeContext';
import type { TranslationKey } from '../../i18n';
import {
  ClockIcon,
  FlagCNIcon,
  FlagUSIcon,
  LogoutIcon,
  MoonIcon,
  SunIcon,
} from '../icons/Icons';
import { getNavGroupsForRole, resolveBreadcrumb } from './navigation';

interface AppShellProps {
  children: ReactNode;
  countdownSlot?: ReactNode;
}

export function AppShell({ children, countdownSlot }: AppShellProps) {
  const { user, logout } = useAuth();
  const { locale, toggleLocale, t } = useLocale();
  const { theme, toggleTheme } = useTheme();
  const location = useLocation();
  const countdown = useCountdown();
  const navigate = useNavigate();
  const [loggingOut, setLoggingOut] = useState(false);

  if (!user) {
    return null;
  }

  const navGroups = getNavGroupsForRole(user.global_role);
  const breadcrumb = resolveBreadcrumb(location.pathname);
  const roleLabelKey = `roles.${user.global_role}` as TranslationKey;

  async function handleLogout() {
    setLoggingOut(true);
    try {
      await logout();
      navigate('/login', { replace: true });
    } finally {
      setLoggingOut(false);
    }
  }

  return (
    <div className="va-shell">
      <aside className="va-sidebar" aria-label={t('brand.title')}>
        <div className="va-brand">
          <div>
            <div style={{ fontWeight: 800, fontSize: '16px', letterSpacing: '-0.01em' }}>
              {t('brand.title')}
            </div>
            <div style={{ fontSize: '12px', color: 'var(--text-soft)' }}>{t('brand.subtitle')}</div>
          </div>
        </div>

        <nav style={{ flex: 1 }}>
          {navGroups.map((group) => (
            <div key={group.id} className="va-nav-group">
              <div className="va-nav-label">{t(group.labelKey)}</div>
              {group.items.map((item) => (
                <NavLink
                  key={item.id}
                  to={item.to}
                  className={({ isActive }) => `va-nav-item${isActive ? ' active' : ''}`}
                >
                  <span>{t(item.labelKey)}</span>
                </NavLink>
              ))}
            </div>
          ))}
        </nav>

        <div
          style={{
            marginTop: 'auto',
            paddingTop: '12px',
            borderTop: '1px solid var(--border)',
            fontSize: '13px',
          }}
        >
          <div style={{ fontWeight: 600, color: 'var(--text)' }}>
            {user.display_name || user.username}
          </div>
          <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
            @{user.username}
          </div>
        </div>
      </aside>

      <div className="va-main">
        <header className="va-topbar">
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: '10px',
              flexWrap: 'wrap',
              minWidth: 0,
            }}
          >
            <span className="badge badge-accent">{t(roleLabelKey)}</span>
            <nav aria-label="Breadcrumb" style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
              {breadcrumb.groupLabelKey && (
                <>
                  <span style={{ color: 'var(--text-soft)', fontSize: '13.5px' }}>
                    {t(breadcrumb.groupLabelKey)}
                  </span>
                  <span style={{ color: 'var(--text-soft)' }}>/</span>
                </>
              )}
              <strong style={{ fontSize: '15px' }}>
                {breadcrumb.itemLabelKey ? t(breadcrumb.itemLabelKey) : t('brand.title')}
              </strong>
            </nav>
          </div>

          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
            <div
              data-testid="topbar-countdown-slot"
              className={`badge mono${
                countdown.active
                  ? countdown.expired
                    ? ' countdown-expired'
                    : ' countdown-active'
                  : ''
              }`}
              title={t('topbar.countdownTitle')}
            >
              <ClockIcon size={14} />
              <span>
                {countdownSlot ??
                  (countdown.active
                    ? countdown.expired
                      ? t('assessments.countdownExpiredShort')
                      : (countdown.formatted ?? t('topbar.countdownPlaceholder'))
                    : t('topbar.countdownPlaceholder'))}
              </span>
            </div>

            <button
              type="button"
              className="btn btn-sm"
              data-testid="theme-toggle"
              onClick={toggleTheme}
              title={theme === 'light' ? t('theme.switchToDark') : t('theme.switchToLight')}
              aria-label={theme === 'light' ? t('theme.switchToDark') : t('theme.switchToLight')}
            >
              {theme === 'light' ? (
                <>
                  <MoonIcon size={14} />
                  <span>{t('theme.dark')}</span>
                </>
              ) : (
                <>
                  <SunIcon size={14} />
                  <span>{t('theme.light')}</span>
                </>
              )}
            </button>

            <button
              type="button"
              className="btn btn-sm mono"
              data-testid="locale-toggle"
              onClick={toggleLocale}
              title={t('locale.switchLabel')}
              aria-label={t('locale.switchLabel')}
            >
              {locale === 'zh-CN' ? <FlagCNIcon size={16} /> : <FlagUSIcon size={16} />}
              <span>{locale}</span>
            </button>

            <button
              type="button"
              className="btn btn-sm"
              data-testid="logout-button"
              onClick={handleLogout}
              disabled={loggingOut}
              title={t('topbar.signOut')}
              aria-label={t('topbar.signOut')}
            >
              <LogoutIcon size={14} />
            </button>
          </div>
        </header>

        <main className="va-content">{children}</main>
      </div>
    </div>
  );
}
