import { useLayoutEffect } from 'react';
import { useLocation } from 'react-router-dom';
import { observeNavigation } from '../../utils/latencyDiagnostics';

// Mounted before the route tree so the navigation record starts before page effects
// trigger their API reads. Search-only changes do not begin a new navigation.
export function LatencyRouteObserver() {
  const { pathname } = useLocation();
  useLayoutEffect(() => {
    observeNavigation(pathname);
  }, [pathname]);
  return null;
}
