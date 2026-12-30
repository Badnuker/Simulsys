import { useMemo, useRef, useState, type Dispatch, type ReactNode, type SetStateAction } from 'react';
import type { AttachmentLimits } from '../../utils/answerFiles';
import { reviewScore, type ReviewScoreResult } from '../../utils/reviewValidation';
import { checkSubjectiveAnswer, type AnswerCheck } from '../../utils/subjectiveAnswer';
import { MockReview, type MockReviews } from './MockReview';
import {
  activeTrialFiles, checkTrialFiles, SubjectiveTrial, TrialResponse,
  type ActiveTrialFiles, type CheckedTrialFiles, type TrialAnswer,
} from './SubjectiveTrial';
import { formatBytes } from '../../utils/format';
import { useLocale } from '../../contexts/LocaleContext';
import { buildInitialMemberAnswer, descriptorKey } from '../../utils/groupSolving';
import { extractBlankIdsFromMarkdown, simulateObjectiveGrade, type SimulatedObjectiveGrade } from '../../utils/objectiveAuthoring';
import { ConfirmDialog } from '../ui/Dialog';
import { isObjectivePublicConfig } from '../../utils/objectiveProgress';
import { FillBlankStaticStem, getUnreferencedBlanks } from '../widgets/FillBlankInlineStem';
import { displayScore, ObjectiveGradeCard } from '../widgets/ObjectiveGradeCard';
import { ProblemGroupSolver } from '../widgets/ProblemGroupSolver';
import { SafeMarkdown } from '../widgets/SafeMarkdown';
import { memberImageSource, ProblemImageSource } from '../../contexts/ProblemImages';
import { PublicRubric } from '../widgets/PublicRubric';
import { isSubjectivePlugin } from '../../utils/pluginPresentation';
import { answerIdentity, type GroupPreview } from './useGroupPreview';

function ShuffleControls({ preview }: { preview: GroupPreview }) {
  const { t } = useLocale();
  const { shuffle, setShuffle } = preview;
  return (
    <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: '8px 14px', fontSize: '13px' }}>
      <label>
        <input type="checkbox" checked={shuffle.items} data-testid="preview-simulate-shuffle-items"
          onChange={(e) => setShuffle({ ...shuffle, items: e.target.checked })} />{' '}
        {t('problemGroup.previewSimulateShuffleItems')}
      </label>
      <label>
        <input type="checkbox" checked={shuffle.options} data-testid="preview-simulate-shuffle-options"
          onChange={(e) => setShuffle({ ...shuffle, options: e.target.checked })} />{' '}
        {t('problemGroup.previewSimulateShuffleOptions')}
      </label>
      {(shuffle.items || shuffle.options) && (
        <button type="button" className="btn btn-xs" data-testid="preview-reroll-shuffle-btn"
          onClick={() => setShuffle({ ...shuffle, seed: shuffle.seed + 1 })}>
          {t('problemGroup.previewRerollBtn')}
        </button>
      )}
    </div>
  );
}

interface PreviewProps {
  statementMd: string;
  preview: GroupPreview;
}

export function QuickGroupPreview({ statementMd, preview }: PreviewProps) {
  const { t } = useLocale();
  return (
    <section className="card card-pad" data-testid="group-preview-panel"
      style={{ display: 'grid', gap: '10px', minWidth: 0, overflowWrap: 'anywhere', fontSize: '13px' }}>
      <h3 style={{ margin: 0, fontSize: '14px', fontWeight: 700 }}>{t('problemGroup.previewTitle')}</h3>
      <ShuffleControls preview={preview} />
      {statementMd.trim() && (
        <div data-testid="preview-shared-material" style={{ minWidth: 0 }}>
          <strong style={{ color: 'var(--text-muted)' }}>{t('problemGroup.previewSharedPinned')}</strong>
          <SafeMarkdown content={statementMd} />
        </div>
      )}
      {!preview.questions.length ? t('problemGroup.emptyMembers') : (
        <div data-testid="preview-member-list" style={{ display: 'grid', gap: '8px', minWidth: 0 }}>
          {preview.questions.map((m, index) => {
            const config = m.public_problem_config;
            const obj = m.plugin_id === 'builtin.objective' && isObjectivePublicConfig(config) ? config : null;
            const blanks = obj?.kind === 'fill_blank' ? obj.blanks ?? [] : [];
            const ids = new Set(blanks.map((b) => b.blank_id));
            const missing = obj?.kind === 'fill_blank' ? extractBlankIdsFromMarkdown(m.statement_md).filter((id) => !ids.has(id)) : [];
            const selector = preview.quickIds[index];
            return (
              <div key={m.member_id} data-testid={`preview-member-${selector}`}
                style={{ padding: '8px 10px', borderRadius: '6px', border: '1px solid var(--border)', minWidth: 0 }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', gap: '6px', fontWeight: 600 }}>
                  <span>#{index + 1} {m.title}</span>
                  <span className="mono" style={{ color: 'var(--text-muted)' }}>{m.points}</span>
                </div>
                {obj?.kind === 'fill_blank' ? (
                  <>
                    <FillBlankStaticStem statementMd={m.statement_md}
                      blanks={missing.length ? [...blanks, ...missing.map((blank_id) => ({ blank_id }))] : blanks} />
                    {getUnreferencedBlanks(obj, m.statement_md).map((blank) => (
                      <span key={blank.blank_id} className="fb-static-slot">
                        <span className="fb-static-num">{blank.label || blanks.indexOf(blank) + 1}</span>
                        <span className="fb-static-line" />
                      </span>
                    ))}
                  </>
                ) : m.statement_md && <SafeMarkdown statement content={m.statement_md} problemImages={memberImageSource(m)} />}
                {obj?.options && (
                  <ol style={{ listStyle: 'none', padding: 0, margin: '6px 0 0' }} data-testid={`preview-options-${selector}`}>
                    {obj.options.map((opt, i) => (
                      <li key={opt.option_id} data-testid={`preview-option-${opt.option_id}`}
                        style={{ display: 'flex', gap: '6px', minWidth: 0 }}>
                        <span className="mono">{i < 26 ? String.fromCharCode(65 + i) : i + 1}.</span>
                        <SafeMarkdown content={opt.content_md} />
                      </li>
                    ))}
                  </ol>
                )}
                {obj?.kind === 'true_false' && <span>{t('problemGroup.previewTrueFalseFixed')}</span>}
                {isSubjectivePlugin(m.plugin_id) && <PublicRubric config={config} />}
                {preview.issues[m.member_id] && (
                  <div className="alert alert-warn">
                    {preview.issues[m.member_id]}{' '}
                    {preview.retryable.has(m.member_id) && (
                      <button type="button" className="btn btn-xs" onClick={() => preview.retry(m.member_id)}>
                        {t('common.retry')}
                      </button>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}

type Answer = Record<string, unknown>;

interface MemberTrial {
  identity: string;
  answer: TrialAnswer;
  revision: number;
  reviews: MockReviews;
}

export interface TrySession {
  responses: Map<string, { identity: string; value: Answer }>;
  trials: Map<string, MemberTrial>;
  flagged: string[];
}

interface GroupTryViewProps extends PreviewProps {
  title: string;
  grading: boolean;
  platform?: AttachmentLimits | null;
  initialMember?: string;
  onGrade: (grading: boolean) => void;
  session: TrySession;
  setSession: Dispatch<SetStateAction<TrySession>>;
  onClose: () => void;
}

export function GroupTryView({
  title, statementMd, preview, grading, platform, initialMember, onGrade, session, setSession, onClose,
}: GroupTryViewProps) {
  const { t } = useLocale();
  const { questions, descriptors, issues, references, gradeIssues } = preview;
  const { responses, trials } = session;
  const reviewCursor = useRef<string>(undefined);
  const [resetKey, setResetKey] = useState(0);
  const [clear, setClear] = useState<{ id?: string }>();
  const [target, setTarget] = useState(initialMember ? { id: initialMember, review: false } : undefined);
  const identities = useMemo(() => new Map(questions.map((m) => [m.member_id, answerIdentity(m)])), [questions]);
  const flagged = useMemo(() => session.flagged.filter(id => identities.has(id)), [session.flagged, identities]);
  // Subtract siblings only. SubjectiveTrial applies the member's own limits and
  // counts inline images against bytes, not the attachment count.
  const usage = useMemo(() => {
    const members = new Map<string, { active: ActiveTrialFiles; bytes: number }>();
    let count = 0;
    let total = 0;
    for (const m of questions) {
      const trial = trials.get(m.member_id);
      if (!trial || trial.identity !== identities.get(m.member_id)) continue;
      const active = activeTrialFiles(m.public_problem_config ?? {}, trial.answer);
      const bytes = active.files.reduce((sum, file) => sum + file.size, active.imageBytes);
      count += active.files.length;
      total += bytes;
      members.set(m.member_id, { active, bytes });
    }
    return { members, count, total };
  }, [questions, trials, identities]);
  const answers = useMemo(() => {
    const answers: Record<string, Answer> = Object.create(null);
    for (const m of questions) {
      if (isSubjectivePlugin(m.plugin_id)) continue;
      const response = responses.get(m.member_id);
      answers[m.member_id] = response?.identity === identities.get(m.member_id) && response
        ? response.value : buildInitialMemberAnswer(m, descriptors[descriptorKey(m.plugin_id, m.plugin_version)]);
    }
    return answers;
  }, [questions, identities, descriptors, responses]);
  const reset = useMemo(() => {
    const changed: number[] = [];
    for (const { member_id: id, ordinal } of questions) {
      const previous = responses.get(id) ?? trials.get(id);
      if (previous && previous.identity !== identities.get(id)) changed.push(ordinal);
    }
    return changed;
  }, [questions, identities, responses, trials]);
  const essays = useMemo(() => {
    const essays = new Map<string, {
      trial: MemberTrial; check: AnswerCheck; result?: ReviewScoreResult;
      platform?: AttachmentLimits | null; checkedFiles: CheckedTrialFiles;
    }>();
    for (const m of questions) {
      if (isSubjectivePlugin(m.plugin_id)) {
        const id = m.member_id;
        const identity = identities.get(id)!;
        const previous = trials.get(id);
        const trial: MemberTrial = previous?.identity === identity ? previous : { identity, answer: {}, revision: 0, reviews: {} };
        const own = usage.members.get(id);
        const available = platform && {
          count: Math.max(0, platform.count - usage.count + (own?.active.files.length ?? 0)),
          file_bytes: platform.file_bytes,
          total_bytes: Math.max(0, platform.total_bytes - usage.total + (own?.bytes ?? 0)),
        };
        const config = m.public_problem_config ?? {};
        const checkedFiles = checkTrialFiles({ config, value: trial.answer, platform: available }, t, own?.active);
        const check = checkSubjectiveAnswer(config, trial.answer.text, !!checkedFiles.files.length, checkedFiles.images);
        if (check.state === 'completed' && checkedFiles.invalid) check.state = 'partial';
        const rules = preview.manual.get(id);
        const review = rules?.mode && trial.reviews[rules.mode];
        const result = review && reviewScore(rules, 'initial_review', review.score);
        essays.set(id, { trial, check, result, platform: available, checkedFiles });
      }
    }
    return essays;
  }, [questions, identities, trials, preview.manual, platform, usage, t]);

  // Editing a mock mark or comment doesn't change any objective answer.
  const grades = useMemo(() => {
    const grades = new Map<string, SimulatedObjectiveGrade>();
    for (const [id, config] of references) {
      const grade = !issues[id] && simulateObjectiveGrade(config, answers[id]);
      if (grade) grades.set(id, grade);
    }
    return grades;
  }, [references, issues, answers]);
  const report = useMemo(() => {
    if (!grading) return null;
    let earned = 0;
    let possible = 0;
    let excluded = 0;
    const skipped: string[] = [];
    let pendingPoints = 0;
    const pending = new Set<string>();
    for (const m of questions) {
      const id = m.member_id;
      const essay = essays.get(id);
      const rules = preview.manual.get(id);
      if (essay && !issues[id] && rules?.mode) {
        const { trial, check, result } = essay;
        const review = trial.reviews[rules.mode];
        if (check.state !== 'pending') {
          if (result?.rate == null || review?.reviewedRevision !== trial.revision) {
            pending.add(id);
            pendingPoints += m.points;
            continue;
          }
          earned += result.rate * m.points;
        }
        possible += m.points;
        continue;
      }
      const grade = grades.get(id);
      if (!grade) {
        skipped.push(`#${m.ordinal} ${m.title}`);
        if (m.points > 0) excluded += m.points;
        continue;
      }
      earned += grade.rawScore;
      possible += m.points;
    }
    return { earned, possible, excluded, skipped, pending, pendingPoints, scored: questions.length - skipped.length - pending.size };
  }, [grading, questions, grades, issues, essays, preview.manual]);

  function close() {
    const retained: TrySession['responses'] = new Map();
    for (const [id, response] of responses) {
      if (response.identity === identities.get(id)) retained.set(id, response);
    }
    const active = new Map<string, MemberTrial>();
    for (const [id, trial] of trials) {
      if (trial.identity === identities.get(id)) active.set(id, trial);
    }
    setSession({ responses: retained, trials: active, flagged });
    onClose();
  }

  function feedback(id: string) {
    const grade = grades.get(id);
    if (grade) return <ObjectiveGradeCard {...grade} preview />;
    const reason = gradeIssues.get(id);
    if (!reason) return null;
    return (
      <div className="alert alert-warn">
        {t(reason)}{' '}
        {(reason === 'groupTry.loadReference' || reason === 'groupTry.loadRules') && (
          <button type="button" className="btn btn-xs" onClick={() => preview.retry(id)}>{t('common.retry')}</button>
        )}
      </div>
    );
  }

  function nextReview() {
    if (!report?.pending.size) return;
    const current = questions.findIndex(m => m.member_id === reviewCursor.current);
    for (let i = 1; i <= questions.length; i++) {
      const id = questions[(current + i) % questions.length].member_id;
      if (report.pending.has(id)) {
        reviewCursor.current = id;
        setTarget({ id, review: true });
        return;
      }
    }
  }

  function resetMember(id: string) {
    const next = { ...session, flagged: flagged.filter(member => member !== id) };
    if (trials.has(id)) {
      next.trials = new Map(trials);
      next.trials.delete(id);
    }
    if (responses.has(id)) {
      next.responses = new Map(responses);
      next.responses.delete(id);
    }
    setSession(next);
  }

  const previewAnswers = new Map<string, { check: AnswerCheck; content: ReactNode }>();
  for (const m of questions) {
    const id = m.member_id;
    const essay = essays.get(id);
    if (!essay || issues[id]) continue;
    const { trial, check, result } = essay;
    const rules = preview.manual.get(id);
    const mode = rules?.mode;
    const props = { config: m.public_problem_config ?? {}, value: trial.answer, platform: essay.platform, checkedFiles: essay.checkedFiles };
    const update = (change: Partial<MemberTrial>) => setSession(prev => ({
      ...prev, trials: new Map(prev.trials).set(id, { ...trial, ...change }),
    }));
    const content = <div className="rubric-editor" key={resetKey}
      onFocusCapture={() => { if (grading) reviewCursor.current = id; }}>
      {!grading ? <SubjectiveTrial {...props} statement={m.statement_md}
        onChange={answer => update({ answer, revision: trial.revision + 1 })} /> : <>
        <SafeMarkdown content={m.statement_md} />
        {!mode ? feedback(id) : check.state === 'pending' ? <strong>{t('groupTry.empty')}</strong> :
          <ProblemImageSource.Provider value={m.child_problem_revision_id ? `${memberImageSource(m)}?view=author` : memberImageSource(m)}>
            <MockReview grading={rules} points={m.points} result={result} revision={trial.revision}
              value={trial.reviews[mode]} onReset={() => update({ reviews: {} })}
              onChange={value => update({ reviews: { ...trial.reviews, [mode]: value } })}>
              <TrialResponse {...props} />
            </MockReview>
          </ProblemImageSource.Provider>}
      </>}
    </div>;
    previewAnswers.set(id, { check, content });
  }

  return (
    <div data-testid="group-try-view" style={{ display: 'flex', flexDirection: 'column', gap: '14px', minWidth: 0 }}>
      <header className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '8px' }}>
          <button type="button" className="btn btn-sm" data-testid="group-try-close" onClick={close}>{t('groupTry.close')}</button>
          <strong style={{ flex: '1 1 200px', overflowWrap: 'anywhere' }}>{title}</strong>
          <div className="obj-wb-segmented" role="group" aria-label={t('groupTry.open')}>
            <button type="button" aria-pressed={!grading} data-testid="group-try-solve" onClick={() => { setTarget(undefined); onGrade(false); }}>
              {t('groupTry.solve')}
            </button>
            <button type="button" aria-pressed={grading} data-testid="group-try-grade" onClick={() => {
              reviewCursor.current = undefined;
              setTarget(undefined);
              onGrade(true);
            }}>
              {t('groupTry.grade')}
            </button>
          </div>
          <button type="button" className="btn btn-sm" data-testid="group-try-clear" onClick={() => setClear({})}>
            {t('groupTry.clear')}
          </button>
          {clear && <ConfirmDialog open title={t(clear.id ? 'groupTry.resetMember' : 'groupTry.clear')}
            description={t(clear.id ? 'groupTry.memberRisk' : 'groupTry.clearRisk')}
            confirmLabel={t(clear.id ? 'groupTry.resetMember' : 'groupTry.clear')}
            onClose={() => setClear(undefined)} onConfirm={() => {
              setClear(undefined);
              if (clear.id) return resetMember(clear.id);
              setSession({ responses: new Map(), trials: new Map(), flagged: [] });
              setTarget(undefined);
              setResetKey(key => key + 1);
              onGrade(false);
            }} />}
        </div>
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: '10px' }}>
          <ShuffleControls preview={preview} />
          <span style={{ fontSize: '13px', color: 'var(--text-muted)' }}>{t('groupTry.sessionOnly')}</span>
        </div>
        {reset.length > 0 && (
          <div className="alert alert-warn" data-testid="group-try-reset" role="status">
            {t('groupTry.reset', { questions: reset.join(', ') })}
          </div>
        )}
        {report && (preview.loading ? <span role="status">{t('common.loading')}</span> : (
          <div role="status" style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px' }}>
            {report.scored ? (
              <>
                <strong data-testid="group-try-score">
                  {t(report.skipped.length || report.pending.size ? 'groupTry.score' : 'groupTry.totalScore')}: {displayScore(report.earned)} / {displayScore(report.possible)}
                </strong>
                <span>{t('groupTry.graded', { count: report.scored })}</span>
              </>
            ) : <strong>{t('groupTry.noScore')}</strong>}
            {report.pending.size > 0 && (
              <>
                <span className="badge badge-warn" data-testid="group-try-pending">
                  {t('groupTry.pending', { count: report.pending.size, points: displayScore(report.pendingPoints) })}
                </span>
                <button type="button" className="btn btn-sm" onClick={nextReview}>{t('groupTry.nextReview')}</button>
              </>
            )}
            {report.skipped.length > 0 && (
              <div data-testid="group-try-skipped" style={{ overflowWrap: 'anywhere', fontSize: '13px' }}>
                <span className="badge badge-warn">
                  {t('groupTry.skipped', { count: report.skipped.length, points: displayScore(report.excluded) })}
                </span>{' '}{report.skipped.join(' · ')}
              </div>
            )}
          </div>
        ))}
      </header>
      <ProblemGroupSolver
        preview
        resetKey={resetKey}
        title={title}
        statementMd={statementMd}
        members={questions}
        descriptors={descriptors}
        answersByMember={answers}
        flaggedMembers={flagged}
        submitting={false}
        readOnly={grading}
        previewIssues={issues}
        previewAnswers={previewAnswers}
        footerMeta={platform && essays.size ? t('groupSolving.fileLimits', { count: platform.count, total: formatBytes(platform.total_bytes) }) : undefined}
        previewTarget={preview.loading ? undefined : target}
        onResetMember={id => setClear({ id })}
        onRetryMember={preview.retry}
        canRetryMember={(id) => preview.retryable.has(id)}
        renderMemberFeedback={grading ? feedback : undefined}
        onMemberAnswerChange={(id, value) => setSession(prev => {
          const next = new Map(prev.responses);
          const identity = identities.get(id);
          if (identity && Object.keys(value).length) next.set(id, { value, identity });
          else next.delete(id);
          return { ...prev, responses: next };
        })}
        onToggleFlag={id => setSession({ ...session, flagged: flagged.includes(id) ? flagged.filter(v => v !== id) : [...flagged, id] })}
      />
    </div>
  );
}
