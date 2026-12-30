import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { assessmentsApi } from '../api/assessments';
import { ResourceRow } from '../components/common/ResourceRow';
import { useCreateShortcut } from '../components/layout/useCreateShortcut';
import { DialogClose, Sheet } from '../components/ui/Dialog';
import { PersistentError, Toast } from '../components/ui/Feedback';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import type {
  AssessmentAccessMode,
  AssessmentSummary,
  LatePolicy,
  ScoringAggregation,
  VisibilityPolicy,
} from '../types/api';
import { formatDateTime } from '../utils/format';
import { markNavigationFailed, markNavigationInteractive } from '../utils/latencyDiagnostics';

function toLocalDateTimeInput(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function getAssessmentStatus(
  a: AssessmentSummary,
): 'closed' | 'upcoming' | 'active' | 'ended' {
  if (a.closed_at) return 'closed';
  const now = Date.now();
  if (now < Date.parse(a.starts_at)) return 'upcoming';
  if (now < Date.parse(a.ends_at)) return 'active';
  return 'ended';
}

function CreateAssessment({ onClose, onCreate }: { onClose: () => void; onCreate: (assessment: AssessmentSummary) => void }) {
  const { t } = useLocale();
  const [dirty, setDirty] = useState(false);
  const [creating, setCreating] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [access, setAccess] = useState<AssessmentAccessMode>('public');
  const [late, setLate] = useState<LatePolicy>('reject');
  const [kind, setKind] = useState('fixed');
  const [now] = useState(Date.now);

  async function create(form: HTMLFormElement) {
    if (creating) return;
    const data = new FormData(form);
    const text = (key: string) => String(data.get(key) ?? '');
    setCreating(true);
    setError(null);
    try {
      const { assessment } = await assessmentsApi.create({
        title: text('title').trim(), description_md: text('description'), access_mode: access,
        invite_code: access === 'invite_code' ? text('invite') : undefined,
        starts_at: new Date(text('starts')).toISOString(), ends_at: new Date(text('ends')).toISOString(),
        duration_seconds: text('duration') ? Number(text('duration')) : null,
        late_policy: late, late_deadline: text('deadline') ? new Date(text('deadline')).toISOString() : null,
        late_penalty_config: late === 'accept_with_penalty' ? {
          kind, ratio: Number(text('ratio')), ...(kind === 'step' ? { step_seconds: Number(text('step')) } : {}),
        } : {},
        max_submissions: text('maximum') ? Number(text('maximum')) : null,
        cooldown_seconds: Number(text('cooldown')),
        scoring_aggregation: text('aggregation') as ScoringAggregation,
        during_assessment: text('during') as VisibilityPolicy, after_assessment: text('after') as VisibilityPolicy,
        shuffle_items: data.has('shuffle_items'), shuffle_options: data.has('shuffle_options'),
      });
      onCreate(assessment);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
      setCreating(false);
    }
  }

  return <Sheet open title={t('assessments.createModalTitle')} dirty={dirty} busy={creating} onClose={onClose}>
    <form onChange={() => setDirty(true)} onSubmit={event => { event.preventDefault(); void create(event.currentTarget); }}>
      <fieldset disabled={creating} className="grid gap-3 min-w-0 text-sm">
        <label>{t('assessments.fieldTitle')}<input className="input" name="title" required pattern=".*\S.*" /></label>
        <label>{t('assessments.fieldDescription')}<textarea className="input" name="description" rows={2} /></label>
        <label>{t('assessments.fieldAccessMode')}
          <select className="input" value={access} onChange={e => setAccess(e.target.value as AssessmentAccessMode)}>
            <option value="public">{t('assessments.accessPublic')}</option>
            <option value="invite_code">{t('assessments.accessInviteCode')}</option>
            <option value="roster_only">{t('assessments.accessRosterOnly')}</option>
          </select>
        </label>
        <label hidden={access !== 'invite_code'}>{t('assessments.fieldInviteCode')}
          <input className="input mono" name="invite" required={access === 'invite_code'} />
        </label>
        <label>{t('assessments.fieldStartsAt')}<input type="datetime-local" name="starts" className="input" required
          defaultValue={toLocalDateTimeInput(new Date(now))} /></label>
        <label>{t('assessments.fieldEndsAt')}<input type="datetime-local" name="ends" className="input" required
          defaultValue={toLocalDateTimeInput(new Date(now + 7 * 86400000))} /></label>
        <div className="grid grid-cols-2 gap-3">
          <label>{t('assessments.fieldDurationSeconds')}<input type="number" min={1} className="input" name="duration" /></label>
          <label>{t('assessments.fieldMaxSubmissions')}<input type="number" min={1} className="input" name="maximum" /></label>
          <label>{t('assessments.fieldCooldownSeconds')}<input type="number" min={0} className="input" name="cooldown" defaultValue="0" /></label>
          <label>{t('assessments.fieldScoringAggregation')}
            <select name="aggregation" className="input">
              <option value="best_score">{t('assessments.aggBestScore')}</option>
              <option value="latest_submission">{t('assessments.aggLatest')}</option>
            </select>
          </label>
        </div>
        <label>{t('assessments.fieldLatePolicy')}
          <select className="input" value={late} onChange={e => setLate(e.target.value as LatePolicy)}>
            <option value="reject">{t('assessments.lateReject')}</option>
            <option value="accept_no_penalty">{t('assessments.lateNoPenalty')}</option>
            <option value="accept_with_penalty">{t('assessments.lateWithPenalty')}</option>
          </select>
        </label>
        {late !== 'reject' && <label>{t('assessments.fieldLateDeadline')}<input type="datetime-local" className="input" name="deadline" required /></label>}
        {late === 'accept_with_penalty' && <>
          <label>{t('assessments.fieldLatePenaltyKind')}
            <select className="input" value={kind} onChange={e => setKind(e.target.value)}>
              <option value="fixed">{t('assessments.penaltyFixed')}</option>
              <option value="step">{t('assessments.penaltyStep')}</option>
            </select>
          </label>
          <label>{t('assessments.fieldLatePenaltyRatio')}
            <input name="ratio" type="number" step="0.01" min="0.01" max="1" className="input" required defaultValue="0.2" />
          </label>
          {kind === 'step' && <label>{t('assessments.fieldLatePenaltyStepSeconds')}
            <input type="number" name="step" min={1} className="input" required defaultValue="3600" />
          </label>}
        </>}
        {['during', 'after'].map(name => <label key={name}>
          {t(name === 'during' ? 'assessments.fieldDuringVisibility' : 'assessments.fieldAfterVisibility')}
          <select name={name} className="input" defaultValue={name === 'during' ? 'score_and_verdict_only' : 'full_feedback'}>
            <option value="none">{t('assessments.visNone')}</option>
            <option value="score_and_verdict_only">{t('assessments.visScoreVerdict')}</option>
            <option value="case_summary">{t('assessments.visCaseSummary')}</option>
            <option value="full_feedback">{t('assessments.visFull')}</option>
          </select>
        </label>)}
        <label className="subjective-row"><input type="checkbox" name="shuffle_items" data-testid="assessment-create-shuffle-items" />{t('assessments.shuffleItemsLabel')}</label>
        <label className="subjective-row"><input type="checkbox" name="shuffle_options" data-testid="assessment-create-shuffle-options" />{t('assessments.shuffleOptionsLabel')}</label>
        <PersistentError message={error} />
        <div className="ui-actions">
          <DialogClose type="button" className="btn">{t('common.cancel')}</DialogClose>
          <button type="submit" className="btn btn-primary">{t('assessments.createBtn')}</button>
        </div>
      </fieldset>
    </form>
  </Sheet>;
}

export function AssessmentsPage({ managementMode = false }: { managementMode?: boolean }) {
  const { user } = useAuth();
  const { locale, t } = useLocale();
  const isStaff = user?.global_role === 'admin' || user?.global_role === 'instructor';

  const [items, setItems] = useState<AssessmentSummary[]>([]);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ id: string; message: string } | null>(null);

  // Join invite code per assessment
  const [inviteCodes, setInviteCodes] = useState<Record<string, string>>({});

  const [showCreate, setShowCreate] = useState(false);
  useCreateShortcut(isStaff && managementMode && !loading, () => setShowCreate(true));
  const [joining, setJoining] = useState<string>();
  const [moreError, setMoreError] = useState<string | null>(null);
  const [joinError, setJoinError] = useState<string | null>(null);
  const view = managementMode ? 'manage' : undefined;
  const loadAssessments = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await assessmentsApi.list({ limit: 20, view });
      setItems(res.assessments ?? []);
      setNextCursor(res.next_cursor ?? null);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }, [t, view]);

  useEffect(() => {
    void loadAssessments();
  }, [loadAssessments]);

  useEffect(() => {
    if (!loading && !error) markNavigationInteractive();
  }, [loading, error]);
  useEffect(() => {
    if (error) markNavigationFailed();
  }, [error]);

  async function handleLoadMore() {
    if (!nextCursor || loadingMore) return;
    setLoadingMore(true);
    setMoreError(null);
    try {
      const res = await assessmentsApi.list({ after: nextCursor, limit: 20, view });
      setItems((prev) => [...prev, ...(res.assessments ?? [])]);
      setNextCursor(res.next_cursor ?? null);
    } catch (err) {
      setMoreError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoadingMore(false);
    }
  }

  async function handleJoin(assessmentId: string) {
    setJoinError(null);
    setNotice(null);
    setJoining(assessmentId);
    try {
      await assessmentsApi.join(assessmentId, inviteCodes[assessmentId] || '');
      setNotice({ id: assessmentId, message: t('assessments.joinedNotice') });
      setItems(rows => rows.map(row => row.id === assessmentId ? { ...row, my_roles: [...(row.my_roles ?? []), 'participant'] } : row));
    } catch (err) {
      setJoinError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally { setJoining(undefined); }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      <div className="page-head">
        <div>
          <h1 className="page-title">
            {managementMode ? t('assessments.authoringTitle') : t('assessments.title')}
          </h1>
        </div>
        {isStaff && (
          <button
            type="button"
            className="btn btn-primary"
            disabled={loading || loadingMore}
            onClick={() => setShowCreate(true)}
          >
            {t('assessments.createBtn')}
          </button>
        )}
      </div>

      <PersistentError message={error} onRetry={loadAssessments} />
      <PersistentError message={joinError} />
      {notice && <Toast key={notice.id} message={notice.message} />}
      {showCreate && isStaff && <CreateAssessment onClose={() => setShowCreate(false)} onCreate={assessment => {
        setShowCreate(false);
        setItems(rows => [{ ...assessment, my_roles: ['manager'] }, ...rows]);
        setNotice({ id: assessment.id, message: t('assessments.created', { title: assessment.title }) });
      }} />}
      <div className="card">
        {loading ? (
          <div className="card-pad">{t('common.loading')}</div>
        ) : error ? null : items.length === 0 ? (
          <div className="card-pad" style={{ color: 'var(--text-soft)' }}>
            {t('assessments.empty')}
          </div>
        ) : (
          <table className="tbl">
            <thead>
              <tr>
                <th>{t('assessments.fieldTitle')}</th>
                <th>{t('assessments.fieldAccessMode')}</th>
                <th>{t('assessments.windowLabel')}</th>
                <th>{t('assessments.durationLabel')}</th>
                <th>{t('assessments.memberRole')}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {items.map((a) => {
                const status = getAssessmentStatus(a);
                const myRoles = a.my_roles ?? [];
                const isJoined = myRoles.includes('participant');
                return (
                  <ResourceRow key={a.id}>
                    <td>
                      <div><Link data-row-link className="font-semibold" to={managementMode
                        ? '/authoring/assessments/' + a.id : '/assessments/' + a.id}>{a.title}</Link></div>
                      <span
                        className={`badge ${status === 'active'
                          ? 'badge-ok'
                          : status === 'closed' || status === 'ended'
                            ? 'badge-err'
                            : 'badge-warn'
                          }`}
                      >
                        {status === 'active'
                          ? t('assessments.statusActive')
                          : status === 'upcoming'
                            ? t('assessments.statusUpcoming')
                            : status === 'closed'
                              ? t('assessments.statusClosed')
                              : t('assessments.statusEnded')}
                      </span>
                    </td>
                    <td>
                      <span className="badge">
                        {a.access_mode === 'public'
                          ? t('assessments.accessPublic')
                          : a.access_mode === 'invite_code'
                            ? t('assessments.accessInviteCode')
                            : t('assessments.accessRosterOnly')}
                      </span>
                    </td>
                    <td style={{ fontSize: '12.5px' }}>
                      <div>{formatDateTime(a.starts_at, locale)}</div>
                      <div style={{ color: 'var(--text-soft)' }}>{formatDateTime(a.ends_at, locale)}</div>
                    </td>
                    <td className="mono" style={{ fontSize: '13px' }}>
                      {a.duration_seconds
                        ? `${Math.round(a.duration_seconds / 60)} min`
                        : t('assessments.noDurationLimit')}
                    </td>
                    <td>
                      <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                        {myRoles.map((r) => (
                          <span key={r} className="badge badge-accent">
                            {r === 'manager'
                              ? t('assessments.roleManager')
                              : r === 'grader'
                                ? t('assessments.roleGrader')
                                : t('assessments.roleParticipant')}
                          </span>
                        ))}
                      </div>
                    </td>
                    <td>
                      <div style={{ display: 'flex', gap: '6px', alignItems: 'center', flexWrap: 'wrap' }}>
                        {!managementMode && user?.global_role === 'student' && !isJoined && a.access_mode === 'invite_code' &&
                          status !== 'ended' && status !== 'closed' && (
                          <>
                            <input
                              className="input mono"
                              style={{ width: '130px', padding: '4px 8px', fontSize: '12.5px' }}
                              placeholder={t('assessments.inviteCodePlaceholder')}
                              aria-label={t('assessments.fieldInviteCode')}
                              value={inviteCodes[a.id] || ''}
                              onChange={(e) =>
                                setInviteCodes((prev) => ({ ...prev, [a.id]: e.target.value }))
                              }
                            />
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={!!joining}
                              onClick={() => void handleJoin(a.id)}
                            >
                              {t('assessments.joinBtn')}
                            </button>
                          </>
                        )}
                        {(user?.global_role === 'admin' || myRoles.includes('manager') || myRoles.includes('grader')) && (
                          <Link className="btn btn-sm" to={'/review?assessmentId=' + a.id}>{t('assessments.openReviewWorkbench')}</Link>
                        )}
                      </div>
                    </td>
                  </ResourceRow>
                );
              })}
            </tbody>
          </table>
        )}

        <PersistentError message={moreError} />
        {!error && nextCursor && (
          <div className="card-pad" style={{ borderTop: '1px solid var(--border)', textAlign: 'center' }}>
            <button
              type="button"
              className="btn btn-sm"
              disabled={loadingMore}
              onClick={() => void handleLoadMore()}
            >
              {t('assessments.loadMore')}
            </button>
          </div>
        )}
      </div>
    </div>
  );
}
