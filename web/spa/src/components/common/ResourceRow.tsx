import type { ComponentPropsWithoutRef, MouseEvent } from 'react';

const independentControl = 'a, button, input, select, textarea, label, summary, [contenteditable], [role="button"], [role="link"], [role="checkbox"], [role="menuitem"], [data-row-action]';

// Keep one native link in the tab order. Only delegate clicks on passive cells.
function followRowLink(event: MouseEvent<HTMLTableRowElement>) {
  const row = event.currentTarget;
  const target = event.target;
  if (event.defaultPrevented || event.button > 1 || !(target instanceof Element) ||
    target.closest('tr') !== row || target.closest(independentControl)) return;
  const selection = window.getSelection();
  if (selection && !selection.isCollapsed && selection.containsNode(row, true)) return;

  const link = row.querySelector<HTMLAnchorElement>('a[data-row-link]');
  if (!link) return;
  if (event.button === 1 || event.ctrlKey || event.metaKey || event.shiftKey) {
    event.preventDefault();
    window.open(link.href, '_blank', 'noopener');
  } else {
    link.click();
  }
}

export function ResourceRow({ className = '', ...props }: Omit<ComponentPropsWithoutRef<'tr'>, 'onClick' | 'onAuxClick'>) {
  return <tr {...props} className={`resource-row ${className}`} onClick={followRowLink} onAuxClick={followRowLink} />;
}
