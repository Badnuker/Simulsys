import type { ReactNode } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { DisplayControls } from './DisplayControls';

export function AuthLayout({ children }: { children: ReactNode }) {
  const { t } = useLocale();
  return (
    <div className="auth-layout">
      <div className="auth-brand">
        <strong>{t('brand.title')}</strong>
        <span>{t('brand.subtitle')}</span>
      </div>
      <header className="va-tools"><DisplayControls /></header>
      <main>{children}</main>
    </div>
  );
}
