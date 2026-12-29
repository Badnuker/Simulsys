import { SolveMenu } from '../components/widgets/SolveMenu';
import { PersistentError } from '../components/ui/Feedback';
import { useLocale } from '../contexts/LocaleContext';
import type { SolveWorkspace } from './useSolveWorkspace';

interface Props {
  workspace: SolveWorkspace;
  assessment?: boolean;
  onSubmit: () => void;
}

export function SolveActions({ workspace, assessment, onSubmit }: Props) {
  const { t } = useLocale();
  const { revision, answerProps, ready, submitting, canSubmit } = workspace;
  const atomic = ready && revision.problem_kind !== 'group';
  return (
    <>
      {workspace.saveState === 'failed' && <PersistentError message={t('solveFocus.saveFailed')} onRetry={workspace.saveDraft} />}
      {atomic && workspace.saveState === 'saved' && (
        <span role="status" className="catalog-meta" data-testid="local-draft-saved-badge">{t('problems.draftSavedLocally')}</span>
      )}
      {atomic && !answerProps.readOnly && <SolveMenu onClear={workspace.clear} revision={revision.revision_no} />}
      {atomic && (
        <button type="button" className="btn btn-sm btn-primary" disabled={!canSubmit}
          data-testid={assessment ? 'assessment-submit-btn' : 'submit-answer-button'} onClick={onSubmit}>
          {t(submitting ? 'problems.submitting' : 'problems.submitAnswer')}
        </button>
      )}
    </>
  );
}
