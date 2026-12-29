import { useEffect, useReducer, useState } from 'react';
import { ApiError } from '../../api/client';
import { useLocale } from '../../contexts/LocaleContext';

// Only the latest request for the active filter may publish a result.
export function useAdminQuery<T>(load: () => Promise<T>, { retainSnapshot = false } = {}) {
  const { t } = useLocale();
  const [revision, refresh] = useReducer(n => n + 1, 0);
  const [result, setResult] = useState<{
    load: typeof load;
    revision: number;
    data?: T;
    error?: unknown;
  }>();
  useEffect(() => {
    let active = true;
    load().then(
      data => { if (active) setResult({ load, revision, data }); },
      error => {
        if (!active) return;
        const retain = retainSnapshot && !(error instanceof ApiError && [401, 403].includes(error.status));
        setResult(prev => ({ load, revision, error, data: retain && prev?.load === load ? prev.data : undefined }));
      },
    );
    return () => { active = false; };
  }, [load, revision, retainSnapshot]);

  const current = result?.load === load ? result : undefined;
  return {
    data: current?.data,
    loading: current?.revision !== revision,
    error: current && 'error' in current
      ? current.error instanceof Error ? current.error.message : t('common.unknownError')
      : null,
    refresh,
  };
}
