import { Link } from 'react-router-dom';
import { useLocale } from '../contexts/LocaleContext';
import type { TranslationKey } from '../i18n';

interface WorkspacePlaceholderPageProps {
  titleKey: TranslationKey;
  groupKey: TranslationKey;
}

export function WorkspacePlaceholderPage({ titleKey, groupKey }: WorkspacePlaceholderPageProps) {
  const { t } = useLocale();

  return (
    <section className="card">
      <div className="card-head">
        <div>
          <div style={{ fontSize: '12px', color: 'var(--text-soft)', marginBottom: '2px' }}>
            {t(groupKey)}
          </div>
          <h1 style={{ margin: 0, fontSize: '18px', fontWeight: 700 }}>{t(titleKey)}</h1>
        </div>
        <Link to="/profile" className="btn btn-sm">
          {t('workspace.quickLinkProfile')}
        </Link>
      </div>
      <div className="card-pad">
        <p style={{ margin: 0, color: 'var(--text-muted)' }}>{t('workspace.shellReadyNotice')}</p>
      </div>
    </section>
  );
}
