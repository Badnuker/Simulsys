import { useEffect } from 'react';
import { useSearchParams } from 'react-router-dom';

// Consume the command once, before a dirty form can block navigation.
export function useCreateShortcut(ready: boolean, open: () => void) {
  const [params, setParams] = useSearchParams();
  useEffect(() => {
    if (!ready || params.get('create') !== '1') return;
    const remaining = new URLSearchParams(params);
    remaining.delete('create');
    setParams(remaining, { replace: true });
    open();
  }, [ready, params, setParams, open]);
}
