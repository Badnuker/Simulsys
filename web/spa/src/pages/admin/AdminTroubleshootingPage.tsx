import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { adminApi } from '../../api/admin';
import { submissionsApi } from '../../api/submissions';
import { DiffLogViewerWidget } from '../../components/widgets/DiffLogViewerWidget';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type {
  AdminEvaluationWorkUnitsView,
  AdminWorkUnitTimelineItem,
  SubmissionView,
} from '../../types/api';
import { formatBytes, formatDateTime, verdictBadgeClass } from '../../utils/format';

function extractDiagnosticLogText(wu: AdminWorkUnitTimelineItem): string {
  const diag = wu.diagnostic_summary;
  if (!diag) {
    return '';
  }
  const parts: string[] = [];
  if (diag.message) {
    parts.push(diag.message);
  }
  if (diag.stderr_tail) {
    parts.push(diag.stderr_tail);
  }
  if (diag.details !== undefined && diag.details !== null) {
    parts.push(
      typeof diag.details === 'string' ? diag.details : JSON.stringify(diag.details, null, 2),
    );
  }
  return parts.join('\n\n');
}

export function AdminTroubleshootingPage() {
  const { locale, t } = useLocale();
  const [failedSubs, setFailedSubs] = useState<SubmissionView[]>([]);
  const [loadingList, setLoadingList] = useState(true);
  const [listError, setListError] = useState<string | null>(null);

  const [directEvalId, setDirectEvalId] = useState('');
  const [selectedEvalId, setSelectedEvalId] = useState<string | null>(null);
  const [timeline, setTimeline] = useState<AdminEvaluationWorkUnitsView | null>(null);
  const [loadingTimeline, setLoadingTimeline] = useState(false);
  const [timelineError, setTimelineError] = useState<string | null>(null);

  // Inline preview cache for 14d TTL diagnostic overflow artifacts keyed by work_unit_id
  const [overflowPreviews, setOverflowPreviews] = useState<Record<string, string>>({});
  const [loadingOverflowId, setLoadingOverflowId] = useState<string | null>(null);

  const loadFailedSubmissions = useCallback(async () => {
    setLoadingList(true);
    setListError(null);
    try {
      const res = await submissionsApi.list({ status: 'Failed', limit: 50 });
      setFailedSubs(res.submissions ?? []);
    } catch (err) {
      setListError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoadingList(false);
    }
  }, [t]);

  useEffect(() => {
    void loadFailedSubmissions();
  }, [loadFailedSubmissions]);

  const inspectEvaluation = useCallback(
    async (evaluationId: string) => {
      const trimmed = evaluationId.trim();
      if (!trimmed) {
        return;
      }
      setSelectedEvalId(trimmed);
      setLoadingTimeline(true);
      setTimelineError(null);
      setOverflowPreviews({});
      try {
        const view = await adminApi.getEvaluationWorkUnits(trimmed);
        setTimeline(view);
      } catch (err) {
        setTimeline(null);
        setTimelineError(err instanceof Error ? err.message : t('common.unknownError'));
      } finally {
        setLoadingTimeline(false);
      }
    },
    [t],
  );

  function handleDirectInspect(e: FormEvent) {
    e.preventDefault();
    void inspectEvaluation(directEvalId);
  }

  async function handleToggleOverflowPreview(wu: AdminWorkUnitTimelineItem) {
    const artifact = wu.diagnostic_overflow_artifact;
    if (!artifact) return;
    if (overflowPreviews[wu.work_unit_id] !== undefined) {
      setOverflowPreviews((prev) => {
        const next = { ...prev };
        delete next[wu.work_unit_id];
        return next;
      });
      return;
    }
    setLoadingOverflowId(wu.work_unit_id);
    try {
      const content = await adminApi.fetchDiagnosticOverflowContent(artifact.download_url);
      setOverflowPreviews((prev) => ({ ...prev, [wu.work_unit_id]: content }));
    } catch (err) {
      setTimelineError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoadingOverflowId(null);
    }
  }

  return (
    <div
      style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}
      data-testid="admin-diagnostics-page"
    >
      <div
        style={{
          display: 'flex',
          alignItems: 'flex-end',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap',
        }}
      >
        <div>
          <h1 style={{ margin: '0 0 4px', fontSize: '20px', fontWeight: 700 }}>
            {t('admin.diagnostics.title')}
          </h1>
          <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '14px' }}>
            {t('admin.diagnostics.subtitle')}
          </p>
        </div>
        <button type="button" className="btn btn-sm" onClick={() => void loadFailedSubmissions()}>
          {t('admin.diagnostics.refresh')}
        </button>
      </div>

      {/* Direct Evaluation ID Lookup */}
      <form
        className="card card-pad"
        onSubmit={handleDirectInspect}
        style={{ display: 'flex', gap: '10px', flexWrap: 'wrap', alignItems: 'center' }}
      >
        <input
          type="text"
          className="input mono"
          style={{ flex: 1, minWidth: '260px' }}
          value={directEvalId}
          onChange={(e) => setDirectEvalId(e.target.value)}
          placeholder={t('admin.diagnostics.directEvalPlaceholder')}
        />
        <button type="submit" className="btn btn-sm btn-primary" disabled={!directEvalId.trim()}>
          {t('admin.diagnostics.inspectButton')}
        </button>
      </form>

      {listError && (
        <div className="alert alert-err" role="alert">
          {listError}
        </div>
      )}

      {/* Failed Evaluations List */}
      <section className="card">
        <div className="card-head">
          <strong>{t('admin.diagnostics.failedListTitle')}</strong>
          <span className="badge badge-err mono">status=Failed ({failedSubs.length})</span>
        </div>
        {loadingList ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('common.loading')}
          </div>
        ) : failedSubs.length === 0 ? (
          <div className="card-pad" style={{ color: 'var(--text-soft)' }}>
            {t('admin.diagnostics.emptyFailed')}
          </div>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>{t('admin.diagnostics.colSubmission')}</th>
                  <th>{t('admin.diagnostics.colEvaluation')}</th>
                  <th>{t('admin.diagnostics.colProblem')}</th>
                  <th>{t('admin.diagnostics.colStatusVerdict')}</th>
                  <th>{t('admin.diagnostics.colCreatedAt')}</th>
                  <th>{t('admin.diagnostics.colAction')}</th>
                </tr>
              </thead>
              <tbody>
                {failedSubs.map((sub) => {
                  const evalId = sub.active_evaluation_id || '';
                  const isExpanded = Boolean(evalId && selectedEvalId === evalId);
                  const statusKey = `statuses.${sub.effective_status}` as TranslationKey;
                  const verdictKey = sub.effective_verdict
                    ? (`verdicts.${sub.effective_verdict}` as TranslationKey)
                    : null;
                  return (
                    <tr key={sub.id}>
                      <td className="mono" style={{ fontSize: '12.5px' }}>
                        {sub.id}
                      </td>
                      <td className="mono" style={{ fontSize: '12.5px' }}>
                        {evalId || '-'}
                      </td>
                      <td className="mono" style={{ fontSize: '12.5px' }}>
                        {sub.problem_id}
                      </td>
                      <td>
                        <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                          <span className="badge badge-err">{t(statusKey)}</span>
                          {verdictKey && (
                            <span className={verdictBadgeClass(sub.effective_verdict, sub.effective_status)}>
                              {t(verdictKey)}
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="mono" style={{ fontSize: '12.5px', whiteSpace: 'nowrap' }}>
                        {formatDateTime(sub.created_at, locale)}
                      </td>
                      <td>
                        <button
                          type="button"
                          className={`btn btn-xs ${isExpanded ? 'btn-primary' : ''}`}
                          disabled={!evalId}
                          data-testid={`expand-eval-${evalId}`}
                          onClick={() => {
                            if (isExpanded) {
                              setSelectedEvalId(null);
                              setTimeline(null);
                            } else if (evalId) {
                              void inspectEvaluation(evalId);
                            }
                          }}
                        >
                          {isExpanded
                            ? t('admin.diagnostics.collapseTimeline')
                            : t('admin.diagnostics.expandTimeline')}
                        </button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* Expanded Work Unit Attempt Timeline */}
      {selectedEvalId && (
        <section className="card" data-testid="work-unit-timeline-panel">
          <div className="card-head">
            <strong>{t('admin.diagnostics.timelineTitle')}</strong>
            <span className="badge mono">{selectedEvalId}</span>
          </div>
          <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
            {timelineError && (
              <div className="alert alert-err" role="alert">
                {timelineError}
              </div>
            )}
            {loadingTimeline ? (
              <div style={{ color: 'var(--text-muted)' }}>
                {t('admin.diagnostics.loadingTimeline')}
              </div>
            ) : !timeline || timeline.work_units.length === 0 ? (
              <div style={{ color: 'var(--text-soft)' }}>
                {t('admin.diagnostics.timelineEmpty')}
              </div>
            ) : (
              timeline.work_units.map((wu) => {
                const diag = wu.diagnostic_summary;
                const logText = extractDiagnosticLogText(wu);
                const overflow = wu.diagnostic_overflow_artifact;
                const previewContent = overflowPreviews[wu.work_unit_id];
                const isError = wu.status === 'Failed' || Boolean(diag?.error_category);

                return (
                  <div
                    key={wu.work_unit_id}
                    className={`admin-timeline-item${isError ? ' is-error' : ''}`}
                    data-testid={`timeline-wu-${wu.work_unit_id}`}
                  >
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: '8px',
                        flexWrap: 'wrap',
                      }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                        <strong className="mono">
                          {wu.stage_id} / {wu.unit_id}
                        </strong>
                        <span className="badge mono">{wu.execution_class}</span>
                        <span className={`badge ${isError ? 'badge-err' : 'badge-ok'}`}>
                          {wu.status}
                        </span>
                        {diag?.error_category && (
                          <span className="badge badge-err mono" data-testid="wu-error-category">
                            {diag.error_category}
                          </span>
                        )}
                      </div>
                      <span className="badge mono">
                        {t('admin.diagnostics.fieldAttempt')}: {wu.attempt_no} / {wu.max_attempts}
                      </span>
                    </div>

                    <div className="admin-meta-grid mono">
                      <div>
                        <span style={{ color: 'var(--text-soft)' }}>{t('admin.diagnostics.fieldStage')}: </span>
                        {wu.stage_id}
                      </div>
                      <div>
                        <span style={{ color: 'var(--text-soft)' }}>{t('admin.diagnostics.fieldUnit')}: </span>
                        {wu.unit_id}
                      </div>
                      <div>
                        <span style={{ color: 'var(--text-soft)' }}>{t('admin.diagnostics.fieldLease')}: </span>
                        {wu.lease_id || diag?.lease_id || '-'}
                      </div>
                      <div>
                        <span style={{ color: 'var(--text-soft)' }}>{t('admin.diagnostics.fieldNode')}: </span>
                        {wu.node_id || diag?.node_id || '-'}
                      </div>
                      <div>
                        <span style={{ color: 'var(--text-soft)' }}>{t('admin.diagnostics.fieldOutcome')}: </span>
                        {wu.unit_outcome || '-'}
                      </div>
                      <div>
                        <span style={{ color: 'var(--text-soft)' }}>{t('admin.diagnostics.fieldDispatchedAt')}: </span>
                        {formatDateTime(wu.dispatched_at, locale)}
                      </div>
                      <div>
                        <span style={{ color: 'var(--text-soft)' }}>{t('admin.diagnostics.fieldFinishedAt')}: </span>
                        {formatDateTime(wu.finished_at, locale)}
                      </div>
                    </div>

                    {diag?.attempts && diag.attempts.length > 0 && (
                      <div>
                        <div style={{ fontSize: '13px', fontWeight: 600, marginBottom: '6px' }}>
                          {t('admin.diagnostics.attemptsHistoryTitle')}
                        </div>
                        <div style={{ overflowX: 'auto' }}>
                          <table className="tbl">
                            <thead>
                              <tr>
                                <th>#</th>
                                <th>{t('admin.diagnostics.fieldNode')}</th>
                                <th>{t('admin.diagnostics.fieldLease')}</th>
                                <th>{t('admin.diagnostics.fieldErrorCategory')}</th>
                                <th>{t('admin.diagnostics.colCreatedAt')}</th>
                              </tr>
                            </thead>
                            <tbody>
                              {diag.attempts.map((att, idx) => (
                                <tr key={`${wu.work_unit_id}-att-${att.attempt_no}-${idx}`}>
                                  <td className="mono">{att.attempt_no}</td>
                                  <td className="mono">{att.node_id || '-'}</td>
                                  <td className="mono">{att.lease_id || '-'}</td>
                                  <td className="mono">{att.error_category || '-'}</td>
                                  <td className="mono">{formatDateTime(att.recorded_at, locale)}</td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        </div>
                      </div>
                    )}

                    {logText && (
                      <DiffLogViewerWidget
                        content={logText}
                        title={t('admin.diagnostics.redactedSummaryTitle')}
                        mode="log"
                        truncated={Boolean(diag?.overflow)}
                        maxHeight={260}
                      />
                    )}

                    {overflow && (
                      <div
                        style={{
                          padding: '10px 12px',
                          borderRadius: 'var(--radius-sm)',
                          border: '1px solid var(--border)',
                          background: 'var(--surface)',
                          display: 'flex',
                          flexDirection: 'column',
                          gap: '8px',
                        }}
                        data-testid="wu-overflow-artifact"
                      >
                        <div
                          style={{
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'space-between',
                            gap: '8px',
                            flexWrap: 'wrap',
                          }}
                        >
                          <div>
                            <div style={{ fontWeight: 600, fontSize: '13.5px' }}>
                              {t('admin.diagnostics.overflowTitle')}:{' '}
                              <span className="mono">{overflow.name}</span>
                            </div>
                            <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                              {formatBytes(overflow.size_bytes)} · SHA-256 {overflow.sha256.slice(0, 12)}
                              {overflow.expires_at
                                ? ` · ${t('admin.diagnostics.overflowExpires')}: ${formatDateTime(overflow.expires_at, locale)}`
                                : ''}
                            </div>
                          </div>
                          <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
                            <button
                              type="button"
                              className="btn btn-xs"
                              disabled={loadingOverflowId === wu.work_unit_id}
                              onClick={() => void handleToggleOverflowPreview(wu)}
                            >
                              {loadingOverflowId === wu.work_unit_id
                                ? t('admin.diagnostics.loadingOverflow')
                                : previewContent !== undefined
                                  ? t('admin.diagnostics.hideOverflow')
                                  : t('admin.diagnostics.previewOverflow')}
                            </button>
                            <a
                              href={overflow.download_url}
                              download={overflow.name}
                              className="btn btn-xs btn-primary"
                            >
                              {t('admin.diagnostics.downloadOverflow')}
                            </a>
                          </div>
                        </div>
                        {previewContent !== undefined && (
                          <DiffLogViewerWidget
                            content={previewContent}
                            title={overflow.name}
                            mode="log"
                            maxHeight={260}
                          />
                        )}
                      </div>
                    )}
                  </div>
                );
              })
            )}
          </div>
        </section>
      )}
    </div>
  );
}
