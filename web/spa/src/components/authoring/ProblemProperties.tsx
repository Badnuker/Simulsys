import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { ConfirmDialog, useUnsavedChanges } from '../ui/Dialog';

interface Properties {
  slug: string;
  visibility: 'private' | 'public';
}

export function ProblemProperties({ slug, visibility, onSlugChange, onVisibilityChange, onDirtyChange, children }: Properties & {
  onSlugChange: (next: string) => void;
  onVisibilityChange: (next: Properties['visibility']) => void;
  onDirtyChange?: (dirty: boolean) => void;
  children?: () => ReactNode;
}) {
  const { t } = useLocale();
  const id = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const discardFocus = useRef<HTMLElement>(null);
  const panel = useRef<HTMLFormElement>(null);
  const [pending, setPending] = useState<Partial<Properties>>();
  const [discard, setDiscard] = useState(false);
  const open = !!pending;
  const code = pending?.slug ?? slug;
  const access = pending?.visibility ?? visibility;
  const dirty = code !== slug || access !== visibility;
  useUnsavedChanges(dirty, () => setPending(undefined));
  useLayoutEffect(() => {
    if (!dirty || !onDirtyChange) return;
    onDirtyChange(true);
    return () => onDirtyChange(false);
  }, [dirty, onDirtyChange]);
  useLayoutEffect(() => {
    if (open) panel.current?.scrollIntoView?.({ block: 'nearest' });
  }, [open]);

  function close() {
    setDiscard(false);
    setPending(undefined);
    trigger.current?.focus();
  }
  function requestClose() {
    if (!dirty) return close();
    discardFocus.current = null;
    setDiscard(true);
  }
  function handleEscape(event: KeyboardEvent) {
    if (event.key !== 'Escape' || !open) return;
    event.stopPropagation();
    if (discard || event.nativeEvent.isComposing || event.defaultPrevented) return;
    event.preventDefault();
    requestClose();
  }

  return <>
    <button ref={trigger} id={`${id}-trigger`} type="button" className="btn problem-properties-trigger"
      aria-expanded={open} aria-controls={open ? id : undefined} onKeyDown={handleEscape}
      onClick={() => open ? requestClose() : setPending({})}>
      {t('authoring.properties')}
    </button>
    {open && <form ref={panel} id={id} className="problem-properties" aria-labelledby={`${id}-trigger`}
      onKeyDown={handleEscape} onSubmit={event => {
        event.preventDefault();
        onSlugChange(code.trim());
        onVisibilityChange(access);
        close();
      }}>
      <div className="problem-properties-fields">
        <label>{t('authoring.fieldSlug')}
          <input autoFocus className="input mono" value={code} placeholder={t('authoring.fieldSlugPlaceholder')}
            onChange={e => setPending({ ...pending, slug: e.target.value })} />
        </label>
        <label>{t('authoring.fieldVisibility')}
          <select className="input" value={access}
            onChange={e => setPending({ ...pending, visibility: e.target.value === 'public' ? 'public' : 'private' })}>
            <option value="private">{t('problems.visibilityPrivate')}</option>
            <option value="public">{t('problems.visibilityPublic')}</option>
          </select>
        </label>
      </div>
      {children?.()}
      <div className="ui-actions">
        <button type="button" className="btn btn-sm" onClick={requestClose}>{t('common.cancel')}</button>
        <button type="submit" className="btn btn-sm btn-primary">{t('authoring.apply')}</button>
      </div>
      {discard && <ConfirmDialog open title={t('account.discardTitle')} description={t('account.discardHint')}
        confirmLabel={t('account.discard')} returnFocus={discardFocus} onClose={() => setDiscard(false)} onConfirm={() => {
          // The original control is removed when the changes are discarded.
          discardFocus.current = trigger.current;
          close();
        }} />}
    </form>}
  </>;
}
