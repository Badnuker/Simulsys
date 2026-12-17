import { useMemo, useState } from 'react';
import type { AttachmentUploadContext } from '../../api/submissions';
import { useLocale } from '../../contexts/LocaleContext';
import type {
  AnswerAttachment,
  GroupRevisionMemberPublicView,
  PluginUIDescriptor,
} from '../../types/api';
import {
  descriptorKey,
  isHeavyOrCustomSlotMember,
  isMemberAnswered,
  isPureObjectiveGroup,
} from '../../utils/groupSolving';
import { AnswerInputSlot } from '../plugin/AnswerInputSlot';
import { hasInlineFillBlanks } from './FillBlankInlineStem';
import { SafeMarkdown } from './SafeMarkdown';

export interface ProblemGroupSolverProps {
  title: string;
  statementMd: string;
  members: GroupRevisionMemberPublicView[];
  descriptors: Record<string, PluginUIDescriptor | null>;
  answersByMember: Record<string, Record<string, unknown>>;
  attachments: AnswerAttachment[];
  flaggedMembers: string[];
  onMemberAnswerChange: (memberId: string, next: Record<string, unknown>) => void;
  onAttachmentsChange: (next: AnswerAttachment[]) => void;
  onToggleFlag: (memberId: string) => void;
  onSubmitGroup: () => void;
  submitting: boolean;
  readOnly?: boolean;
  draftSavedLocally?: boolean;
  submitError?: string | null;
  uploadContext?: AttachmentUploadContext;
  footerMeta?: string;
}

export function ProblemGroupSolver({
  title,
  statementMd,
  members,
  descriptors,
  answersByMember,
  attachments,
  flaggedMembers,
  onMemberAnswerChange,
  onAttachmentsChange,
  onToggleFlag,
  onSubmitGroup,
  submitting,
  readOnly = false,
  draftSavedLocally = false,
  submitError = null,
  uploadContext,
  footerMeta,
}: ProblemGroupSolverProps) {
  const { t } = useLocale();
  const [expandedHeavy, setExpandedHeavy] = useState<Record<string, boolean>>({});
  const [confirmOpen, setConfirmOpen] = useState(false);

  const pureObjective = useMemo(() => isPureObjectiveGroup(members), [members]);
  const flaggedSet = useMemo(() => new Set(flaggedMembers), [flaggedMembers]);

  const memberStatus = useMemo(
    () =>
      members.map((m, idx) => {
        const desc = descriptors[descriptorKey(m.plugin_id, m.plugin_version)] ?? null;
        const answered = isMemberAnswered(m, answersByMember[m.member_id], desc);
        const heavy = isHeavyOrCustomSlotMember(m, desc);
        return {
          member: m,
          index: idx,
          descriptor: desc,
          answered,
          heavy,
          flagged: flaggedSet.has(m.member_id),
        };
      }),
    [members, descriptors, answersByMember, flaggedSet],
  );

  const answeredCount = memberStatus.filter((s) => s.answered).length;
  const unansweredList = memberStatus.filter((s) => !s.answered);
  const totalPoints = useMemo(
    () => members.reduce((acc, m) => acc + (m.points || 0), 0),
    [members],
  );

  function scrollToMember(memberId: string, heavy: boolean) {
    if (heavy) {
      setExpandedHeavy((prev) => ({ ...prev, [memberId]: true }));
    }
    const el = document.getElementById(`group-member-${memberId}`);
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
  }

  function handleRequestSubmit() {
    if (readOnly || submitting) return;
    if (unansweredList.length > 0) {
      setConfirmOpen(true);
      return;
    }
    onSubmitGroup();
  }

  function handleConfirmSubmit() {
    setConfirmOpen(false);
    onSubmitGroup();
  }

  const confirmModal = confirmOpen ? (
    <div
      data-testid="group-unanswered-confirm-modal"
      role="dialog"
      aria-modal="true"
      style={{
        position: 'fixed',
        inset: 0,
        zIndex: 1000,
        background: 'rgba(15, 23, 42, 0.45)',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        padding: '16px',
      }}
    >
      <div className="card card-pad" style={{ maxWidth: '480px', width: '100%', display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <strong style={{ fontSize: '16px' }}>{t('groupSolving.unansweredTitle')}</strong>
        <p style={{ margin: 0, fontSize: '13.5px', color: 'var(--text-soft)' }}>
          {t('groupSolving.unansweredDescription', { count: unansweredList.length })}
        </p>
        <ul style={{ margin: 0, paddingLeft: '18px', maxHeight: '180px', overflowY: 'auto', fontSize: '13px' }}>
          {unansweredList.map(({ member, index }) => (
            <li key={member.member_id}>
              #{index + 1} {member.title} ({member.points} pts)
            </li>
          ))}
        </ul>
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px', marginTop: '4px' }}>
          <button
            type="button"
            className="btn btn-sm"
            data-testid="group-cancel-submit-btn"
            onClick={() => setConfirmOpen(false)}
          >
            {t('groupSolving.continueEditing')}
          </button>
          <button
            type="button"
            className="btn btn-sm btn-primary"
            data-testid="group-confirm-submit-btn"
            disabled={submitting}
            onClick={handleConfirmSubmit}
          >
            {t('groupSolving.confirmSubmitAnyway')}
          </button>
        </div>
      </div>
    </div>
  ) : null;

  if (pureObjective) {
    return (
      <div
        className="va-grid-sheet"
        data-testid="group-solver-pure-objective"
        style={{ alignItems: 'start' }}
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: '14px', minWidth: 0 }}>
          {statementMd.trim() && (
            <section className="card" data-testid="group-shared-material">
              <div className="card-head">
                <strong>{title}</strong>
                <span className="badge mono">{totalPoints} pts</span>
              </div>
              <div className="card-pad">
                <SafeMarkdown content={statementMd} />
              </div>
            </section>
          )}

          {memberStatus.map(({ member, index, descriptor, answered, flagged }) => (
            <section
              key={member.member_id}
              id={`group-member-${member.member_id}`}
              data-testid={`group-member-card-${member.member_id}`}
              className="card"
              style={{
                borderColor: flagged ? 'var(--warn)' : undefined,
              }}
            >
              <div className="card-head">
                <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                  <span className={`badge mono${answered ? ' badge-ok' : ''}`}>
                    #{index + 1}
                  </span>
                  <strong>{member.title}</strong>
                  <span className="badge mono">{member.points} pts</span>
                </div>
                <button
                  type="button"
                  className={`btn btn-xs${flagged ? ' btn-primary' : ''}`}
                  data-testid={`flag-member-${member.member_id}`}
                  onClick={() => onToggleFlag(member.member_id)}
                >
                  {flagged ? t('groupSolving.flaggedLabel') : t('groupSolving.flagUncertain')}
                </button>
              </div>
              <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
                {member.statement_md &&
                  !hasInlineFillBlanks(member.public_problem_config, member.statement_md) && (
                    <SafeMarkdown content={member.statement_md} />
                  )}
                <AnswerInputSlot
                  descriptor={descriptor}
                  publicProblemConfig={member.public_problem_config}
                  statementMd={member.statement_md}
                  value={answersByMember[member.member_id] ?? {}}
                  attachments={attachments}
                  onChange={(next) => onMemberAnswerChange(member.member_id, next)}
                  onAttachmentsChange={onAttachmentsChange}
                  readOnly={readOnly}
                  uploadContext={uploadContext}
                />
              </div>
            </section>
          ))}
        </div>

        <aside
          className="card"
          data-testid="group-answer-sheet"
          style={{ position: 'sticky', top: '16px' }}
        >
          <div className="card-head">
            <strong>{t('problems.answerSheetTitle')}</strong>
            {draftSavedLocally && (
              <span className="badge" data-testid="local-draft-saved-badge">
                {t('problems.draftSavedLocally')}
              </span>
            )}
          </div>
          <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: '13px' }}>
              <span className="mono" data-testid="group-answer-sheet-progress">
                {answeredCount} / {members.length}
              </span>
              {flaggedMembers.length > 0 && (
                <span className="badge badge-warn mono" data-testid="group-flagged-count">
                  {t('groupSolving.flaggedCount', { count: flaggedMembers.length })}
                </span>
              )}
            </div>

            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(auto-fill, minmax(40px, 1fr))',
                gap: '6px',
              }}
            >
              {memberStatus.map(({ member, index, answered, flagged }) => (
                <button
                  key={member.member_id}
                  type="button"
                  data-testid={`answer-sheet-btn-${member.member_id}`}
                  className={`btn btn-xs mono${answered ? ' btn-primary' : ''}`}
                  style={{
                    borderColor: flagged ? 'var(--warn)' : undefined,
                    borderWidth: flagged ? '2px' : undefined,
                  }}
                  onClick={() => scrollToMember(member.member_id, false)}
                >
                  {index + 1}
                </button>
              ))}
            </div>

            {submitError && (
              <div className="alert alert-err" role="alert">
                {submitError}
              </div>
            )}

            {footerMeta && (
              <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                {footerMeta}
              </div>
            )}

            <button
              type="button"
              className="btn btn-primary"
              data-testid="group-submit-btn"
              disabled={readOnly || submitting}
              onClick={handleRequestSubmit}
            >
              {submitting ? t('problems.submitting') : t('groupSolving.submitGroup')}
            </button>
          </div>
        </aside>

        {confirmModal}
      </div>
    );
  }

  // Heterogeneous Problem Group: pinned shared material + member navigation sidebar + contiguous lightweight / lazy heavy slots.
  return (
    <div
      data-testid="group-solver-heterogeneous"
      style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}
    >
      {statementMd.trim() && (
        <section className="card" data-testid="group-shared-material">
          <div className="card-head">
            <strong>{t('groupSolving.sharedMaterialTitle')}</strong>
            <span className="badge mono">{totalPoints} pts</span>
          </div>
          <div className="card-pad">
            <SafeMarkdown content={statementMd} />
          </div>
        </section>
      )}

      <div
        style={{
          display: 'grid',
          gridTemplateColumns: 'minmax(240px, 280px) minmax(0, 1fr)',
          gap: '14px',
          alignItems: 'start',
        }}
      >
        <aside
          className="card"
          data-testid="group-member-nav"
          style={{ position: 'sticky', top: '16px' }}
        >
          <div className="card-head">
            <strong>{t('groupSolving.memberNavTitle')}</strong>
            <span className="mono" data-testid="group-answer-sheet-progress" style={{ fontSize: '12.5px' }}>
              {answeredCount} / {members.length}
            </span>
          </div>
          <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
            {draftSavedLocally && (
              <span className="badge" data-testid="local-draft-saved-badge">
                {t('problems.draftSavedLocally')}
              </span>
            )}
            {memberStatus.map(({ member, index, descriptor, answered, heavy, flagged }) => (
              <button
                key={member.member_id}
                type="button"
                data-testid={`member-nav-btn-${member.member_id}`}
                className="btn btn-sm"
                style={{
                  justifyContent: 'space-between',
                  textAlign: 'left',
                  width: '100%',
                  borderColor: flagged ? 'var(--warn)' : answered ? 'var(--ok)' : undefined,
                }}
                onClick={() => scrollToMember(member.member_id, heavy)}
              >
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  #{index + 1} {member.title}
                </span>
                <span style={{ display: 'flex', alignItems: 'center', gap: '4px', flexShrink: 0 }}>
                  <span className="badge mono" style={{ fontSize: '11px' }}>
                    {descriptor?.display_name || member.plugin_id}
                  </span>
                  <span className="badge mono" style={{ fontSize: '11px' }}>
                    {member.points}p
                  </span>
                </span>
              </button>
            ))}

            {submitError && (
              <div className="alert alert-err" role="alert">
                {submitError}
              </div>
            )}

            {footerMeta && (
              <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                {footerMeta}
              </div>
            )}

            <button
              type="button"
              className="btn btn-primary"
              data-testid="group-submit-btn"
              disabled={readOnly || submitting}
              onClick={handleRequestSubmit}
            >
              {submitting ? t('problems.submitting') : t('groupSolving.submitGroup')}
            </button>
          </div>
        </aside>

        <div style={{ display: 'flex', flexDirection: 'column', gap: '14px', minWidth: 0 }}>
          {memberStatus.map(({ member, index, descriptor, answered, heavy, flagged }) => {
            const isExpanded = !heavy || Boolean(expandedHeavy[member.member_id]);
            return (
              <section
                key={member.member_id}
                id={`group-member-${member.member_id}`}
                data-testid={`group-member-section-${member.member_id}`}
                className="card"
                style={{ borderColor: flagged ? 'var(--warn)' : undefined }}
              >
                <div className="card-head">
                  <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                    <span className={`badge mono${answered ? ' badge-ok' : ''}`}>
                      #{index + 1}
                    </span>
                    <strong>{member.title}</strong>
                    <span className="badge mono">
                      {descriptor?.display_name || member.plugin_id}
                    </span>
                    <span className="badge mono">{member.points} pts</span>
                  </div>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                    <button
                      type="button"
                      className={`btn btn-xs${flagged ? ' btn-primary' : ''}`}
                      data-testid={`flag-member-${member.member_id}`}
                      onClick={() => onToggleFlag(member.member_id)}
                    >
                      {flagged ? t('groupSolving.flaggedLabel') : t('groupSolving.flagUncertain')}
                    </button>
                    {heavy && (
                      <button
                        type="button"
                        className="btn btn-xs"
                        data-testid={`toggle-member-${member.member_id}`}
                        onClick={() =>
                          setExpandedHeavy((prev) => ({
                            ...prev,
                            [member.member_id]: !prev[member.member_id],
                          }))
                        }
                      >
                        {isExpanded
                          ? t('groupSolving.collapseWorkspace')
                          : t('groupSolving.expandWorkspace')}
                      </button>
                    )}
                  </div>
                </div>
                {isExpanded ? (
                  <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
                    {member.statement_md &&
                      !hasInlineFillBlanks(member.public_problem_config, member.statement_md) && (
                        <SafeMarkdown content={member.statement_md} />
                      )}
                    <AnswerInputSlot
                      descriptor={descriptor}
                      publicProblemConfig={member.public_problem_config}
                      statementMd={member.statement_md}
                      value={answersByMember[member.member_id] ?? {}}
                      attachments={attachments}
                      onChange={(next) => onMemberAnswerChange(member.member_id, next)}
                      onAttachmentsChange={onAttachmentsChange}
                      readOnly={readOnly}
                      uploadContext={uploadContext}
                    />
                  </div>
                ) : (
                  <div
                    className="card-pad"
                    data-testid={`member-collapsed-hint-${member.member_id}`}
                    style={{ fontSize: '13px', color: 'var(--text-soft)' }}
                  >
                    {t('groupSolving.lazyWorkspaceHint')}
                  </div>
                )}
              </section>
            );
          })}
        </div>
      </div>

      {confirmModal}
    </div>
  );
}
