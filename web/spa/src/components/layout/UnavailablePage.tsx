import { Link } from 'react-router-dom';
import { useLocale } from '../../contexts/LocaleContext';

export function UnavailablePage({ retry }: { retry?: () => void }) {
  const { t } = useLocale();
  return (
    <section className="card card-pad" role="alert">
      <h1 className="page-title">{t('common.accessDeniedTitle')}</h1>
      <p>{t(retry ? 'common.unknownError' : 'common.accessDeniedBody')}</p>
      {retry && <button className="btn btn-sm" onClick={retry}>{t('common.retry')}</button>}
      <Link className="btn btn-sm btn-primary" to="/" replace>{t('common.returnHome')}</Link>
    </section>
  );
}
