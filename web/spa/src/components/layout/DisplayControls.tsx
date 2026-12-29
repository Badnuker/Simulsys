import { useLocale } from '../../contexts/LocaleContext';
import { useTheme } from '../../contexts/ThemeContext';
import { MoonIcon, SunIcon } from '../icons/Icons';

export function DisplayControls() {
  const { locale, toggleLocale, t } = useLocale();
  const { theme, toggleTheme } = useTheme();
  const themeLabel = theme === 'light' ? t('theme.switchToDark') : t('theme.switchToLight');
  return (
    <>
      <button type="button" className="va-tool" data-testid="theme-toggle" onClick={toggleTheme}
        title={themeLabel} aria-label={themeLabel}>
        {theme === 'light' ? <MoonIcon size={17} /> : <SunIcon size={17} />}
      </button>
      <button type="button" className="va-tool" data-testid="locale-toggle" onClick={toggleLocale}
        title={t('locale.switchLabel')} aria-label={t('locale.switchLabel')}>
        <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor"
          strokeWidth="1.7" strokeLinecap="round" aria-hidden="true">
          <circle cx="12" cy="12" r="9.5" />
          <ellipse cx="12" cy="12" rx="4" ry="9.5" />
          <path d="M2.5 12h19" />
        </svg>
        <span>{locale === 'zh-CN' ? '中文' : 'EN'}</span>
      </button>
    </>
  );
}
