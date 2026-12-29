import { useRef, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { ConfirmDialog } from '../ui/Dialog';
import { Menu, MenuItem } from '../ui/Menu';

interface Props {
  onClear: () => void;
  revision?: number;
  member?: { id: string; number: number };
}

export function SolveMenu({ onClear, revision, member }: Props) {
  const { t } = useLocale();
  const trigger = useRef<HTMLButtonElement>(null);
  const [confirm, setConfirm] = useState(false);
  const label = member ? t('solveFocus.memberMore', { number: member.number }) : t('solveFocus.more');
  return (
    <>
      <Menu label={revision && t('solveFocus.revision', { number: revision })} trigger={
        <button type="button" className="btn btn-sm" ref={trigger} aria-label={label} title={label}
          data-testid={member ? 'more-member-' + member.id : 'more-answer'}>
          <svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
            <circle cx="3" cy="8" r="1.5" /><circle cx="8" cy="8" r="1.5" /><circle cx="13" cy="8" r="1.5" />
          </svg>
        </button>
      }>
        <MenuItem danger onSelect={() => setConfirm(true)}>{t('answerControl.clear')}</MenuItem>
      </Menu>
      <ConfirmDialog open={confirm} returnFocus={trigger} title={t('answerControl.clear')}
        description={member ? t('solveFocus.clearMember', { number: member.number }) : t('solveFocus.clear')}
        confirmLabel={t('answerControl.clear')} onClose={() => setConfirm(false)}
        onConfirm={() => { setConfirm(false); onClear(); }} />
    </>
  );
}
