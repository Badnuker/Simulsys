import { Fragment, useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { useLocale } from '../../contexts/LocaleContext';
import type { GlobalRole } from '../../types/api';
import { ResourceRow } from '../common/ResourceRow';
import { SearchIcon } from '../icons/Icons';
import { Dialog, DialogClose } from '../ui/Dialog';
import { PersistentError } from '../ui/Feedback';
import { useCommands } from './useCommands';

interface Props {
  userId: string;
  role: GlobalRole;
}

export function CommandPalette(props: Props) {
  const { t } = useLocale();
  const [open, setOpen] = useState(false);
  useLayoutEffect(() => {
    function onShortcut(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.keyCode === 229 || event.repeat ||
        event.altKey || event.shiftKey || event.ctrlKey === event.metaKey || event.key.toLowerCase() !== 'k') return;
      if (event.target instanceof Element && event.target.closest(
        'input, textarea, select, [contenteditable], [role="textbox"], [role="combobox"], .cm-editor, .monaco-editor',
      )) return;
      if (document.querySelector('[role="dialog"], [role="alertdialog"], [role="menu"], dialog[open]')) return;
      event.preventDefault();
      setOpen(true);
    }
    window.addEventListener('keydown', onShortcut);
    return () => window.removeEventListener('keydown', onShortcut);
  }, []);
  return <>
    <button type="button" className="va-tool command-trigger" aria-label={t('commands.title')}
      aria-haspopup="dialog" aria-keyshortcuts="Control+k Meta+k" onClick={() => setOpen(true)}>
      <SearchIcon /><span>{t('commands.title')}</span>
      <kbd>{navigator.platform.startsWith('Mac') ? '⌘ K' : 'Ctrl K'}</kbd>
    </button>
    <Dialog open={open} title={t('commands.title')} onClose={() => setOpen(false)}>
      {open && <CommandSearch {...props} onClose={() => setOpen(false)} />}
    </Dialog>
  </>;
}

function CommandSearch({ userId, role, onClose }: Props & { onClose: () => void }) {
  const { t } = useLocale();
  const id = useId();
  const [input, setInput] = useState('');
  const [selected, select] = useState(0);
  const field = useRef<HTMLInputElement>(null);
  const active = useRef<HTMLAnchorElement>(null);
  const { commands, loading, error, retry } = useCommands(userId, role, input.trim());
  const index = Math.min(selected, commands.length - 1);
  useEffect(() => {
    active.current?.scrollIntoView?.({ block: 'nearest' });
  }, [index, input]);

  return <div className="commands">
    <div className="command-search">
      <SearchIcon />
      <input ref={field} role="combobox" autoComplete="off" aria-label={t('commands.search')} placeholder={t('commands.search')}
        aria-controls={id} aria-autocomplete="list" aria-expanded="true"
        aria-activedescendant={index >= 0 ? id + index : undefined} value={input}
        onChange={event => { setInput(event.target.value); select(0); }}
        onKeyDown={event => {
          if (event.nativeEvent.isComposing || event.keyCode === 229 || event.altKey || event.ctrlKey ||
            event.metaKey || event.shiftKey || !commands.length) return;
          if (event.key === 'Enter') {
            event.preventDefault();
            active.current?.click();
          } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault();
            select((index + (event.key === 'ArrowDown' ? 1 : -1) + commands.length) % commands.length);
          }
        }} />
      <DialogClose type="button" className="btn btn-xs" aria-label={t('common.dismiss')}>Esc</DialogClose>
    </div>
    <div id={id} role="listbox" aria-label={t('commands.title')} aria-busy={loading}>
      <table role="presentation"><tbody role="presentation">
        {commands.map((item, i) => (
          <Fragment key={item.to}>
            {commands[i - 1]?.group !== item.group && <tr role="presentation">
              <td role="presentation" className="command-group">{t(item.group)}</td>
            </tr>}
            <ResourceRow role="presentation"><td role="presentation">
              <Link data-row-link role="option" to={item.to} id={id + i} tabIndex={-1}
                ref={i === index ? active : undefined} aria-selected={i === index}
                onPointerMove={() => select(i)} onClick={event => {
                  if (!(event.ctrlKey || event.metaKey || event.altKey || event.shiftKey)) onClose();
                }}>
                {item.code && <span className="mono">{item.code}</span>}
                <span>{item.label}</span>
                {item.detail && <small>{t(item.detail)}</small>}
              </Link>
            </td></ResourceRow>
          </Fragment>
        ))}
      </tbody></table>
    </div>
    <PersistentError message={error ? t('common.unknownError') : null} onRetry={() => {
      field.current?.focus();
      retry();
    }} />
    {(loading || (!commands.length && !error)) && <div role="status">{t(loading ? 'common.loading' : 'commands.empty')}</div>}
  </div>;
}
