import * as Modal from '@radix-ui/react-dialog';
import { createContext, useContext, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import { useBlocker } from 'react-router-dom';
import { useLocale } from '../../contexts/LocaleContext';
import { PersistentError } from './Feedback';

interface DialogProps {
  open: boolean;
  onClose: () => void;
  title: string;
  description?: string;
  busy?: boolean;
  dirty?: boolean;
  returnFocus?: RefObject<HTMLElement | null>;
  children: ReactNode;
}

export const DialogClose = Modal.Close;

export function Dialog(props: DialogProps) {
  return <Surface {...props} />;
}

export function Sheet(props: DialogProps) {
  return <Surface {...props} sheet />;
}

function Surface({ open, onClose, title, description, busy, dirty, returnFocus, children, alert, sheet }:
  DialogProps & { alert?: boolean; sheet?: boolean }) {
  const opener = useRef<HTMLElement | null>(null);
  const [discard, setDiscard] = useState(false);
  useUnsavedChanges(open && !!(dirty || busy), onClose, busy);
  function requestClose() {
    if (busy) return;
    if (dirty) setDiscard(true);
    else onClose();
  }
  return (
    <Modal.Root open={open} onOpenChange={next => { if (!next) requestClose(); }}>
      <Modal.Portal>
        <Modal.Overlay className="ui-overlay" />
        <Modal.Content className={sheet ? 'ui-dialog ui-sheet' : 'ui-dialog'} aria-busy={busy}
          role={alert ? 'alertdialog' : 'dialog'}
          onPointerDownOutside={event => { if (alert || busy) event.preventDefault(); }}
          onEscapeKeyDown={event => { if (event.isComposing || busy) event.preventDefault(); }}
          {...(!description && { 'aria-describedby': undefined })}
          onOpenAutoFocus={() => {
            opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
          }}
          onCloseAutoFocus={event => {
            event.preventDefault();
            (returnFocus?.current ?? opener.current)?.focus({ preventScroll: true });
          }}>
          <Modal.Title>{title}</Modal.Title>
          {description && <Modal.Description>{description}</Modal.Description>}
          {children}
          {discard && <DiscardDialog onCancel={() => setDiscard(false)} onDiscard={() => {
            setDiscard(false);
            onClose();
          }} />}
        </Modal.Content>
      </Modal.Portal>
    </Modal.Root>
  );
}

interface ConfirmProps extends Omit<DialogProps, 'children' | 'dirty'> {
  confirmLabel: string;
  onConfirm: () => void;
  error?: string | null;
}

export function ConfirmDialog({ confirmLabel, onConfirm, error, ...props }: ConfirmProps) {
  const { t } = useLocale();
  return (
    <Surface {...props} alert>
      <PersistentError message={error ?? null} />
      <div className="ui-actions">
        <button type="button" className="btn" disabled={props.busy} onClick={props.onClose}>
          {t('common.cancel')}
        </button>
        <button type="button" className="btn btn-danger" disabled={props.busy} onClick={onConfirm}>
          {confirmLabel}
        </button>
      </div>
    </Surface>
  );
}

function DiscardDialog({ onCancel, onDiscard }: { onCancel: () => void; onDiscard: () => void }) {
  const { t } = useLocale();
  return <ConfirmDialog open onClose={onCancel} onConfirm={onDiscard} title={t('account.discardTitle')}
    description={t('account.discardHint')} confirmLabel={t('account.discard')} />;
}

interface Guard {
  busy?: boolean;
  discard?: () => void;
}

const Guards = createContext<((guard: Guard) => () => void) | null>(null);

// React Router supports one blocker per router. Register all dirty surfaces with it.
export function UnsavedChangesProvider({ children }: { children: ReactNode }) {
  const [active, setActive] = useState(false);
  const [guards] = useState(() => new Set<Guard>());
  const [register] = useState(() => (guard: Guard) => {
    guards.add(guard);
    setActive(true);
    return () => {
      guards.delete(guard);
      if (!guards.size) setActive(false);
    };
  });
  return (
    <Guards.Provider value={register}>
      {children}
      {active && <NavigationGuard guards={guards} />}
    </Guards.Provider>
  );
}

function NavigationGuard({ guards }: { guards: Set<Guard> }) {
  const blocker = useBlocker(() => guards.size > 0);
  const blocked = blocker.state === 'blocked';
  const busy = blocked && Array.from(guards).some(guard => guard.busy);
  useLayoutEffect(() => {
    if (busy && blocker.state === 'blocked') blocker.reset();
  }, [busy, blocker]);
  if (!blocked || busy) return null;
  return <DiscardDialog onCancel={blocker.reset} onDiscard={() => {
    guards.forEach(guard => guard.discard?.());
    blocker.proceed();
  }} />;
}

export function useUnsavedChanges(dirty: boolean, discard?: () => void, busy?: boolean) {
  const register = useContext(Guards);
  useLayoutEffect(() => {
    if (!dirty) return;
    const unregister = register?.({ discard, busy });
    function warn(event: BeforeUnloadEvent) {
      event.preventDefault();
      event.returnValue = true;
    }
    window.addEventListener('beforeunload', warn);
    return () => {
      unregister?.();
      window.removeEventListener('beforeunload', warn);
    };
  }, [register, dirty, discard, busy]);
}
