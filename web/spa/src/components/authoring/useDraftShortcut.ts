import { useEffect, useRef } from 'react';
import { matchesPageShortcut } from '../../utils/pageShortcut';

export function useDraftShortcut(enabled: boolean, save: () => void) {
  const current = useRef(save);
  current.current = save;
  useEffect(() => {
    if (!enabled) return;
    function onKeyDown(event: KeyboardEvent) {
      if (!matchesPageShortcut(event, 's')) return;
      event.preventDefault();
      if (!event.repeat) current.current();
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [enabled]);
}
