import { useEffect, useState } from 'react';
import { getAuthConfig } from '../api/auth';

export function useRegistration() {
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (failed) return;
    let active = true;
    getAuthConfig().then(config => {
      if (active) setEnabled(config.self_registration_enabled);
    }).catch(() => { if (active) setFailed(true); });
    return () => { active = false; };
  }, [failed]);
  return { enabled, failed, retry: () => setFailed(false), disable: () => setEnabled(false) };
}
