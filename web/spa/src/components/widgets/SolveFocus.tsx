import { useEffect, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';

export function useSolveFocus(active: boolean) {
  const [focused, setFocused] = useState(false);
  useEffect(() => {
    if (!focused) return;
    if (!active) {
      setFocused(false);
      return;
    }
    // Let editors, native controls and the topmost overlay consume Escape first.
    function onEscape(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing || event.repeat) return;
      if (event.target instanceof Element && event.target.closest(
        'input, textarea, select, [contenteditable], [role="textbox"], [role="dialog"], [role="alertdialog"], [role="menu"]',
      )) return;
      setFocused(false);
    }
    window.addEventListener('keydown', onEscape);
    return () => window.removeEventListener('keydown', onEscape);
  }, [active, focused]);
  return { focused: active && focused, toggle: () => setFocused(value => !value) };
}

interface FocusControl {
  focused: boolean;
  toggle: () => void;
}

export function SolveFocus({ focused, toggle }: FocusControl) {
  const { t } = useLocale();
  return (
    <button type="button" className="btn btn-sm" onClick={toggle}>
      <svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true">
        <path d={focused ? 'M1 5h4V1m6 0v4h4m0 6h-4v4M5 15v-4H1' : 'M2 6V2h4m4 0h4v4m0 4v4h-4m-4 0H2v-4'} />
      </svg>
      {t(focused ? 'solveFocus.exit' : 'solveFocus.enter')}
    </button>
  );
}
