import { useState } from 'react';
import { useOptionalAuth } from '../contexts/AuthContext';

// Preferences are not answers. Never write them to a draft or a shared anonymous key.
export function useSolvePreference(name: 'statementWidth' | 'wrapCode') {
  const userId = useOptionalAuth()?.user?.id;
  const key = userId && `simulsys.solve.${name}:user:${userId}`;
  const [value, setValue] = useState(() => {
    try {
      return key ? localStorage.getItem(key) : null;
    } catch {
      return null;
    }
  });

  function update(next: string | null, persist = true) {
    setValue(next);
    if (!key || !persist) return;
    try {
      if (next === null) localStorage.removeItem(key);
      else localStorage.setItem(key, next);
    } catch {
      // A blocked or full store must not prevent resizing or editing this page.
    }
  }
  return [value, update] as const;
}
