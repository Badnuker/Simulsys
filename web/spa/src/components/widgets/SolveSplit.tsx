import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { useSolvePreference } from '../../hooks/useSolvePreference';
import { PaneSeparator } from './PaneSeparator';
import { StatementScope } from './SafeMarkdown';

interface Props {
  heading: ReactNode;
  statement: ReactNode;
  actions: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
}

const defaultWidth = 46;

export function SolveSplit({ heading, statement, actions, children, footer }: Props) {
  const { t } = useLocale();
  const [saved, setWidth] = useSolvePreference('statementWidth');
  const workspace = useRef<HTMLDivElement>(null);
  const [space, setSpace] = useState<number>();
  useLayoutEffect(() => {
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(([entry]) => setSpace(entry.contentRect.width));
    observer.observe(workspace.current!);
    return () => observer.disconnect();
  }, []);

  // Reserve 360px for reading and 420px plus the grip for editing. Temporarily
  // constrain the rendered split without replacing a wider desktop's preference.
  const min = space ? Math.max(25, Math.ceil(36000 / space)) : 25;
  const max = space ? Math.min(75, Math.floor(100 - 44000 / space)) : 75;
  const stacked = min >= max;
  const percent = Number(saved);
  const preferred = percent >= 25 && percent <= 75 ? percent : defaultWidth;
  const width = Math.max(min, Math.min(max, preferred));
  return (
    <div ref={workspace} className="solve-split" data-testid="solve-layout-split"
      data-stacked={stacked || undefined}
      style={stacked ? undefined : { gridTemplateColumns: `${width}% 20px minmax(0, 1fr)` }}>
      <section className="card va-pane-locked">
        <div className="card-head">
          {heading}
          {!stacked && <button className="btn btn-xs solve-reset" type="button" onClick={() => setWidth(null)}>{t('solveSplit.reset')}</button>}
        </div>
        <div className="va-pane-body"><StatementScope.Provider value>{statement}</StatementScope.Provider></div>
      </section>
      {!stacked && <PaneSeparator label={t('solveSplit.resize')} width={width} min={min} max={max}
        onChange={(next, persist) => setWidth(String(next), persist)} onReset={() => setWidth(null)} />}
      <section className="card va-pane-locked solve-answer">
        <div className="card-head">
          <strong>{t('problems.answerAreaTitle')}</strong>
          {actions}
        </div>
        <div className="va-pane-body">{children}</div>
        {footer && <div className="va-pane-foot">{footer}</div>}
      </section>
    </div>
  );
}
