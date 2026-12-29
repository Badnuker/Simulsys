import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { assessmentsApi } from '../api/assessments';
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

export function AssessmentsPage({ managementMode = false }: { managementMode?: boolean }) {
  const { user } = useAuth();
  const { locale, t } = useLocale();
  const isStaff = user?.global_role === 'admin' || user?.global_role === 'instructor';

  const [items, setItems] = useState<AssessmentSummary[]>([]);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  // Join invite code per assessment
  const [inviteCodes, setInviteCodes] = useState<Record<string, string>>({});

  // Create Assessment form state
  const [showCreate, setShowCreate] = useState(false);
  const [creating, setCreating] = useState(false);
  const [title, setTitle] = useState('');
  const [descriptionMd, setDescriptionMd] = useState('');
  const [accessMode, setAccessMode] = useState<AssessmentAccessMode>('public');
  const [inviteCode, setInviteCode] = useState('');
  const [startsAt, setStartsAt] = useState(() => toLocalDateTimeInput(new Date()));
  const [endsAt, setEndsAt] = useState(() =>
    toLocalDateTimeInput(new Date(Date.now() + 7 * 86400 * 1000)),
  );
  const [durationSeconds, setDurationSeconds] = useState('');
  const [latePolicy, setLatePolicy] = useState<LatePolicy>('reject');
  const [lateDeadline, setLateDeadline] = useState('');
  const [latePenaltyKind, setLatePenaltyKind] = useState<'fixed' | 'step'>('fixed');
  const [latePenaltyRatio, setLatePenaltyRatio] = useState('0.2');
  const [latePenaltyStepSeconds, setLatePenaltyStepSeconds] = useState('3600');
  const [maxSubmissions, setMaxSubmissions] = useState('');
  const [cooldownSeconds, setCooldownSeconds] = useState('0');
  const [scoringAggregation, setScoringAggregation] = useState<ScoringAggregation>('best_score');
  const [duringVisibility, setDuringVisibility] =
    useState<VisibilityPolicy>('score_and_verdict_only');
  const [afterVisibility, setAfterVisibility] = useState<VisibilityPolicy>('full_feedback');
  const [shuffleItems, setShuffleItems] = useState(false);
  const [shuffleOptions, setShuffleOptions] = useState(false);

  const loadAssessments = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await assessmentsApi.list({ limit: 20 });
      setItems(res.assessments ?? []);
      setNextCursor(res.next_cursor ?? null);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoading(false);
    }
  }, [t]);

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
    try {
      const res = await assessmentsApi.list({ after: nextCursor, limit: 20 });
      setItems((prev) => [...prev, ...(res.assessments ?? [])]);
      setNextCursor(res.next_cursor ?? null);
    } finally {
      setLoadingMore(false);
    }
  }

  async function handleJoin(assessmentId: string) {
    setError(null);
    setNotice(null);
    try {
      await assessmentsApi.join(assessmentId, inviteCodes[assessmentId] || '');
      setNotice(t('assessments.joinedNotice'));
      await loadAssessments();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    }
  }

  async function handleCreate() {
    if (!title.trim() || creating) return;
    setCreating(true);
    setError(null);
    setNotice(null);
    try {
      const parsedDuration = durationSeconds.trim() ? Number(durationSeconds) : null;
      const parsedMaxSub = maxSubmissions.trim() ? Number(maxSubmissions) : null;
      const lateConfig =
        latePolicy === 'accept_with_penalty'
          ? {
              kind: latePenaltyKind,
              ratio: Number(latePenaltyRatio),
              ...(latePenaltyKind === 'step'
                ? { step_seconds: Number(latePenaltyStepSeconds) }
                : {}),
            }
          : {};

      const res = await assessmentsApi.create({
        title: title.trim(),
        description_md: descriptionMd,
        access_mode: accessMode,
        invite_code: accessMode === 'invite_code' ? inviteCode : undefined,
        starts_at: new Date(startsAt).toISOString(),
        ends_at: new Date(endsAt).toISOString(),
        duration_seconds: parsedDuration,
        late_policy: latePolicy,
        late_deadline:
          latePolicy !== 'reject' && lateDeadline ? new Date(lateDeadline).toISOString() : null,
        late_penalty_config: lateConfig,
        max_submissions: parsedMaxSub,
        cooldown_seconds: Number(cooldownSeconds) || 0,
        scoring_aggregation: scoringAggregation,
        during_assessment: duringVisibility,
        after_assessment: afterVisibility,
        shuffle_items: shuffleItems,
        shuffle_options: shuffleOptions,
      });
      setItems((prev) => [{ ...res.assessment, my_roles: ['manager'] }, ...prev]);
      setShowCreate(false);
      setTitle('');
      setDescriptionMd('');
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setCreating(false);
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
      <div
        className="card card-pad"
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap',
        }}
      >
        <div>
          <h1 style={{ margin: 0, fontSize: '20px', fontWeight: 700 }}>
            {managementMode ? t('assessments.authoringTitle') : t('assessments.title')}
          </h1>
          <div style={{ fontSize: '13.5px', color: 'var(--text-soft)', marginTop: '4px' }}>
            {t('assessments.subtitle')}
          </div>
        </div>
        {isStaff && (
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => setShowCreate((v) => !v)}
          >
            {t('assessments.createBtn')}
          </button>
        )}
      </div>

      {error && (
        <div className="alert alert-err" role="alert">
          {error}
        </div>
      )}
      {notice && <div className="alert alert-ok">{notice}</div>}

      {/* Create Assessment Form (Full Policy Knobs) */}
      {showCreate && isStaff && (
        <div className="card card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div style={{ fontWeight: 700, fontSize: '16px' }}>{t('assessments.createModalTitle')}</div>
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))',
              gap: '10px',
            }}
          >
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldTitle')}
              </div>
              <input className="input" value={title} onChange={(e) => setTitle(e.target.value)} />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldAccessMode')}
              </div>
              <select
                className="input"
                value={accessMode}
                onChange={(e) => setAccessMode(e.target.value as AssessmentAccessMode)}
              >
                <option value="public">{t('assessments.accessPublic')}</option>
                <option value="invite_code">{t('assessments.accessInviteCode')}</option>
                <option value="roster_only">{t('assessments.accessRosterOnly')}</option>
              </select>
            </label>
            {accessMode === 'invite_code' && (
              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('assessments.fieldInviteCode')}
                </div>
                <input
                  className="input mono"
                  value={inviteCode}
                  onChange={(e) => setInviteCode(e.target.value)}
                />
              </label>
            )}
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldStartsAt')}
              </div>
              <input
                type="datetime-local"
                className="input"
                value={startsAt}
                onChange={(e) => setStartsAt(e.target.value)}
              />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldEndsAt')}
              </div>
              <input
                type="datetime-local"
                className="input"
                value={endsAt}
                onChange={(e) => setEndsAt(e.target.value)}
              />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldDurationSeconds')}
              </div>
              <input
                type="number"
                min={1}
                className="input mono"
                value={durationSeconds}
                onChange={(e) => setDurationSeconds(e.target.value)}
              />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldLatePolicy')}
              </div>
              <select
                className="input"
                value={latePolicy}
                onChange={(e) => setLatePolicy(e.target.value as LatePolicy)}
              >
                <option value="reject">{t('assessments.lateReject')}</option>
                <option value="accept_no_penalty">{t('assessments.lateNoPenalty')}</option>
                <option value="accept_with_penalty">{t('assessments.lateWithPenalty')}</option>
              </select>
            </label>
            {latePolicy !== 'reject' && (
              <label>
                <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                  {t('assessments.fieldLateDeadline')}
                </div>
                <input
                  type="datetime-local"
                  className="input"
                  value={lateDeadline}
                  onChange={(e) => setLateDeadline(e.target.value)}
                />
              </label>
            )}
            {latePolicy === 'accept_with_penalty' && (
              <>
                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('assessments.fieldLatePenaltyKind')}
                  </div>
                  <select
                    className="input"
                    value={latePenaltyKind}
                    onChange={(e) => setLatePenaltyKind(e.target.value as 'fixed' | 'step')}
                  >
                    <option value="fixed">{t('assessments.penaltyFixed')}</option>
                    <option value="step">{t('assessments.penaltyStep')}</option>
                  </select>
                </label>
                <label>
                  <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                    {t('assessments.fieldLatePenaltyRatio')}
                  </div>
                  <input
                    type="number"
                    step="0.05"
                    min="0.01"
                    max="1"
                    className="input mono"
                    value={latePenaltyRatio}
                    onChange={(e) => setLatePenaltyRatio(e.target.value)}
                  />
                </label>
                {latePenaltyKind === 'step' && (
                  <label>
                    <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                      {t('assessments.fieldLatePenaltyStepSeconds')}
                    </div>
                    <input
                      type="number"
                      min="1"
                      className="input mono"
                      value={latePenaltyStepSeconds}
                      onChange={(e) => setLatePenaltyStepSeconds(e.target.value)}
                    />
                  </label>
                )}
              </>
            )}
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldMaxSubmissions')}
              </div>
              <input
                type="number"
                min={1}
                className="input mono"
                value={maxSubmissions}
                onChange={(e) => setMaxSubmissions(e.target.value)}
              />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldCooldownSeconds')}
              </div>
              <input
                type="number"
                min={0}
                className="input mono"
                value={cooldownSeconds}
                onChange={(e) => setCooldownSeconds(e.target.value)}
              />
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldScoringAggregation')}
              </div>
              <select
                className="input"
                value={scoringAggregation}
                onChange={(e) => setScoringAggregation(e.target.value as ScoringAggregation)}
              >
                <option value="best_score">{t('assessments.aggBestScore')}</option>
                <option value="latest_submission">{t('assessments.aggLatest')}</option>
              </select>
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldDuringVisibility')}
              </div>
              <select
                className="input"
                value={duringVisibility}
                onChange={(e) => setDuringVisibility(e.target.value as VisibilityPolicy)}
              >
                <option value="none">{t('assessments.visNone')}</option>
                <option value="score_and_verdict_only">{t('assessments.visScoreVerdict')}</option>
                <option value="case_summary">{t('assessments.visCaseSummary')}</option>
                <option value="full_feedback">{t('assessments.visFull')}</option>
              </select>
            </label>
            <label>
              <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
                {t('assessments.fieldAfterVisibility')}
              </div>
              <select
                className="input"
                value={afterVisibility}
                onChange={(e) => setAfterVisibility(e.target.value as VisibilityPolicy)}
              >
                <option value="none">{t('assessments.visNone')}</option>
                <option value="score_and_verdict_only">{t('assessments.visScoreVerdict')}</option>
                <option value="case_summary">{t('assessments.visCaseSummary')}</option>
                <option value="full_feedback">{t('assessments.visFull')}</option>
              </select>
            </label>
          </div>
          <div style={{ display: 'flex', gap: '16px', flexWrap: 'wrap', alignItems: 'center' }}>
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13px', cursor: 'pointer' }}>
              <input
                type="checkbox"
                checked={shuffleItems}
                onChange={(e) => setShuffleItems(e.target.checked)}
                data-testid="assessment-create-shuffle-items"
              />
              <span>{t('assessments.shuffleItemsLabel')}</span>
            </label>
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '13px', cursor: 'pointer' }}>
              <input
                type="checkbox"
                checked={shuffleOptions}
                onChange={(e) => setShuffleOptions(e.target.checked)}
                data-testid="assessment-create-shuffle-options"
              />
              <span>{t('assessments.shuffleOptionsLabel')}</span>
            </label>
          </div>
          <label>
            <div style={{ fontSize: '12.5px', fontWeight: 600, marginBottom: '4px' }}>
              {t('assessments.fieldDescription')}
            </div>
            <textarea
              className="input"
              rows={3}
              value={descriptionMd}
              onChange={(e) => setDescriptionMd(e.target.value)}
            />
          </label>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn btn-sm" onClick={() => setShowCreate(false)}>
              {t('authoring.cancel')}
            </button>
            <button
              type="button"
              className="btn btn-sm btn-primary"
              disabled={creating}
              onClick={() => void handleCreate()}
            >
              {t('assessments.createBtn')}
            </button>
          </div>
        </div>
      )}

      {/* Assessments Table */}
      <div className="card">
        {loading ? (
          <div className="card-pad">{t('common.loading')}</div>
        ) : items.length === 0 ? (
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
                const isJoined =
                  myRoles.includes('participant') ||
                  myRoles.includes('manager') ||
                  myRoles.includes('grader');
                return (
                  <tr key={a.id}>
                    <td>
                      <div style={{ fontWeight: 600 }}>{a.title}</div>
                      <span
                        className={`badge ${
                          status === 'active'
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
                        {user?.global_role === 'student' && !isJoined && a.access_mode === 'invite_code' && (
                          <>
                            <input
                              className="input mono"
                              style={{ width: '130px', padding: '4px 8px', fontSize: '12.5px' }}
                              placeholder={t('assessments.inviteCodePlaceholder')}
                              value={inviteCodes[a.id] || ''}
                              onChange={(e) =>
                                setInviteCodes((prev) => ({ ...prev, [a.id]: e.target.value }))
                              }
                            />
                            <button
                              type="button"
                              className="btn btn-sm"
                              onClick={() => void handleJoin(a.id)}
                            >
                              {t('assessments.joinBtn')}
                            </button>
                          </>
                        )}
                        <Link
                          className="btn btn-sm btn-primary"
                          to={
                            managementMode
                              ? `/authoring/assessments/${a.id}`
                              : `/assessments/${a.id}`
                          }
                        >
                          {t('assessments.enterBtn')}
                        </Link>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}

        {nextCursor && (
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
