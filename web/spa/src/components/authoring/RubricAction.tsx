import { useState } from 'react';
import { ConfirmDialog } from '../ui/Dialog';

interface Props {
  label: string;
  warning?: string;
  disabled?: boolean;
  compact?: boolean;
  onApply: () => void;
}

export function RubricAction({ label, warning, disabled, compact, onApply }: Props) {
  const [open, setOpen] = useState(false);
  return <>
    <button type="button" className={compact ? 'btn btn-xs' : 'btn btn-sm'} disabled={disabled}
      onClick={() => warning ? setOpen(true) : onApply()}>{label}</button>
    <ConfirmDialog open={open} title={label} description={warning} confirmLabel={label}
      onClose={() => setOpen(false)} onConfirm={() => {
        setOpen(false);
        onApply();
      }} />
  </>;
}
