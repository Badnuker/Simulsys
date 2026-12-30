import { useRef, useState, type RefObject } from 'react';
import { ConfirmDialog } from '../ui/Dialog';

interface Props {
  label: string;
  warning?: string;
  disabled?: boolean;
  compact?: boolean;
  returnFocus?: RefObject<HTMLElement | null>;
  onApply: () => void;
}

export function RubricAction({ label, warning, disabled, compact, returnFocus, onApply }: Props) {
  const [open, setOpen] = useState(false);
  const focusAfterApply = useRef<HTMLElement>(null);
  return <>
    <button type="button" className={compact ? 'btn btn-xs' : 'btn btn-sm'} disabled={disabled}
      onClick={() => warning ? setOpen(true) : onApply()}>{label}</button>
    <ConfirmDialog open={open} title={label} description={warning} confirmLabel={label} returnFocus={focusAfterApply}
      onClose={() => setOpen(false)} onConfirm={() => {
        focusAfterApply.current = returnFocus?.current ?? null;
        setOpen(false);
        onApply();
      }} />
  </>;
}
