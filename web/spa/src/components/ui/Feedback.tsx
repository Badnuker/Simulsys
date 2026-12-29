import { useEffect, useState } from 'react';
import { CheckIcon } from '../icons/Icons';
import { useLocale } from '../../contexts/LocaleContext';

export function Toast({ message }: { message: string }) {
  const [visible, setVisible] = useState(true);
  useEffect(() => {
    setVisible(true);
    const timeout = window.setTimeout(() => setVisible(false), 5000);
    return () => window.clearTimeout(timeout);
  }, [message]);
  return visible ? <div className="ui-toast" role="status"><CheckIcon size={17} />{message}</div> : null;
}

export function PersistentError({ message, onRetry, id }: {
  message: string | null;
  onRetry?: () => void;
  id?: string;
}) {
  const { t } = useLocale();
  if (!message) return null;
  return (
    <div className="alert alert-err ui-error" role="alert" id={id}>
      {message}
      {onRetry && <button type="button" className="btn btn-xs" onClick={onRetry}>{t('common.retry')}</button>}
    </div>
  );
}
