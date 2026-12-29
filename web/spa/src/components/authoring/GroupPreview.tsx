import { useMemo, useState } from 'react';
import { useLocale } from '../../contexts/LocaleContext';
import { buildInitialMemberAnswer, descriptorKey } from '../../utils/groupSolving';
import { extractBlankIdsFromMarkdown, simulateObjectiveGrade, type SimulatedObjectiveGrade } from '../../utils/objectiveAuthoring';
import { isObjectivePublicConfig } from '../../utils/objectiveProgress';
import { FillBlankStaticStem, getUnreferencedBlanks } from '../widgets/FillBlankInlineStem';
import { displayScore, ObjectiveGradeCard } from '../widgets/ObjectiveGradeCard';
import { ProblemGroupSolver } from '../widgets/ProblemGroupSolver';
import { SafeMarkdown } from '../widgets/SafeMarkdown';
import { memberImageSource } from '../../contexts/ProblemImages';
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
                ) : m.statement_md && <SafeMarkdown content={m.statement_md} problemImages={memberImageSource(m)} />}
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

export interface TrySession {
  responses: Map<string, { identity: string; value: Answer }>;
  flagged: string[];
}

interface GroupTryViewProps extends PreviewProps {
  title: string;
  grading: boolean;
  onGrade: (grading: boolean) => void;
  saved: TrySession;
  onClose: (session: TrySession) => void;
}

export function GroupTryView({ title, statementMd, preview, grading, onGrade, saved, onClose }: GroupTryViewProps) {
  const { t } = useLocale();
  const { questions, descriptors, issues, references, gradeIssues } = preview;
  const [responses, setResponses] = useState(saved.responses);
  const [resetKey, setResetKey] = useState(0);
  const [flagged, setFlagged] = useState(() => saved.flagged.filter((id) => questions.some((m) => m.member_id === id)));
  const identities = useMemo(() => new Map(questions.map((m) => [m.member_id, answerIdentity(m)])), [questions]);
  const { answers, reset } = useMemo(() => {
    const answers: Record<string, Answer> = Object.create(null);
    const reset: number[] = [];
    for (const m of questions) {
      const response = responses.get(m.member_id);
      if (response && response.identity === identities.get(m.member_id)) {
        answers[m.member_id] = response.value;
      } else {
        if (response) reset.push(m.ordinal);
        answers[m.member_id] = buildInitialMemberAnswer(m, descriptors[descriptorKey(m.plugin_id, m.plugin_version)]);
      }
    }
    return { answers, reset };
  }, [questions, identities, descriptors, responses]);

  const report = useMemo(() => {
    if (!grading) return null;
    const grades = new Map<string, SimulatedObjectiveGrade>();
    let earned = 0;
    let possible = 0;
    let excluded = 0;
    for (const m of questions) {
      const config = references.get(m.member_id);
      const grade = config && !issues[m.member_id] && simulateObjectiveGrade(config, answers[m.member_id]);
      if (!grade) {
        excluded += Math.max(0, m.points);
        continue;
      }
      grades.set(m.member_id, grade);
      earned += grade.rawScore;
      possible += m.points;
    }
    return { grades, earned, possible, excluded, skipped: questions.length - grades.size };
  }, [grading, questions, references, issues, answers]);

  function close() {
    const retained: TrySession['responses'] = new Map();
    for (const [id, response] of responses) {
      if (response.identity === identities.get(id)) retained.set(id, response);
    }
    onClose({ responses: retained, flagged });
  }

  function feedback(id: string) {
    const grade = report?.grades.get(id);
    if (grade) return <ObjectiveGradeCard {...grade} preview />;
    const reason = gradeIssues.get(id);
    if (!reason) return null;
    return (
      <div className="alert alert-warn">
        {t(reason)}{' '}
        {reason === 'groupTry.loadReference' && (
          <button type="button" className="btn btn-xs" onClick={() => preview.retry(id)}>{t('common.retry')}</button>
        )}
      </div>
    );
  }

  return (
    <div data-testid="group-try-view" style={{ display: 'flex', flexDirection: 'column', gap: '14px', minWidth: 0 }}>
      <header className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '8px' }}>
          <button type="button" className="btn btn-sm" data-testid="group-try-close" onClick={close}>{t('groupTry.close')}</button>
          <strong style={{ flex: '1 1 200px', overflowWrap: 'anywhere' }}>{title}</strong>
          <div className="obj-wb-segmented" role="group" aria-label={t('groupTry.open')}>
            <button type="button" aria-pressed={!grading} data-testid="group-try-solve" onClick={() => onGrade(false)}>
              {t('groupTry.solve')}
            </button>
            <button type="button" aria-pressed={grading} data-testid="group-try-grade" onClick={() => onGrade(true)}>
              {t('groupTry.grade')}
            </button>
          </div>
          <button type="button" className="btn btn-sm" data-testid="group-try-clear" onClick={() => {
            setResponses(new Map());
            setResetKey((key) => key + 1);
            onGrade(false);
          }}>{t('groupTry.clear')}</button>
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
            {report.grades.size ? (
              <>
                <strong data-testid="group-try-score">
                  {t(report.skipped ? 'groupTry.score' : 'groupTry.totalScore')}: {displayScore(report.earned)} / {displayScore(report.possible)}
                </strong>
                <span>{t('groupTry.graded', { count: report.grades.size })}</span>
              </>
            ) : <strong>{t('groupTry.noScore')}</strong>}
            {report.skipped > 0 && (
              <span className="badge badge-warn" data-testid="group-try-skipped">
                {t('groupTry.skipped', { count: report.skipped, points: displayScore(report.excluded) })}
              </span>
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
        onRetryMember={preview.retry}
        canRetryMember={(id) => preview.retryable.has(id)}
        renderMemberFeedback={grading ? feedback : undefined}
        onMemberAnswerChange={(id, value) => setResponses((prev) => {
          const next = new Map(prev);
          const identity = identities.get(id);
          if (identity && Object.keys(value).length) next.set(id, { value, identity });
          else next.delete(id);
          return next;
        })}
        onToggleFlag={(id) => setFlagged((prev) => prev.includes(id) ? prev.filter((v) => v !== id) : [...prev, id])}
      />
    </div>
  );
}
