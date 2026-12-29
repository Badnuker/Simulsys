import { useCallback, useEffect, useState, type ReactNode } from 'react';
import { homeApi, type PendingAssessment, type Feedback } from '../api/home';
import { adminApi } from '../api/admin';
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

function Section<T>({ load, title, error, empty, children, action, pollMs }: {
  pollMs?: number;
  load: (signal: AbortSignal) => Promise<T[]>;
  title: string;
  error: string;
  empty?: string;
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
    let timer: number | undefined;
    void load(signal).then(data => {
      if (signal.aborted) return;
      setItems(data);
      if (pollMs) timer = window.setTimeout(() => setAttempt(n => n + 1), pollMs);
    }, () => {
      if (!signal.aborted) setItems(null);
    });
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [attempt, load, pollMs]);

  if (items?.length === 0) return empty ? <section className="home-empty" aria-label={title}>
    <span>{empty}</span>{action}
  </section> : null;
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

function Teaching({ student }: { student: boolean }) {
  const { t } = useLocale();
  return <Section load={homeApi.teaching} title={t('staffHome.teaching')} error={t('staffHome.teachingError')}
    empty={student ? undefined : t('staffHome.noTeaching')}>
    {activities => <tbody>{activities.map(({ id, title, pending, manage }) => {
      const management = '/authoring/assessments/' + id;
      const review = '/review?assessmentId=' + id + (pending ? '' : '&filter=all');
      const manageFirst = manage && !pending;
      return <ResourceRow key={id}>
        <td><Link data-row-link to={manageFirst ? management : review}>{title}</Link></td>
        <td><span className={pending ? 'badge badge-accent' : 'badge'}>
          {pending ? t('staffHome.pending', { count: pending }) : t('staffHome.caughtUp')}
        </span></td>
        <td>{manage && <Link className="btn btn-xs" to={manageFirst ? review : management}>
          {t(manageFirst ? 'review.filterAll' : 'nav.items.authoringAssessments')}
        </Link>}</td>
      </ResourceRow>;
    })}</tbody>}
  </Section>;
}

async function currentAlerts(signal: AbortSignal) {
  const { red_flags: flags, blob_gc, storage_free_percent } = await adminApi.getOpsStatus(signal);
  return ([
    { label: 'staffHome.unmatched', value: flags.unmatchable_work_units, to: '/admin/ops' },
    { label: 'staffHome.disk', value: flags.disk_redline_nodes.length, to: '/admin/nodes' },
    { label: 'staffHome.circuit', value: flags.open_circuit_plugins.length, to: '/admin/ops' },
    { label: 'staffHome.sidecar', value: flags.sidecar_unhealthy_nodes.length, to: '/admin/nodes' },
    { label: 'staffHome.offline', value: flags.offline_active_nodes.length, to: '/admin/nodes' },
    { label: 'staffHome.gc', value: flags.blob_gc_failing && blob_gc.consecutive_failures, to: '/admin/ops' },
    { label: 'staffHome.storage', value: flags.panel_storage_low_space && storage_free_percent.toFixed(1) + '%', to: '/admin/ops' },
  ] as const).filter(alert => alert.value);
}

function Alerts() {
  const { t } = useLocale();
  return <Section load={currentAlerts} pollMs={30_000} title={t('staffHome.alerts')} error={t('staffHome.alertError')}
    empty={t('admin.ops.healthyBanner')} action={<Link to="/admin/ops">{t('nav.items.adminOps')}</Link>}>
    {alerts => <tbody>{alerts.map(alert => <ResourceRow key={alert.label}>
      <td><Link data-row-link to={alert.to}>{t(alert.label)}</Link></td>
      <td><span className="badge badge-warn">{alert.value}</span></td>
    </ResourceRow>)}</tbody>}
  </Section>;
}

function Maintenance({ student }: { student: boolean }) {
  const { t, locale } = useLocale();
  return <Section load={homeApi.maintenance} title={t('staffHome.maintenance')} error={t('staffHome.maintenanceError')}
    empty={student ? undefined : t('staffHome.noMaintenance')}>
    {problems => <tbody>{problems.map(problem => <ResourceRow key={problem.id}>
      <td>
        {problem.slug && <span className="home-code mono">{problem.slug}</span>}
        <Link data-row-link to={'/authoring/problems/' + problem.id}>
          {problem.title || t('authoring.subjective.untitled')}
        </Link>
      </td>
      <td><time dateTime={problem.updated_at}>{formatDateTime(problem.updated_at, locale)}</time></td>
    </ResourceRow>)}</tbody>}
  </Section>;
}

export function HomePage() {
  const { user } = useAuth();
  const { t } = useLocale();
  if (!user) return null;
  const student = user.global_role === 'student';
  return <div className="home" key={user.id}>
    <header className="page-head">
      <h1 className="page-title">{t('home.title')}</h1>
      <div className="home-actions">
        {user.global_role === 'admin' && <Link className="btn btn-sm" to="/review">{t('staffHome.globalReview')}</Link>}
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
    <Teaching student={student} />
    {user.global_role === 'admin' && <Alerts />}
    <Maintenance student={student} />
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
