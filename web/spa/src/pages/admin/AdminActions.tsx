import { useRef, useState, type RefObject } from 'react';
import { ConfirmDialog } from '../../components/ui/Dialog';
import { Toast } from '../../components/ui/Feedback';
import { useLocale } from '../../contexts/LocaleContext';

interface AdminAction {
  title: string;
  description: string;
  confirmLabel: string;
  run: () => Promise<string>;
  returnFocus?: RefObject<HTMLElement | null>;
}

export function useAdminActions() {
  const { t } = useLocale();
  const [action, setAction] = useState<AdminAction | null>(null);
  const focusAfterSuccess = useRef<HTMLElement | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [success, setSuccess] = useState({ id: 0, message: '' });

  function notify(message: string) {
    setSuccess(prev => ({ id: prev.id + 1, message }));
  }

  function confirm(next: AdminAction) {
    focusAfterSuccess.current = null;
    setAction(next);
  }

  function close() {
    setAction(null);
    setError(null);
  }

  async function submit() {
    if (!action) return;
    setBusy(true);
    setError(null);
    try {
      notify(await action.run());
      focusAfterSuccess.current = action.returnFocus?.current ?? null;
      close();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusy(false);
    }
  }

  const feedback = <>
    {success.message && <Toast key={success.id} message={success.message} />}
    {action && <ConfirmDialog open title={action.title} description={action.description}
      confirmLabel={action.confirmLabel} returnFocus={focusAfterSuccess} onClose={close}
      busy={busy} error={error} onConfirm={submit} />}
  </>;
  return { confirm, notify, feedback };
}
