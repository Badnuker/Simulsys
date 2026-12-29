import { useCallback, useRef, useState } from 'react';
import { adminApi } from '../../api/admin';
import { submissionsApi } from '../../api/submissions';
import { ResourceRow } from '../../components/common/ResourceRow';
import { PersistentError } from '../../components/ui/Feedback';
import { DiffLogViewerWidget } from '../../components/widgets/DiffLogViewerWidget';
import { useLocale } from '../../contexts/LocaleContext';
import type { TranslationKey } from '../../i18n';
import type { AdminWorkUnitTimelineItem, DiagnosticOverflowArtifactRef } from '../../types/api';
import { formatBytes, formatDateTime, verdictBadgeClass } from '../../utils/format';
import { useAdminQuery } from './useAdminQuery';
import './admin.css';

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

function loadFailed() {
  return submissionsApi.list({ status: 'Failed', limit: 50 });
}

export function AdminTroubleshootingPage() {
  const { locale, t } = useLocale();
  const { data, loading, error, refresh } = useAdminQuery(loadFailed);
  const [directEvalId, setDirectEvalId] = useState('');
  const [selection, setSelection] = useState<{ id: string; opener: HTMLElement } | null>(null);
  const input = useRef<HTMLInputElement>(null);

  function close() {
    const opener = selection?.opener;
    setSelection(null);
    (opener?.isConnected ? opener : input.current)?.focus();
  }

  return <div className="admin-page" data-testid="admin-diagnostics-page">
    <div className="admin-toolbar">
      <h1 className="page-title">{t('admin.diagnostics.title')}</h1>
      <form className="admin-controls" onSubmit={event => {
        event.preventDefault();
        if (input.current && directEvalId.trim()) setSelection({ id: directEvalId.trim(), opener: input.current });
      }}>
        <input className="input mono" value={directEvalId} ref={input} onChange={e => setDirectEvalId(e.target.value)}
          aria-label={t('admin.diagnostics.colEvaluation')} placeholder={t('admin.diagnostics.colEvaluation')} />
        <button type="submit" className="btn btn-sm btn-primary" disabled={!directEvalId.trim()}>
          {t('admin.diagnostics.inspectButton')}
        </button>
      </form>
    </div>
    {selection && <Timeline key={selection.id} id={selection.id} onClose={close} />}
    <section className="card" aria-busy={loading}>
      <div className="card-head">
        <strong>{t('admin.diagnostics.failedListTitle')}{data && ' · ' + (data.submissions?.length ?? 0)}</strong>
        <button className="btn btn-xs" onClick={refresh}>{t('admin.diagnostics.refresh')}</button>
      </div>
      <PersistentError message={error} onRetry={refresh} />
      {loading && !data && <div className="card-pad">{t('common.loading')}</div>}
      {data && (!data.submissions?.length ? <div className="card-pad admin-muted">{t('admin.diagnostics.emptyFailed')}</div> : (
        <div className="admin-scroll">
          <table className="tbl">
            <thead><tr>
              <th>{t('admin.diagnostics.colSubmission')}</th>
              <th>{t('admin.diagnostics.colEvaluation')}</th>
              <th>{t('admin.diagnostics.colProblem')}</th>
              <th>{t('admin.diagnostics.colStatusVerdict')}</th>
              <th>{t('admin.diagnostics.colCreatedAt')}</th>
            </tr></thead>
            <tbody>{data.submissions.map(sub => {
              const id = sub.active_evaluation_id;
              return <ResourceRow key={sub.id} active={!!id}>
                <td className="mono">{sub.id}</td>
                <td>{id ? <button className="mono admin-detail" data-row-link data-testid={'expand-eval-' + id}
                  aria-expanded={selection?.id === id} onClick={event => {
                    if (selection?.id === id) close();
                    else setSelection({ id, opener: event.currentTarget });
                  }}>{id}</button> : '–'}</td>
                <td className="mono">{sub.problem_id}</td>
                <td>
                  <span className="badge badge-err">{t(`statuses.${sub.effective_status}` as TranslationKey)}</span>
                  {sub.effective_verdict && <span className={verdictBadgeClass(sub.effective_verdict, sub.effective_status)}>
                    {t(`verdicts.${sub.effective_verdict}` as TranslationKey)}
                  </span>}
                </td>
                <td>{formatDateTime(sub.created_at, locale)}</td>
              </ResourceRow>;
            })}</tbody>
          </table>
        </div>
      ))}
    </section>
  </div>;
}

function Timeline({ id, onClose }: { id: string; onClose: () => void }) {
  const { t } = useLocale();
  const { data, error, loading, refresh } = useAdminQuery(useCallback(() => adminApi.getEvaluationWorkUnits(id), [id]));
  return <section className="card" data-testid="work-unit-timeline-panel" onKeyDown={event => {
    if (event.key === 'Escape' && !event.defaultPrevented && !event.nativeEvent.isComposing) onClose();
  }}>
    <div className="card-head">
      <strong>{t('admin.diagnostics.timelineTitle')} · <span className="mono">{id}</span></strong>
      <button autoFocus className="btn btn-xs" onClick={onClose}>{t('admin.diagnostics.collapseTimeline')}</button>
    </div>
    <div className="card-pad admin-form">
      <PersistentError message={error} onRetry={refresh} />
      {loading && <div className="admin-muted">{t('admin.diagnostics.loadingTimeline')}</div>}
      {data && (!data.work_units?.length ? <div className="admin-muted">{t('admin.diagnostics.timelineEmpty')}</div>
        : data.work_units.map(unit => <WorkUnit key={unit.work_unit_id} wu={unit} />))}
    </div>
  </section>;
}

function WorkUnit({ wu }: { wu: AdminWorkUnitTimelineItem }) {
  const { locale, t } = useLocale();
  const diag = wu.diagnostic_summary;
  const logText = extractDiagnosticLogText(wu);
  const overflow = wu.diagnostic_overflow_artifact;
  const isError = wu.status === 'Failed' || Boolean(diag?.error_category);
  return <div className={isError ? 'admin-timeline-item is-error' : 'admin-timeline-item'} data-testid={'timeline-wu-' + wu.work_unit_id}>
    <div className="admin-toolbar">
      <div className="admin-controls">
        <strong className="mono">{wu.stage_id} / {wu.unit_id}</strong>
        <span className="badge mono">{wu.execution_class}</span>
        <span className={isError ? 'badge badge-err' : 'badge'}>{wu.status}</span>
        {diag?.error_category && <span className="badge badge-err mono" data-testid="wu-error-category">{diag.error_category}</span>}
      </div>
      <span className="badge mono">{t('admin.diagnostics.fieldAttempt')}: {wu.attempt_no} / {wu.max_attempts}</span>
    </div>
    <div className="admin-meta-grid mono">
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
    {overflow && <Overflow artifact={overflow} />}
  </div>;
}

function Overflow({ artifact }: { artifact: DiagnosticOverflowArtifactRef }) {
  const { locale, t } = useLocale();
  const [open, setOpen] = useState(false);
  return <div className="card card-pad" data-testid="wu-overflow-artifact">
    <div className="admin-toolbar">
      <div>
        <strong>{t('admin.diagnostics.overflowTitle')}: <span className="mono">{artifact.name}</span></strong>
        <div className="mono admin-muted">
          {formatBytes(artifact.size_bytes)} · SHA-256 {artifact.sha256.slice(0, 12)}
          {artifact.expires_at && ' · ' + t('admin.diagnostics.overflowExpires') + ': ' + formatDateTime(artifact.expires_at, locale)}
        </div>
      </div>
      <div className="admin-controls">
        <button className="btn btn-xs" aria-expanded={open} onClick={() => setOpen(prev => !prev)}>
          {open ? t('admin.diagnostics.hideOverflow') : t('admin.diagnostics.previewOverflow')}
        </button>
        <a href={artifact.download_url} download={artifact.name} className="btn btn-xs btn-primary">
          {t('admin.diagnostics.downloadOverflow')}
        </a>
      </div>
    </div>
    {open && <Preview artifact={artifact} />}
  </div>;
}

function Preview({ artifact }: { artifact: DiagnosticOverflowArtifactRef }) {
  const { t } = useLocale();
  const { data, loading, error, refresh } = useAdminQuery(useCallback(
    () => adminApi.fetchDiagnosticOverflowContent(artifact.download_url), [artifact.download_url],
  ));
  if (loading) return <div className="admin-muted">{t('admin.diagnostics.loadingOverflow')}</div>;
  if (data === undefined) return <PersistentError message={error} onRetry={refresh} />;
  return <DiffLogViewerWidget content={data} title={artifact.name} mode="log" maxHeight={260} />;
}
