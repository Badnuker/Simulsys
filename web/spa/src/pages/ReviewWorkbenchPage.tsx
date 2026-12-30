import { useCallback, useEffect, useState, type CSSProperties } from 'react';
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import { ResourceRow } from '../components/common/ResourceRow';
import { PersistentError, Toast } from '../components/ui/Feedback';
import { ApiError } from '../api/client';
import { UnavailablePage } from '../components/layout/UnavailablePage';
import { ResourceCrumb } from '../components/layout/ResourceCrumb';
import { assessmentsApi } from '../api/assessments';
import { problemsApi } from '../api/problems';
import { submissionsApi } from '../api/submissions';
import { AnswerFileSummary } from '../components/authoring/AnswerFileSettings';
import { GradeReportWidget } from '../components/widgets/GradeReportWidget';
import { AnswerAttachments } from '../components/widgets/AnswerAttachments';
import { PaneSeparator } from '../components/widgets/PaneSeparator';
import { SafeMarkdown } from '../components/widgets/SafeMarkdown';
import { AnswerMarkdown } from '../components/widgets/AnswerMarkdown';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import { assessmentImageSource, ProblemImageSource } from '../contexts/ProblemImages';
import type {
  AssessmentDetailResponse, AssessmentSummary, EvaluationView, MemberEvaluationView,
  ObjectivePublicConfig, PluginUIDescriptor, ProblemRevisionPublic, ReviewRecord, SubmissionView, User,
} from '../types/api';
import { formatDateTime, formatNormalizedScore, shortId, verdictBadgeClass } from '../utils/format';
import { canWaiveLatePenalty } from '../utils/reviewValidation';
import { checkSubjectiveAnswer } from '../utils/subjectiveAnswer';
import { isCodingPlugin } from '../utils/codingAuthoring';
import { isObjectivePlugin } from '../utils/pluginPresentation';
import { solveStatement } from '../utils/solveStatement';
import { allowsFiles, useFileLimits } from '../utils/answerFiles';
import type { SubjectiveDraft } from '../utils/subjectiveAuthoring';
import { ReviewForm } from './ReviewForm';

interface Paper {
  submission: SubmissionView;
  evaluation: EvaluationView;
  revision: ProblemRevisionPublic;
  history: ReviewRecord[];
}

export function ReviewWorkbenchPage() {
  const { user } = useAuth();
  const location = useLocation();
  const [unavailable, setUnavailable] = useState(false);
  const onUnavailable = useCallback(() => setUnavailable(true), []);
  useEffect(() => setUnavailable(false), [location, user?.id]);
  if (unavailable) return <UnavailablePage />;
  return user && <ReviewWorkbench key={user.id} user={user} onUnavailable={onUnavailable} />;
}

function ReviewWorkbench({ user, onUnavailable }: { user: User; onUnavailable: () => void }) {
  const { t, locale } = useLocale();
  const [params] = useSearchParams();
  const { hash } = useLocation();
  const navigate = useNavigate();
  const setParams = useCallback((next: URLSearchParams) => {
    navigate({ search: next.toString(), hash }, { replace: true });
  }, [navigate, hash]);
  const [assessments, setAssessments] = useState<AssessmentSummary[]>([]);
  const assessmentId = params.get('assessmentId') || assessments[0]?.id;
  const selected = params.get('submissionId');
  const memberId = params.get('memberId');
  const all = params.get('filter') === 'all';
  const [detail, setDetail] = useState<AssessmentDetailResponse>();
  const [queue, setQueue] = useState<SubmissionView[]>([]);
  const [loading, setLoading] = useState(true);
  const [listing, setListing] = useState(true);
  const [listRetry, setListRetry] = useState(0);
  const scope = assessmentId + ':' + all;
  const [page, setPage] = useState<{ scope: string; cursor: string }>();
  const cursor = page?.scope === scope ? page.cursor : undefined;
  const [loadedScope, setLoadedScope] = useState<string>();
  const [more, setMore] = useState<string>();
  const [paper, setPaper] = useState<Paper>();
  const [refresh, setRefresh] = useState(0);
  const [submitting, setSubmitting] = useState(false);
  const [failed, setFailed] = useState(false);
  const error = failed ? t('common.unknownError') : null;
  const handleError = useCallback((err: unknown) => {
    if (err instanceof ApiError && [400, 403, 404].includes(err.status)) onUnavailable();
    else setFailed(true);
  }, [onUnavailable]);
  const [notice, setNotice] = useState(0);
  const [advanceTo, setAdvanceTo] = useState<URLSearchParams>();
  const [preferredMember, setPreferredMember] = useState<string>();
  const [width, setWidth] = useState(55);
  const [full, setFull] = useState(false);

  useEffect(() => {
    setPage(undefined);
    setPreferredMember(undefined);
  }, [scope]);

  function destination(submission?: string, member?: string, assessment = assessmentId, showAll = all) {
    const next = new URLSearchParams();
    if (assessment) next.set('assessmentId', assessment);
    if (showAll) next.set('filter', 'all');
    if (submission) next.set('submissionId', submission);
    if (member) next.set('memberId', member);
    return next;
  }

  function select(submission?: string, member?: string, assessment = assessmentId, showAll = all) {
    navigate({ search: destination(submission, member, assessment, showAll).toString() }, { replace: true });
  }

  // Wait for the submitting form's navigation guard to unmount before advancing.
  useEffect(() => {
    if (!advanceTo) return;
    setAdvanceTo(undefined);
    navigate({ search: advanceTo.toString() }, { replace: true });
  }, [advanceTo, navigate]);

  useEffect(() => {
    let active = true;
    async function load() {
      let after: string | undefined;
      const list = [];
      do {
        const result = await assessmentsApi.list({ view: 'review', after, limit: 100 });
        if (!active) return;
        list.push(...(result.assessments ?? []));
        after = result.next_cursor ?? undefined;
      } while (after);
      setAssessments(list);
    }
    setListing(true);
    void load().catch(err => { if (active) handleError(err); }).finally(() => { if (active) setListing(false); });
    return () => { active = false; };
  }, [handleError, listRetry]);

  useEffect(() => {
    if (!assessmentId) return;
    let active = true;
    setLoading(true);
    if (!cursor) {
      setQueue([]);
      setMore(undefined);
    }
    void Promise.all([
      assessmentsApi.get(assessmentId),
      submissionsApi.list({ view: 'review', assessment_id: assessmentId, status: all ? undefined : 'AwaitingReview', after: cursor, limit: 50 }),
    ]).then(([assessment, list]) => {
      if (!active) return;
      if (user.global_role !== 'admin' && !assessment.my_roles?.some(role => role === 'manager' || role === 'grader')) {
        onUnavailable();
        return;
      }
      setLoadedScope(scope);
      setDetail(assessment);
      const submissions = list.submissions ?? [];
      setQueue(previous => cursor ? previous.concat(submissions) : submissions);
      setMore(list.next_cursor ?? undefined);
    }).catch(err => { if (active) handleError(err); })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [assessmentId, scope, all, cursor, refresh, listRetry, user.global_role, handleError]);

  // Pin even an automatically opened submission. On refresh a competing
  // review can remove it from the queue without removing its local draft.
  useEffect(() => {
    if (selected === null && memberId === null && loadedScope === scope && queue.length && !loading && detail?.assessment.id === assessmentId && assessmentId) {
      const next = new URLSearchParams(params);
      next.set('assessmentId', assessmentId);
      next.set('submissionId', queue[0].id);
      setParams(next);
    }
  }, [selected, memberId, queue, loading, assessmentId, detail, params, setParams, loadedScope, scope]);

  const authorized = !!detail && detail.assessment.id === assessmentId;
  useEffect(() => {
    setPaper(undefined);
    if (advanceTo || !authorized || !selected || !assessmentId) return;
    let active = true;
    async function load(id: string, assessment: string) {
      const { submission } = await submissionsApi.get(id);
      if (!active) return;
      if (submission.assessment_id !== assessment || !submission.assessment_item_id || !submission.active_evaluation_id) {
        onUnavailable();
        return;
      }
      const run = submission.active_evaluation_id;
      const [{ evaluation }, { reviews }, { revision }] = await Promise.all([
        submissionsApi.getEvaluation(run),
        submission.user_id === user.id ? { reviews: [] } : assessmentsApi.listReviews(run),
        assessmentsApi.getItemRevision(assessment, submission.assessment_item_id, 'review'),
      ]);
      if (!active) return;
      if (evaluation.id !== run || evaluation.submission_id !== id || (evaluation.active_evaluation_id ?? run) !== run) {
        setFailed(true);
        return;
      }
      setPaper({ submission, evaluation, revision, history: reviews ?? [] });
    }
    void load(selected, assessmentId).catch(err => { if (active) handleError(err); });
    return () => { active = false; };
  }, [authorized, selected, assessmentId, advanceTo, refresh, user.id, handleError]);

  const current = authorized && paper?.submission.id === selected ? paper : undefined;
  const members = current?.evaluation.member_evaluations ?? [];
  const member = memberId !== null ? members.find(m => m.member_id === memberId)
    : members.find(m => m.member_id === preferredMember && m.status === 'AwaitingReview')
      ?? members.find(m => m.status === 'AwaitingReview') ?? members[0];
  useEffect(() => {
    if (!member || memberId === member.member_id) return;
    const next = new URLSearchParams(params);
    next.set('memberId', member.member_id);
    setParams(next);
  }, [member, memberId, params, setParams]);
  const itemId = current?.submission.assessment_item_id;
  const images = assessmentId && itemId ? assessmentImageSource(assessmentId, itemId, member?.member_id) : undefined;
  const memberRevision = current?.revision.group_members?.find(m => m.member_id === member?.member_id);
  const config: SubjectiveDraft | undefined = (memberRevision ?? current?.revision)?.problem_config;

  function reload() {
    setPaper(undefined);
    setPage(undefined);
    setFailed(false);
    setRefresh(n => n + 1);
  }

  function saved(advance: boolean) {
    if (advance) {
      const pending = queue.filter(s => s.id !== selected && s.user_id !== user.id && s.effective_status === 'AwaitingReview');
      const sameItem = pending.find(s => s.assessment_item_id === itemId);
      const remaining = members.find(m => m.member_id !== member?.member_id && m.status === 'AwaitingReview');
      if (sameItem) {
        setAdvanceTo(destination(sameItem.id));
        setPreferredMember(member?.member_id);
      } else if (remaining && current) setAdvanceTo(destination(current.submission.id, remaining.member_id));
      else setAdvanceTo(destination(pending[0]?.id, undefined, assessmentId, false));
      setQueue([]);
    }
    setNotice(n => n + 1);
    reload();
  }

  if (params.get('assessmentId') === '' || selected === '' ||
    (selected && !params.get('assessmentId')) || (memberId !== null && (!selected || (current && !member)))) {
    return <UnavailablePage />;
  }

  return <div className="review-workspace" data-full={full} onKeyDown={event => {
    if (event.key === 'Escape' && !event.nativeEvent.isComposing && !event.defaultPrevented && event.currentTarget.contains(event.target as Node)) setFull(false);
  }}>
    {authorized && <ResourceCrumb label={detail?.assessment.title} />}
    <header className="card card-pad subjective-row">
      <h1>{t('review.title')}</h1>
      <select className="input" aria-label={t('review.selectAssessment')} disabled={submitting}
        value={assessmentId ?? ''} onChange={e => select(undefined, undefined, e.target.value)}>
        {!assessments.length && <option value="">{listing ? t('common.loading') : !error && t('review.noAssessments')}</option>}
        {assessments.map(a => <option key={a.id} value={a.id}>{a.title}</option>)}
      </select>
      {[false, true].map(showAll => <button type="button" key={String(showAll)} disabled={submitting}
        className={`btn btn-sm${showAll === all ? ' btn-primary' : ''}`} aria-pressed={showAll === all}
        onClick={() => select(undefined, undefined, assessmentId, showAll)}>
        {t(showAll ? 'review.filterAll' : 'review.filterAwaiting')}
      </button>)}
      <button className="btn btn-sm" type="button" onClick={() => setFull(!full)}>
        {t(full ? 'authoring.subjective.exit' : 'authoring.subjective.fullscreen')}
      </button>
    </header>
    <PersistentError message={error} onRetry={() => {
      setListRetry(n => n + 1);
      setFailed(false);
      if (!current && selected) reload();
    }} />
    {notice > 0 && <Toast key={notice} message={t('review.reviewSubmitted')} />}
    <div className="review-grid" data-testid="review-workbench-3col">
      <section className="card subjective-pane" aria-label={t('review.queueColTitle')}>
        <div className="card-head"><strong>{t('review.queueColTitle')}</strong><span className="badge mono">{queue.length}</span></div>
        <div className="subjective-scroll review-queue">
          {!error && !listing && (!assessmentId || (!loading && !queue.length)) && t('review.queueEmpty')}
          {!!queue.length && loadedScope === scope && <table aria-label={t('review.queueColTitle')}><tbody>
            {queue.map(sub => <ResourceRow key={sub.id} active={!submitting} aria-selected={sub.id === selected}>
              <td>
                <Link data-row-link className="mono" title={sub.id} aria-current={sub.id === selected ? 'true' : undefined}
                  to={{ search: destination(sub.id).toString() }} replace aria-disabled={submitting}
                  onClick={event => { if (submitting) event.preventDefault(); }}>{shortId(sub.id)}</Link>
                <small>{formatDateTime(sub.created_at, locale)}</small>
                <span>{t(`statuses.${sub.effective_status}`)}</span>{' '}
                {sub.is_late && <span className="badge badge-warn">{t('submissions.lateBadge')}</span>}
                {sub.has_review_record && <span className="badge badge-ok">{t('submissions.reviewedBadge')}</span>}
              </td>
            </ResourceRow>)}
          </tbody></table>}
          {listing || (assessmentId && loading) ? t('common.loading') : more && <button type="button" className="btn btn-sm" onClick={() => setPage({ scope, cursor: more })}>
            {t('submissions.loadMore')}
          </button>}
        </div>
      </section>
      {current && detail ? <div className="subjective-split" style={{ '--editor-width': `${width}%` } as CSSProperties}>
        <section className="card subjective-pane review-answer" aria-label={t('review.studentAnswerTitle')}>
          <div className="card-head">
            <h2>{t('review.studentAnswerTitle')}</h2>
            <span className="mono" title={current.submission.id}>{shortId(current.submission.id)}</span>
          </div>
          {!!member && <div className="subjective-row review-members" data-testid="review-group-member-tabs"
            role="group" aria-label={t('groupReport.selectGroupMemberTitle')}>
            {members.map((m, index) => <button type="button" className={`btn btn-sm${member === m ? ' btn-primary' : ''}`}
              key={m.member_id} data-testid={`review-member-tab-${m.member_id}`} aria-pressed={member === m} disabled={submitting}
              onClick={() => select(current.submission.id, m.member_id)}>
              #{index + 1} {m.title} <span className={verdictBadgeClass(m.verdict ?? null, m.status)}>{t(`statuses.${m.status}`)}</span>
            </button>)}
          </div>}
          <ReviewAnswer key={member?.evaluation_id ?? current.evaluation.id} paper={current} member={member} config={config}
            reportLinked={!!member && hash === '#group-report-member-' + member.member_id} />
        </section>
        <PaneSeparator label={t('review.resize')} width={width} onChange={setWidth} />
        <ProblemImageSource.Provider value={images}>
          <ReviewForm key={member?.evaluation_id ?? current.evaluation.id} reviewer={user.id} submission={current.submission}
            evaluation={current.evaluation} member={member} grading={config?.manual_grading}
            history={member ? current.history.filter(rec => rec.member_id === member.member_id) : current.history}
            points={member?.points ?? detail.items.find(item => item.id === itemId)?.max_points}
            allowWaive={canWaiveLatePenalty(user.global_role, detail.my_roles)} submitting={submitting}
            setSubmitting={setSubmitting} saved={saved} reload={reload} onRevoked={onUnavailable} />
        </ProblemImageSource.Provider>
      </div> : selected && !error && <p>{t('common.loading')}</p>}
    </div>
  </div>;
}

function ReviewAnswer({ paper, member, config, reportLinked }: {
  paper: Paper; member?: MemberEvaluationView; config?: SubjectiveDraft; reportLinked: boolean;
}) {
  const { t } = useLocale();
  const { submission, revision } = paper;
  const [questionLoaded, setQuestionLoaded] = useState(false);
  const [reportLoaded, setReportLoaded] = useState(reportLinked);
  const source = (id?: string) => assessmentImageSource(submission.assessment_id!, submission.assessment_item_id!, id);
  const part = revision.group_members?.find(m => m.member_id === member?.member_id);
  const question = part ?? revision;
  const payload = submission.answer_payload;
  const content = member ? payload?.content[member.member_id] : payload?.content;
  const text = content && typeof content === 'object' && 'text' in content && typeof content.text === 'string' ? content.text : '';
  const images = content && typeof content === 'object' && 'inline_images' in content ? content.inline_images : undefined;
  const hasFiles = payload?.attachments?.some(file => file.member_id === member?.member_id);
  const check = config?.answer_mode && checkSubjectiveAnswer(config, text, hasFiles, images);
  const limits = useFileLimits(questionLoaded && !!config && allowsFiles(config));
  return <div className="subjective-scroll review-paper">
    <div className="review-response">
      {text ? <AnswerMarkdown text={text} images={submission.file_download_restricted ? undefined : images}
        config={config} memberId={member?.member_id} submissionId={submission.id} problemImages={source(member?.member_id)} />
        : !check && <StructuredAnswer content={content} plugin={member?.plugin_id ?? revision.plugin_id}
            config={question.public_problem_config ?? question.problem_config}
            images={source(member?.member_id)} hasFiles={hasFiles} />}
      <AnswerAttachments submission={submission} memberId={member?.member_id} />
      {check && <div className={check.issue ? 'alert alert-warn' : 'review-answer-meta'}>
        {t(`groupSolving.${check.state}`)}{config?.answer_mode !== 'file' && ` · ${t('widgets.wordCount')}: ${check.words}`}
        {check.issue && <strong> · {t(check.issue)}</strong>}
        {check.fileIssue && <strong> · {t(check.fileIssue)}</strong>}
      </div>}
    </div>
    <details className="review-reference" onToggle={event => {
      if (event.currentTarget.open) setQuestionLoaded(true);
    }}>
      <summary>{t('review.question')} <span>{revision.title}</span></summary>
      {questionLoaded && <div className="review-question">
        <SafeMarkdown content={solveStatement(revision.title, revision.statement_md)} problemImages={source()} />
        {part && <SafeMarkdown content={solveStatement(part.title, part.statement_md)} problemImages={source(part.member_id)} />}
        {config?.answer_instructions_md && <section>
          <strong>{t('authoring.subjective.instructions')}</strong>
          <SafeMarkdown content={config.answer_instructions_md} problemImages={source(member?.member_id)} />
        </section>}
        {config?.answer_mode && <AnswerFileSummary config={config} platform={limits} />}
        {config?.answer_mode && config.answer_mode !== 'file' && (config.min_words != null || config.max_words != null) &&
          <span>{t('problems.wordLimit')}: {config.min_words ?? 0} – {config.max_words ?? '∞'}</span>}
      </div>}
    </details>
    <details className="review-reference" open={reportLinked} onToggle={event => {
      if (event.currentTarget.open) setReportLoaded(true);
    }}>
      <summary>{t('review.machineReport')} {member?.effective_normalized_score != null &&
        <span>{t('review.memberScore', { score: formatNormalizedScore(member.effective_normalized_score) })}</span>}</summary>
      {reportLoaded && <ReviewReport paper={paper} />}
    </details>
  </div>;
}

function StructuredAnswer({ content, plugin, config, images, hasFiles }: {
  content: unknown; plugin: string; config?: ObjectivePublicConfig; images: string; hasFiles?: boolean;
}) {
  const { t } = useLocale();
  if (content == null || (typeof content === 'object' && !Object.keys(content).length)) {
    return hasFiles ? null : t('groupSolving.pending');
  }
  if (typeof content === 'object' && isObjectivePlugin(plugin)) {
    if ('boolean_answer' in content && typeof content.boolean_answer === 'boolean') {
      return t(content.boolean_answer ? 'widgets.trueOption' : 'widgets.falseOption');
    }
    if ('blank_answers' in content && content.blank_answers && typeof content.blank_answers === 'object') {
      const entries = Object.entries(content.blank_answers);
      if (!entries.length) return t('groupSolving.pending');
      return <dl>{entries.map(([id, answer]) => <div key={id}>
        <dt>{config?.blanks?.find(blank => blank.blank_id === id)?.label || id}</dt>
        <dd>{String(answer)}</dd>
      </div>)}</dl>;
    }
    const selected = 'selected_option_ids' in content ? content.selected_option_ids
      : 'selected_option_id' in content ? [content.selected_option_id] : undefined;
    if (Array.isArray(selected)) {
      if (!selected.length) return t('groupSolving.pending');
      return selected.map(id => {
        const option = config?.options?.find(item => item.option_id === id);
        return option ? <SafeMarkdown key={id} content={option.content_md} problemImages={images} /> : <span key={id}>{id}</span>;
      });
    }
  }
  if (isCodingPlugin(plugin) && typeof content === 'object' && 'source_code' in content && typeof content.source_code === 'string') {
    return <div className="md-prose">
      {'language' in content && typeof content.language === 'string' && <small>{content.language}</small>}
      <pre><code>{content.source_code}</code></pre>
    </div>;
  }
  return <pre className="diff-log-box">{JSON.stringify(content, null, 2)}</pre>;
}

function ReviewReport({ paper: { evaluation, submission, revision } }: { paper: Paper }) {
  const [descriptor, setDescriptor] = useState<PluginUIDescriptor | null>(null);
  useEffect(() => {
    if (!revision.plugin_id || !revision.plugin_version) return;
    const controller = new AbortController();
    void problemsApi.getPluginUIDescriptor(revision.plugin_id, revision.plugin_version, controller.signal)
      .then(setDescriptor, () => setDescriptor(null));
    return () => controller.abort();
  }, [revision]);
  return <GradeReportWidget evaluation={evaluation} submissionId={submission.id} descriptor={descriptor} slotMode="review" />;
}
