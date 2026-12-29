import { useCallback, useEffect, useState, type CSSProperties } from 'react';
import { useLocation, useNavigate, useSearchParams } from 'react-router-dom';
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
  PluginUIDescriptor, ProblemRevisionPublic, ReviewRecord, SubmissionView, User,
} from '../types/api';
import { formatDateTime, formatNormalizedScore, shortId, verdictBadgeClass } from '../utils/format';
import { canWaiveLatePenalty } from '../utils/reviewValidation';
import { checkSubjectiveAnswer } from '../utils/subjectiveAnswer';
import { allowsFiles, useFileLimits } from '../utils/answerFiles';
import type { SubjectiveDraft } from '../utils/subjectiveAuthoring';
import { ReviewForm } from './ReviewForm';

interface Paper {
  submission: SubmissionView;
  evaluation: EvaluationView;
  revision: ProblemRevisionPublic;
  history: ReviewRecord[];
  descriptor?: PluginUIDescriptor;
}

export function ReviewWorkbenchPage() {
  const { user } = useAuth();
  return user && <ReviewWorkbench key={user.id} user={user} />;
}

function ReviewWorkbench({ user }: { user: User }) {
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
  const [loading, setLoading] = useState(false);
  const [cursor, setCursor] = useState<string>();
  const [more, setMore] = useState<string>();
  const [paper, setPaper] = useState<Paper>();
  const [refresh, setRefresh] = useState(0);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string>();
  const [unavailable, setUnavailable] = useState(false);
  const handleError = useCallback((err: unknown) => {
    if (err instanceof ApiError && [400, 403, 404].includes(err.status)) setUnavailable(true);
    else setError(t('common.unknownError'));
  }, [t]);
  const [notice, setNotice] = useState(false);
  const [preferredMember, setPreferredMember] = useState<string>();
  const [width, setWidth] = useState(55);
  const [full, setFull] = useState(false);

  function select(submission?: string, member?: string, assessment = assessmentId, showAll = all) {
    const next = new URLSearchParams();
    if (assessment) next.set('assessmentId', assessment);
    if (showAll) next.set('filter', 'all');
    if (submission) next.set('submissionId', submission);
    if (member) next.set('memberId', member);
    setParams(next);
    setNotice(false);
    setPreferredMember(undefined);
    setError(undefined);
    if (assessment !== assessmentId || showAll !== all) {
      setCursor(undefined);
      setQueue([]);
      setDetail(undefined);
    }
  }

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
    void load().catch(err => { if (active) handleError(err); });
    return () => { active = false; };
  }, [handleError]);

  useEffect(() => {
    if (!assessmentId) return;
    let active = true;
    setLoading(true);
    void Promise.all([
      assessmentsApi.get(assessmentId),
      submissionsApi.list({ view: 'review', assessment_id: assessmentId, status: all ? undefined : 'AwaitingReview', after: cursor, limit: 50 }),
    ]).then(([assessment, list]) => {
      if (!active) return;
      if (user.global_role !== 'admin' && !assessment.my_roles?.some(role => role === 'manager' || role === 'grader')) {
        setUnavailable(true);
        return;
      }
      setDetail(assessment);
      const submissions = list.submissions ?? [];
      setQueue(previous => cursor ? previous.concat(submissions) : submissions);
      setMore(list.next_cursor ?? undefined);
    }).catch(err => { if (active) handleError(err); })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [assessmentId, all, cursor, refresh, user.global_role, handleError]);

  // Pin even an automatically opened submission. On refresh a competing
  // review can remove it from the queue without removing its local draft.
  useEffect(() => {
    if (selected === null && memberId === null && queue.length && !loading && detail?.assessment.id === assessmentId && assessmentId) {
      const next = new URLSearchParams(params);
      next.set('assessmentId', assessmentId);
      next.set('submissionId', queue[0].id);
      setParams(next);
    }
  }, [selected, memberId, queue, loading, assessmentId, detail, params, setParams]);

  const authorized = !!detail && detail.assessment.id === assessmentId;
  useEffect(() => {
    setPaper(undefined);
    if (!authorized || !selected || !assessmentId) return;
    let active = true;
    async function load(id: string, assessment: string) {
      const { submission } = await submissionsApi.get(id);
      if (!active) return;
      if (submission.assessment_id !== assessment || !submission.assessment_item_id || !submission.active_evaluation_id) {
        setUnavailable(true);
        return;
      }
      const run = submission.active_evaluation_id;
      const [{ evaluation }, { reviews }, { revision }] = await Promise.all([
        submissionsApi.getEvaluation(run),
        submission.user_id === user.id ? { reviews: [] } : assessmentsApi.listReviews(run),
        assessmentsApi.getItemRevision(assessment, submission.assessment_item_id, 'review'),
      ]);
      if (!active) return;
      setPaper({ submission, evaluation, revision, history: reviews ?? [] });
      if (revision.plugin_id && revision.plugin_version) {
        const descriptor = await problemsApi.getPluginUIDescriptor(revision.plugin_id, revision.plugin_version).catch(() => undefined);
        if (active && descriptor) setPaper(previous => previous && { ...previous, descriptor });
      }
    }
    void load(selected, assessmentId).catch(err => { if (active) handleError(err); });
    return () => { active = false; };
  }, [authorized, selected, assessmentId, refresh, user.id, handleError]);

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
    setCursor(undefined);
    setRefresh(n => n + 1);
  }

  function saved(advance: boolean) {
    if (advance) {
      const pending = queue.filter(s => s.id !== selected && s.user_id !== user.id && s.effective_status === 'AwaitingReview');
      const sameItem = pending.find(s => s.assessment_item_id === itemId);
      const remaining = members.find(m => m.member_id !== member?.member_id && m.status === 'AwaitingReview');
      if (sameItem) {
        select(sameItem.id);
        setPreferredMember(member?.member_id);
      } else if (remaining && current) select(current.submission.id, remaining.member_id);
      else select(pending[0]?.id, undefined, assessmentId, false);
      setQueue([]);
    }
    setNotice(true);
    reload();
  }

  if (unavailable || params.get('assessmentId') === '' || selected === '' ||
    (selected && !params.get('assessmentId')) || (memberId !== null && (!selected || (current && !member)))) {
    return <UnavailablePage />;
  }

  return <div className="review-workspace" data-full={full} onKeyDown={event => {
    if (event.key === 'Escape') setFull(false);
  }}>
    {authorized && <ResourceCrumb label={detail?.assessment.title} />}
    <header className="card card-pad subjective-row">
      <h1>{t('review.title')}</h1>
      <select className="input" aria-label={t('review.selectAssessment')} disabled={submitting}
        value={assessmentId ?? ''} onChange={e => select(undefined, undefined, e.target.value)}>
        {!assessments.length && <option value="">{t('review.noAssessments')}</option>}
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
    {error && <div role="alert" className="alert alert-err">{error}</div>}
    {notice && <div className="alert alert-ok" role="status">{t('review.reviewSubmitted')}</div>}
    <div className="review-grid" data-testid="review-workbench-3col">
      <section className="card subjective-pane" aria-label={t('review.queueColTitle')}>
        <div className="card-head"><strong>{t('review.queueColTitle')}</strong><span className="badge mono">{queue.length}</span></div>
        <div className="subjective-scroll review-queue">
          {!loading && !queue.length && t('review.queueEmpty')}
          {queue.map(sub => <button key={sub.id} className="btn" type="button" disabled={submitting}
            aria-pressed={sub.id === selected} onClick={() => select(sub.id)}>
            <strong className="mono" title={sub.id}>{shortId(sub.id)}</strong>
            <small>{formatDateTime(sub.created_at, locale)}</small>
            <span>{t(`statuses.${sub.effective_status}`)}</span>
            {sub.is_late && <span className="badge badge-warn">{t('submissions.lateBadge')}</span>}
            {sub.has_review_record && <span className="badge badge-ok">{t('submissions.reviewedBadge')}</span>}
          </button>)}
          {loading ? t('common.loading') : more && <button type="button" className="btn btn-sm" onClick={() => setCursor(more)}>
            {t('submissions.loadMore')}
          </button>}
        </div>
      </section>
      {current && detail ? <div className="subjective-split" style={{ '--editor-width': `${width}%` } as CSSProperties}>
        <section className="card subjective-pane" aria-label={t('review.answerColTitle')}>
          <div className="card-head"><strong>{t('review.answerColTitle')}</strong>
            <span className="badge mono">{shortId(current.submission.id)}</span>
          </div>
          {!!member && <div className="subjective-row review-members" data-testid="review-group-member-tabs"
            role="group" aria-label={t('groupReport.selectGroupMemberTitle')}>
            {members.map((m, index) => <button type="button" className={`btn btn-sm${member === m ? ' btn-primary' : ''}`}
              key={m.member_id} data-testid={`review-member-tab-${m.member_id}`} disabled={submitting}
              onClick={() => select(current.submission.id, m.member_id)}>
              #{index + 1} {m.title} <span className={verdictBadgeClass(m.verdict ?? null, m.status)}>{t(`statuses.${m.status}`)}</span>
            </button>)}
          </div>}
          <ReviewAnswer key={member?.evaluation_id ?? current.evaluation.id} paper={current} member={member} config={config} />
        </section>
        <PaneSeparator label={t('review.resize')} width={width} onChange={setWidth} />
        <ProblemImageSource.Provider value={images}>
          <ReviewForm key={member?.evaluation_id ?? current.evaluation.id} reviewer={user.id} submission={current.submission}
            evaluation={current.evaluation} member={member} grading={config?.manual_grading}
            history={member ? current.history.filter(rec => rec.member_id === member.member_id) : current.history}
            points={member?.points ?? detail.items.find(item => item.id === itemId)?.max_points}
            allowWaive={canWaiveLatePenalty(user.global_role, detail.my_roles)} submitting={submitting}
            setSubmitting={setSubmitting} saved={saved} reload={reload} />
        </ProblemImageSource.Provider>
      </div> : <p>{selected && !error ? t('common.loading') : t('review.selectSubmissionPrompt')}</p>}
    </div>
  </div>;
}

function ReviewAnswer({ paper, member, config }: { paper: Paper; member?: MemberEvaluationView; config?: SubjectiveDraft }) {
  const { t } = useLocale();
  const { submission, revision, evaluation, descriptor } = paper;
  const source = (id?: string) => assessmentImageSource(submission.assessment_id!, submission.assessment_item_id!, id);
  const part = revision.group_members?.find(m => m.member_id === member?.member_id);
  const payload = submission.answer_payload;
  const content = member ? payload?.content[member.member_id] : payload?.content;
  const text = content && typeof content === 'object' && 'text' in content && typeof content.text === 'string' ? content.text : '';
  const images = content && typeof content === 'object' && 'inline_images' in content ? content.inline_images : undefined;
  const check = config?.answer_mode && checkSubjectiveAnswer(config, text, !!payload?.attachments?.some(file => file.member_id === member?.member_id), images);
  const limits = useFileLimits(!!config && allowsFiles(config));
  return <div className="subjective-scroll">
    <strong>{revision.title}</strong>
    <SafeMarkdown content={revision.statement_md} problemImages={source()} />
    {part && <SafeMarkdown content={part.statement_md} problemImages={source(part.member_id)} />}
    {config?.answer_instructions_md && <section>
      <strong>{t('authoring.subjective.instructions')}</strong>
      <SafeMarkdown content={config.answer_instructions_md} problemImages={source(member?.member_id)} />
    </section>}
    {config?.answer_mode && <AnswerFileSummary config={config} platform={limits} />}
    {config?.answer_mode && config.answer_mode !== 'file' && (config.min_words != null || config.max_words != null) &&
      <span>{t('problems.wordLimit')}: {config.min_words ?? 0} – {config.max_words ?? '∞'}</span>}
    <strong>{t('review.studentAnswerTitle')}</strong>
    {check && <div className={check.issue ? 'alert alert-warn' : ''}>
      {t(`groupSolving.${check.state}`)}{config?.answer_mode !== 'file' && ` · ${t('widgets.wordCount')}: ${check.words}`}
      {check.issue && <strong> · {t(check.issue)}</strong>}
      {check.fileIssue && <strong> · {t(check.fileIssue)}</strong>}
    </div>}
    {check || text ? text && <AnswerMarkdown text={text} images={submission.file_download_restricted ? undefined : images}
      config={config} memberId={member?.member_id} submissionId={submission.id} problemImages={source(member?.member_id)} /> : !content ? t('groupReport.memberUnanswered')
      : <pre className="diff-log-box">{JSON.stringify(content, null, 2)}</pre>}
    <AnswerAttachments submission={submission} memberId={member?.member_id} />
    {member && <section data-testid="review-member-auto-reference">
      <strong>{t('groupReport.memberAutoResultTitle')}: {formatNormalizedScore(member.effective_normalized_score)}</strong>
      <p>{member.report?.summary || member.summary}</p>
      {member.report?.score_items?.map(item => <span key={item.id} className="badge mono">
        {item.label || item.id}: {item.score ?? '–'}/{item.max_score}
      </span>)}
    </section>}
    <strong>{t('review.preflightReportTitle')}</strong>
    <GradeReportWidget evaluation={evaluation} submissionId={submission.id} descriptor={descriptor ?? null} slotMode="review" />
  </div>;
}
