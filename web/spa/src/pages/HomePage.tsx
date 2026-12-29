import { useCallback, useEffect, useState, type ReactNode } from 'react';
import { homeApi, type PendingAssessment, type Feedback } from '../api/home';
import { ResourceRow } from '../components/common/ResourceRow';
import { ClockIcon } from '../components/icons/Icons';
import { PersistentError } from '../components/ui/Feedback';
import { reportUrl } from '../components/widgets/EvaluationHistory';
import { points } from '../components/widgets/SubmissionResult';
import { formatRemainingDuration } from '../contexts/CountdownContext';
import { formatDateTime, formatNormalizedScore, shortId, verdictBadgeClass } from '../utils/format';
import { Link } from 'react-router-dom';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';

function Section<T>({ load, title, error, empty, children, action }: {
  load: (signal: AbortSignal) => Promise<T[]>;
  title: string;
  error: string;
  empty: string;
  children: (items: T[], refresh: () => void) => ReactNode;
  action?: ReactNode;
}) {
  const { t } = useLocale();
  const [items, setItems] = useState<T[] | null>();
  const [attempt, setAttempt] = useState(0);
  const refresh = useCallback(() => {
    setItems(undefined);
    setAttempt(n => n + 1);
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    void load(signal).then(data => {
      if (!signal.aborted) setItems(data);
    }, () => {
      if (!signal.aborted) setItems(null);
    });
    return () => controller.abort();
  }, [attempt, load]);

  if (items?.length === 0) return <section className="home-empty" aria-label={title}>
    <span>{empty}</span>{action}
  </section>;
  return <section className="card home-section" aria-label={title}>
    <header className="card-head"><h2>{title}</h2>{action}</header>
    {items === undefined ? <p role="status" className="card-pad">{t('common.loading')}</p>
      : items === null ? <PersistentError message={error} onRetry={refresh} />
        : <table aria-label={title}>{children(items, refresh)}</table>}
  </section>;
}

function Remaining({ deadline }: { deadline: string }) {
  const [now, setNow] = useState(Date.now);
  const end = Date.parse(deadline);
  const active = now < end;
  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [active]);
  return <span className="home-countdown mono" role="timer"><ClockIcon />{formatRemainingDuration(end - now)}</span>;
}

function AssessmentRows({ tasks, refresh }: { tasks: PendingAssessment[]; refresh: () => void }) {
  const { t, locale } = useLocale();
  useEffect(() => {
    const now = Date.now();
    let next = Infinity;
    for (const task of tasks) {
      const end = Date.parse(task.deadline);
      if (end > now && end < next) next = end;
    }
    if (!Number.isFinite(next)) return;
    const timer = window.setTimeout(refresh, Math.min(next - now + 1000, 2_147_483_647));
    return () => window.clearTimeout(timer);
  }, [tasks, refresh]);
  return <tbody>{tasks.map(task => {
    const timed = task.started && task.duration_seconds != null;
    return <ResourceRow key={task.id} className={timed ? 'home-timed' : ''}>
      <td>
        {timed && <span className="home-urgent">{t('home.timed')}</span>}
        <Link to={'/assessments/' + task.id} data-row-link>{task.title}</Link>
      </td>
      <td>{timed ? <Remaining deadline={task.deadline} />
        : <span className="badge">{t(task.started ? 'home.progress' : 'home.assigned')}</span>}</td>
      <td><time dateTime={task.deadline}>{t('home.due')} {formatDateTime(task.deadline, locale)}</time></td>
    </ResourceRow>;
  })}</tbody>;
}

function FeedbackRows({ feedback }: { feedback: Feedback[] }) {
  const { t, locale } = useLocale();
  return <tbody>{feedback.map(result => {
    const portion = result.scored_portion;
    const verdict = result.effective_verdict;
    return <ResourceRow key={result.id}>
      <td>
        <Link data-row-link to={reportUrl(result)}>{result.title || t('submissions.colSubId') + ' · ' + shortId(result.id)}</Link>
        <time dateTime={result.created_at}>{formatDateTime(result.created_at, locale)}</time>
      </td>
      <td>
        <span className={verdictBadgeClass(verdict)}>{t(`verdicts.${verdict}`)}</span>
        {result.has_review_record && <span className="badge badge-purple">{t('submissions.reviewedBadge')}</span>}
        {result.rejudge_in_progress && <span className="badge badge-warn">{t('submissions.rejudgingBadge')}</span>}
      </td>
      <td className="home-score">
        {portion ? <>{t('groupReport.scored')} {points(portion.earned)} / {points(portion.maximum)}
          <small>{t('groupReport.selfCheck')} {points(portion.self_check)} {t('problems.pointsUnit')}</small></>
          : verdict === 'SelfCheck' ? t('selfCheck.unscored')
            : result.effective_points != null && result.max_points != null
              ? points(result.effective_points) + ' / ' + points(result.max_points)
              : formatNormalizedScore(result.effective_normalized_score)}
      </td>
    </ResourceRow>;
  })}</tbody>;
}

export function HomePage({ teaching, alerts }: { teaching?: ReactNode; alerts?: ReactNode }) {
  const { user } = useAuth();
  const { t } = useLocale();
  if (!user) return null;
  const student = user.global_role === 'student';
  return <div className="home" key={user.id}>
    <header className="page-head">
      <h1 className="page-title">{t('home.title')}</h1>
      <div className="home-actions">
        <Link className="btn btn-sm" to={student ? '/assessments' : '/authoring/assessments'}>
          {t(student ? 'home.browseAssessments' : 'home.manageAssessments')}
        </Link>
        <Link className="btn btn-sm btn-primary" to={student ? '/problems' : '/authoring/problems'}>
          {t(student ? 'home.browseProblems' : 'home.manageProblems')}
        </Link>
      </div>
    </header>
    {student && <Section load={homeApi.assessments} title={t('home.pending')} error={t('home.taskError')} empty={t('home.noTasks')}>
      {(tasks, refresh) => <AssessmentRows tasks={tasks} refresh={refresh} />}
    </Section>}
    {teaching}
    {alerts}
    <div className="home-recent">
      <Section load={homeApi.feedback} title={t('home.feedback')} error={t('home.feedbackError')} empty={t('home.noFeedback')}
        action={<Link to="/submissions">{t('home.history')}</Link>}>
        {feedback => <FeedbackRows feedback={feedback} />}
      </Section>
      <Section load={homeApi.practice} title={t('home.practice')} error={t('home.practiceError')} empty={t('home.noPractice')}
        action={!student && <Link to="/problems">{t('home.browseProblems')}</Link>}>
        {problems => <tbody>{problems.map(problem => <ResourceRow key={problem.id}>
          <td className="mono">{problem.slug}</td>
          <td><Link data-row-link to={'/problems/' + problem.id}>{problem.title}</Link></td>
        </ResourceRow>)}</tbody>}
      </Section>
    </div>
  </div>;
}
