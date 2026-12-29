import { createContext, useContext, useLayoutEffect } from 'react';

type Crumb = { label: string; problemCode: boolean };
export const ResourceCrumbContext = createContext<((value?: Crumb) => void) | null>(null);

// Only the authorized page supplies a label. Never resolve IDs or read router state here.
export function ResourceCrumb({ label, problemCode = false }: { label?: string | null; problemCode?: boolean }) {
  const setCrumb = useContext(ResourceCrumbContext);
  useLayoutEffect(() => {
    if (!label || !setCrumb) return;
    setCrumb({ label, problemCode });
    return () => setCrumb();
  }, [label, problemCode, setCrumb]);
  return null;
}
