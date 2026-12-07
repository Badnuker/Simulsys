import type { ReactNode } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { useTheme } from '../../contexts/ThemeContext';
import { FlagCNIcon, FlagUSIcon, MoonIcon, SunIcon } from '../icons/Icons';

export function AuthLayout({ children }: { children: ReactNode }) {
  const { locale, toggleLocale, t } = useLocale();
  const { theme, toggleTheme } = useTheme();

  return (
    <div
      style={{
        minHeight: '100vh',
        display: 'flex',
        flexDirection: 'column',
        background: 'var(--bg)',
      }}
    >
      <header
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          padding: '14px 24px',
          borderBottom: '1px solid var(--border)',
          background: 'var(--surface)',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'baseline', gap: '10px' }}>
          <strong style={{ fontSize: '17px' }}>{t('brand.title')}</strong>
          <span style={{ fontSize: '13px', color: 'var(--text-soft)' }}>{t('brand.subtitle')}</span>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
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
        </div>
      </header>

      <main
        style={{
          flex: 1,
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'center',
          padding: '28px 20px',
        }}
      >
        <div style={{ width: '100%', maxWidth: '460px' }}>{children}</div>
      </main>
    </div>
  );
}
