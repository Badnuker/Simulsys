import { useContext, useEffect, useId, useMemo, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { memberImageSource, ProblemImageSource } from '../../contexts/ProblemImages';
import type { AttachmentUploadContext } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type { AnswerAttachment, GroupRevisionMemberPublicView, PluginUIDescriptor } from '../../types/api';
import { useFileLimits } from '../../utils/answerFiles';
import type { AnswerCheck } from '../../utils/subjectiveAnswer';
import { formatBytes } from '../../utils/format';
import { isAnswerReady } from '../../utils/answerReadiness';
import {
  buildInitialMemberAnswer,
  descriptorKey,
  isHeavyOrCustomSlotMember,
  isPureObjectiveGroup,
  memberAnswerProgress,
} from '../../utils/groupSolving';
import type { SchemaValidationError } from '../../utils/jsonSchemaValidator';
import { deriveDefaultTitleFromMarkdown } from '../../utils/objectiveAuthoring';
import { isObjectivePublicConfig } from '../../utils/objectiveProgress';
import { resolvePluginPresentation } from '../../utils/pluginPresentation';
import { PluginTypeIcon } from '../common/PluginTypeBadge';
import { AnswerInputSlot } from '../plugin/AnswerInputSlot';
import { FillBlankStaticStem } from './FillBlankInlineStem';
import { SafeMarkdown } from './SafeMarkdown';
import { SolveMenu } from './SolveMenu';
import { Dialog, DialogClose } from '../ui/Dialog';
import { SolveConstraints } from './SolveConstraints';
import { solveStatement } from '../../utils/solveStatement';

export interface ProblemGroupSolverProps {
  sheetHost?: HTMLElement | null;
  parentOrdinal?: number;
  title: string;
  statementMd: string;
  members: GroupRevisionMemberPublicView[];
  descriptors: Record<string, PluginUIDescriptor | null>;
  answersByMember: Record<string, Record<string, unknown>>;
  flaggedMembers: string[];
  onMemberAnswerChange: (memberId: string, next: Record<string, unknown>) => void;
  onToggleFlag: (memberId: string) => void;
  onRetryMember?: (memberId: string) => void;
  canRetryMember?: (memberId: string) => boolean;
  files?: Record<string, AnswerAttachment[]>;
  onAttachmentsChange?: (id: string, next: AnswerAttachment[]) => void;
  onSubmitGroup?: () => void;
  submitting?: boolean;
  readOnly?: boolean;
  draftSavedLocally?: boolean;
  submitError?: string | null;
  practice?: boolean;
  invalidAnswer?: SchemaValidationError;
  uploadContext?: AttachmentUploadContext;
  footerMeta?: string;
  preview?: boolean;
  resetKey?: number;
  previewIssues?: Record<string, string>;
  previewAnswers?: ReadonlyMap<string, { check: AnswerCheck; content: ReactNode }>;
  previewTarget?: { id: string; review: boolean };
  onResetMember?: (memberId: string) => void;
  renderMemberFeedback?: (memberId: string) => ReactNode;
}

const noFiles: AnswerAttachment[] = [];

const kindLabels = {
  single_choice: 'authoring.objective.kindSingleChoice',
  multi_choice: 'authoring.objective.kindMultiChoice',
  true_false: 'authoring.objective.kindTrueFalse',
  fill_blank: 'authoring.objective.kindFillBlank',
} as const;

export function ProblemGroupSolver({
  title, statementMd, members, descriptors, answersByMember, flaggedMembers,
  onMemberAnswerChange, onToggleFlag, onRetryMember, canRetryMember, files, onAttachmentsChange,
  onSubmitGroup, submitting = false, readOnly = false, draftSavedLocally, submitError,
  practice = false, invalidAnswer,
  uploadContext, footerMeta, preview = false, resetKey = 0, previewIssues, previewAnswers, renderMemberFeedback,
  previewTarget, onResetMember, sheetHost, parentOrdinal,
}: ProblemGroupSolverProps) {
  const { t } = useLocale();
  const instance = useId();
  const groupImages = useContext(ProblemImageSource);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [clears, setClears] = useState<Record<string, number>>({});
  const [uploading, setUploading] = useState<Record<string, boolean>>({});
  const [confirmOpen, setConfirmOpen] = useState(false);
  const pure = isPureObjectiveGroup(members);
  const locked = readOnly || submitting;
  const questions = useMemo(() => members.map((member, i) => {
    const { plugin_id, plugin_version, public_problem_config: config, statement_md: stem, member_id: id } = member;
    const descriptor = descriptors[descriptorKey(plugin_id, plugin_version)] ?? null;
    const plugin = resolvePluginPresentation(plugin_id, undefined, t);
    const objective = plugin.iconKind === 'objective' && isObjectivePublicConfig(config);
    const label = objective ? t(kindLabels[config.kind])
      : plugin.isThirdParty ? descriptor?.display_name || plugin.label : plugin.label;
    const number = parentOrdinal == null ? String(i + 1) : `#${parentOrdinal}.${i + 1}`;
    const issue = previewIssues?.[id] || (!isAnswerReady(plugin_id, descriptor, config, stem)
      ? t('groupSolving.memberLoadFailed', { number }) : null);
    return {
      member, id, descriptor, label, issue, number, icon: plugin.iconKind,
      heavy: !issue && isHeavyOrCustomSlotMember(member, descriptor),
      showTitle: !objective || !stem?.trim() || (member.title.trim() !== deriveDefaultTitleFromMarkdown(stem)
        && member.title.trim() !== stem.trim()),
    };
  }), [members, descriptors, previewIssues, parentOrdinal, t]);

  const limits = useFileLimits(!preview && !!uploadContext && questions.some(q => q.descriptor?.ui_schema?.answer_input?.attachments_widget === 'attachment_uploader'));
  const flagged = useMemo(() => new Set(flaggedMembers), [flaggedMembers]);
  const rows = questions.map((q) => {
    const trial = previewAnswers?.get(q.id);
    const progress = q.issue ? null : trial ? { text: trial.check, answered: trial.check.state === 'pending' ? 0 : 1, total: 1 }
      : memberAnswerProgress(q.member, answersByMember[q.id], q.descriptor, !!files?.[q.id]?.length);
    const state = progress?.text?.state ?? (!progress ? 'failed' : !progress.answered ? 'pending'
      : progress.answered < progress.total ? 'partial' : 'completed');
    const status = progress?.text?.issue ? [t(`groupSolving.${state}`), t(progress.text.issue), progress.text.fileIssue && t(progress.text.fileIssue)].filter(Boolean).join(' · ')
      : progress && !progress.text && state === 'partial' ? `${t('groupSolving.partial')} ${progress.answered} / ${progress.total}`
        : t(`groupSolving.${state}`);
    return { ...q, trial, state, status, text: progress?.text, flagged: flagged.has(q.id) };
  });
  const unfinished = rows.filter((row) => row.state !== 'completed');
  const completed = rows.length - unfinished.length;
  const totalPoints = members.reduce((sum, m) => sum + m.points, 0);
  const blocked = locked || !rows.length || unfinished.some((row) => row.issue !== null);

  function jump(id: string, heavy: boolean) {
    if (heavy) setExpanded((prev) => ({ ...prev, [id]: true }));
    document.getElementById(`${instance}-${id}`)?.scrollIntoView?.({ behavior: 'smooth', block: 'start' });
  }

  useEffect(() => {
    if (!previewTarget) return;
    const { id, review } = previewTarget;
    const section = document.getElementById(`${instance}-${id}`);
    if (!section) return;
    if (!review) setExpanded(prev => ({ ...prev, [id]: true }));
    const field = review && section.querySelector<HTMLElement>('[data-review-issue], [role="alert"] button');
    (field || section).focus({ preventScroll: true });
    (field || section).scrollIntoView?.({ block: field ? 'center' : 'start' });
  }, [previewTarget, instance]);

  function submit(confirmed: boolean) {
    if (blocked || preview || !onSubmitGroup) return;
    if (!confirmed && unfinished.length > 0 && !(practice && unfinished.some(row => row.text?.issue))) {
      setConfirmOpen(true);
      return;
    }
    setConfirmOpen(false);
    onSubmitGroup();
  }

  if (!rows.length) {
    return (
      <div role="alert" className="alert alert-err">
        {t('groupSolving.emptyGroup')}{' '}
        {onRetryMember && <button className="btn btn-sm" type="button" onClick={() => onRetryMember('')}>{t('common.retry')}</button>}
      </div>
    );
  }

  const memberIndex = (
    <nav className="group-index" aria-label={t('groupSolving.memberNavTitle')}>
      {rows.map(({ id, number, member, state, flagged, heavy, status, icon, label }) => {
        const name = `${number} ${member.title} · ${label} · ${status}${flagged ? ` · ${t('groupSolving.flagged')}` : ''}`;
        return (
          <button key={id} type="button" data-testid={`${pure ? 'answer-sheet-btn' : 'member-nav-btn'}-${id}`}
            title={name} aria-label={name} className="group-index-item" data-state={state} data-flagged={flagged}
            onClick={() => jump(id, heavy)}>
            <span className="mono">{number}</span>
            {parentOrdinal == null && !pure && <>
              <span className="group-index-title">{member.title}</span>
              <span className="group-index-meta"><PluginTypeIcon kind={icon} />{label} · {member.points} {t('problems.pointsUnit')}</span>
            </>}
          </button>
        );
      })}
    </nav>
  );
  const sheet = (
    <aside className="card group-sheet" data-testid={pure ? 'group-answer-sheet' : 'group-member-nav'}>
      <div className="group-sheet-heading">
        <h2>{t(pure ? 'groupSolving.sheet' : 'groupSolving.memberNavTitle')}</h2>
        <span className="mono" data-testid="group-answer-sheet-progress" aria-live="polite">{completed} / {rows.length}</span>
      </div>
      <progress value={completed} max={rows.length} aria-label={t('groupSolving.completed')} />
      <p className="group-muted">{t('groupSolving.summary', { count: rows.length, points: Number(totalPoints.toFixed(4)) })}</p>
      {memberIndex}
      <div className="group-legend">
        <span data-state="completed">{t('groupSolving.completed')}</span>
        <span data-state="pending">{t('groupSolving.pending')}</span>
        {rows.some((row) => row.state === 'partial') && <span data-state="partial">{t('groupSolving.partial')}</span>}
        {rows.some((row) => row.issue) && <span data-state="failed">{t('groupSolving.failed')}</span>}
        {flagged.size > 0 && <span data-flagged="true" data-testid="group-flagged-count">{t('groupSolving.flaggedCount', { count: flagged.size })}</span>}
      </div>
      {limits && <p className="group-muted">{t('groupSolving.fileLimits', { count: limits.count, total: formatBytes(limits.total_bytes) })}</p>}
      {footerMeta && <p className="group-muted">{footerMeta}</p>}
      {submitError && <div className="alert alert-err" role="alert">{submitError}</div>}
      {!preview && sheetHost === undefined && (
        <button type="button" className="btn btn-primary" data-testid="group-submit-btn"
          disabled={blocked || !onSubmitGroup} onClick={() => submit(false)}>
          {t(submitting ? 'problems.submitting' : 'groupSolving.submitGroup')}
        </button>
      )}
      {draftSavedLocally && <p className="group-muted group-saved" data-testid="local-draft-saved-badge">{t('problems.draftSavedLocally')}</p>}
    </aside>
  );

  return (
    <div className="group-paper" data-testid={pure ? 'group-solver-pure-objective' : 'group-solver-heterogeneous'}>
      <div className={`group-layout${pure ? '' : ' mixed'}`}>
        <div className="group-body">
          {statementMd.trim() && (
            <section className="card card-pad group-material" data-testid="group-shared-material">
              <h2>{t('groupSolving.sharedMaterialTitle')}</h2>
              <SafeMarkdown content={statementMd} />
            </section>
          )}
          <div className="card group-questions" aria-label={title}>
            {rows.map(({ member, id, descriptor, label, issue, number, heavy, showTitle, state, status, flagged, trial }) => {
              const open = !heavy || !!expanded[id];
              const feedback = !issue && open ? renderMemberFeedback?.(id) : null;
              const config = member.public_problem_config;
              function clear() {
                setClears(prev => ({ ...prev, [id]: (prev[id] ?? 0) + 1 }));
                onAttachmentsChange?.(id, []);
                onMemberAnswerChange(id, descriptor?.ui_schema?.answer_input?.widget === 'markdown_editor'
                  ? { text: '' } : buildInitialMemberAnswer(member, descriptor));
              }
              return (
                <section className="group-question" key={id} id={`${instance}-${id}`}
                  tabIndex={preview ? -1 : undefined}
                  data-testid={`${pure ? 'group-member-card' : 'group-member-section'}-${id}`}>
                  <header className="group-question-head">
                    <span className="group-question-no">{number}{parentOrdinal == null && '.'}</span>
                    <strong className="group-kind">{label}</strong>
                    <span className="group-weight">{member.points} {t('problems.pointsUnit')}</span>
                    {state === 'partial' && <span className="badge badge-warn" data-testid={`group-member-progress-${id}`}>{status}</span>}
                    <div className="group-actions">
                      {onResetMember && (trial || readOnly) && (
                        <button type="button" className="btn btn-xs" onClick={() => {
                          setClears(prev => ({ ...prev, [id]: (prev[id] ?? 0) + 1 }));
                          onResetMember(id);
                        }}>{t('groupTry.resetMember')}</button>
                      )}
                      {!issue && !trial && feedback == null && !locked && (!preview ? (
                        <SolveMenu onClear={clear} member={{ id, number }} />
                      ) : (state !== 'pending' || uploading[id]) && (
                        <button type="button" className="btn btn-xs" data-testid={`clear-member-${id}`} onClick={clear}>
                          {t('groupSolving.clear')}
                        </button>
                      ))}
                      <button type="button" className="btn btn-xs group-flag" data-testid={`flag-member-${id}`}
                        aria-pressed={flagged} disabled={locked} onClick={() => onToggleFlag(id)}>
                        <svg width="14" height="14" viewBox="0 0 16 16" fill={flagged ? 'currentColor' : 'none'} stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
                          <path d="M3 15V2m0 1c4-4 6 2 11-1v7c-5 3-7-3-11 1Z" />
                        </svg>
                        {t(flagged ? 'groupSolving.flaggedLabel' : 'groupSolving.flagUncertain')}
                      </button>
                      {heavy && (
                        <button type="button" className="btn btn-xs" data-testid={`toggle-member-${id}`} aria-expanded={open}
                          onClick={() => setExpanded((prev) => ({ ...prev, [id]: !open }))}>
                          {t(open ? 'groupSolving.collapseWorkspace' : 'groupSolving.expandWorkspace')}
                        </button>
                      )}
                    </div>
                  </header>
                  <ProblemImageSource.Provider value={memberImageSource(member, groupImages)}>
                    <div className="group-question-body">
                      {showTitle && <h3>{member.title}</h3>}
                      {!preview && open && !issue && <SolveConstraints config={config} />}
                      {issue ? (
                        <div className="alert alert-err group-load-error" role="alert">
                          {issue}
                          {onRetryMember && (canRetryMember?.(id) ?? true) && (
                            <button type="button" className="btn btn-sm" data-testid={`retry-member-${id}`} onClick={() => onRetryMember(id)}>
                              {t('common.retry')}
                            </button>
                          )}
                        </div>
                      ) : !open ? null : trial ? <div key={clears[id] ?? 0}>{trial.content}</div> : feedback != null ? (
                        <>
                          {isObjectivePublicConfig(config) && config.kind === 'fill_blank'
                            ? <FillBlankStaticStem statementMd={member.statement_md} blanks={config.blanks ?? []} />
                            : <SafeMarkdown statement content={member.statement_md} />}
                          {feedback}
                        </>
                      ) : (
                        <AnswerInputSlot key={clears[id] ?? 0} descriptor={descriptor} publicProblemConfig={config}
                          statementMd={showTitle && !preview ? solveStatement(member.title, member.statement_md) : member.statement_md}
                          resetKey={resetKey + (clears[id] ?? 0)}
                          showStatement embedded preview={preview} value={answersByMember[id] ?? {}}
                          errors={invalidAnswer && invalidAnswer.path === `/${id}/${invalidAnswer.field}` ? [invalidAnswer] : undefined}
                          attachments={files?.[id] ?? noFiles} onChange={(answer) => onMemberAnswerChange(id, answer)}
                          onAttachmentsChange={onAttachmentsChange && (next => onAttachmentsChange(id, next))} readOnly={locked}
                          uploadContext={uploadContext && {
                            ...uploadContext, memberId: id,
                            onUploading: busy => {
                              setUploading(active => ({ ...active, [id]: busy }));
                              uploadContext.onUploading?.(busy);
                            },
                            otherUploads: () => members.flatMap(({ member_id }) => member_id === id ? [] : [
                              ...(files?.[member_id] ?? []).map(file => file.reference_id),
                              ...Object.keys(answersByMember[member_id]?.inline_images ?? {}),
                            ]),
                          }} />
                      )}
                    </div>
                  </ProblemImageSource.Provider>
                </section>
              );
            })}
          </div>
        </div>
        {sheetHost === undefined ? sheet : sheetHost && createPortal(<>
          {memberIndex}
          {limits && <p className="group-muted">{t('groupSolving.fileLimits', { count: limits.count, total: formatBytes(limits.total_bytes) })}</p>}
          {footerMeta}
          {submitError && <div className="alert alert-err" role="alert">{submitError}</div>}
          {draftSavedLocally && <p className="group-muted group-saved" data-testid="local-draft-saved-badge">{t('problems.draftSavedLocally')}</p>}
        </>, sheetHost)}
      </div>
      {confirmOpen && !blocked && (
        <Dialog open onClose={() => setConfirmOpen(false)} title={t('groupSolving.unansweredTitle')}>
          <div data-testid="group-unanswered-confirm-modal">
            <p>{t('groupSolving.unansweredDescription', { count: unfinished.length })}</p>
            <ul>
              {unfinished.map(({ member, id, number, status }) => (
                <li key={id}>{number}{parentOrdinal == null && '.'} {member.title} — {status} ({member.points} {t('problems.pointsUnit')})</li>
              ))}
            </ul>
            <div className="ui-actions">
              <DialogClose type="button" className="btn btn-sm" data-testid="group-cancel-submit-btn">
                {t('groupSolving.continueEditing')}
              </DialogClose>
              <button type="button" className="btn btn-sm btn-primary" data-testid="group-confirm-submit-btn" onClick={() => submit(true)}>
                {t('groupSolving.confirmSubmitAnyway')}
              </button>
            </div>
          </div>
        </Dialog>
      )}
    </div>
  );
}
