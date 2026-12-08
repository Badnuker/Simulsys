import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { adminApi, type AuditLogQueryParams } from '../../api/admin';
import { useLocale } from '../../contexts/LocaleContext';
import type { AuditLogEntry } from '../../types/api';
import { formatDateTime } from '../../utils/format';

function toRFC3339(localDateTime: string): string | undefined {
  if (!localDateTime.trim()) {
    return undefined;
  }
  const d = new Date(localDateTime);
  if (Number.isNaN(d.getTime())) {
    return undefined;
  }
  return d.toISOString();
}

export function AdminAuditPage() {
  const { locale, t } = useLocale();
  const [logs, setLogs] = useState<AuditLogEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [exportingFormat, setExportingFormat] = useState<'json' | 'ndjson' | 'csv' | null>(null);
  const [error, setError] = useState<string | null>(null);

  const [fromInput, setFromInput] = useState('');
  const [toInput, setToInput] = useState('');
  const [action, setAction] = useState('');
  const [targetType, setTargetType] = useState('');
  const [targetId, setTargetId] = useState('');
  const [actorUserId, setActorUserId] = useState('');

  const buildParams = useCallback((): AuditLogQueryParams => {
    return {
      from: toRFC3339(fromInput),
      to: toRFC3339(toInput),
      action: action.trim() || undefined,
      target_type: targetType.trim() || undefined,
      target_id: targetId.trim() || undefined,
      actor_user_id: actorUserId.trim() || undefined,
      limit: 100,
    };
  }, [action, actorUserId, fromInput, targetId, targetType, toInput]);

  const fetchLogs = useCallback(
    async (params: AuditLogQueryParams) => {
      setLoading(true);
      setError(null);
      try {
        const res = await adminApi.listAuditLogs(params);
        setLogs(res.audit_logs ?? []);
      } catch (err) {
        setError(err instanceof Error ? err.message : t('common.unknownError'));
      } finally {
        setLoading(false);
      }
    },
    [t],
  );

  useEffect(() => {
    void fetchLogs({ limit: 100 });
  }, [fetchLogs]);

  function handleSearch(e: FormEvent) {
    e.preventDefault();
    void fetchLogs(buildParams());
  }

  function handleReset() {
    setFromInput('');
    setToInput('');
    setAction('');
    setTargetType('');
    setTargetId('');
    setActorUserId('');
    void fetchLogs({ limit: 100 });
  }

  async function handleExport(format: 'json' | 'ndjson' | 'csv') {
    setExportingFormat(format);
    setError(null);
    try {
      const { blob, filename } = await adminApi.exportAuditLogs(buildParams(), format);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setExportingFormat(null);
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }} data-testid="admin-audit-page">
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
            {t('admin.audit.title')}
          </h1>
          <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '14px' }}>
            {t('admin.audit.subtitle')}
          </p>
        </div>

        <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
          <button
            type="button"
            className="btn btn-sm"
            disabled={exportingFormat !== null}
            onClick={() => void handleExport('json')}
            data-testid="export-audit-json"
          >
            {exportingFormat === 'json' ? t('admin.audit.exporting') : t('admin.audit.exportJson')}
          </button>
          <button
            type="button"
            className="btn btn-sm"
            disabled={exportingFormat !== null}
            onClick={() => void handleExport('ndjson')}
            data-testid="export-audit-ndjson"
          >
            {exportingFormat === 'ndjson' ? t('admin.audit.exporting') : t('admin.audit.exportNdjson')}
          </button>
          <button
            type="button"
            className="btn btn-sm"
            disabled={exportingFormat !== null}
            onClick={() => void handleExport('csv')}
            data-testid="export-audit-csv"
          >
            {exportingFormat === 'csv' ? t('admin.audit.exporting') : t('admin.audit.exportCsv')}
          </button>
        </div>
      </div>

      {error && (
        <div className="alert alert-err" role="alert">
          {error}
        </div>
      )}

      {/* Filter Form */}
      <form className="card card-pad" onSubmit={handleSearch} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div className="admin-meta-grid">
          <label style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
            <span style={{ fontSize: '12.5px', fontWeight: 600 }}>{t('admin.audit.filterFrom')}</span>
            <input
              type="datetime-local"
              className="input"
              value={fromInput}
              onChange={(e) => setFromInput(e.target.value)}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
            <span style={{ fontSize: '12.5px', fontWeight: 600 }}>{t('admin.audit.filterTo')}</span>
            <input
              type="datetime-local"
              className="input"
              value={toInput}
              onChange={(e) => setToInput(e.target.value)}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
            <span style={{ fontSize: '12.5px', fontWeight: 600 }}>{t('admin.audit.filterAction')}</span>
            <input
              type="text"
              className="input mono"
              value={action}
              onChange={(e) => setAction(e.target.value)}
              placeholder={t('admin.audit.filterActionPlaceholder')}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
            <span style={{ fontSize: '12.5px', fontWeight: 600 }}>{t('admin.audit.filterTargetType')}</span>
            <input
              type="text"
              className="input mono"
              value={targetType}
              onChange={(e) => setTargetType(e.target.value)}
              placeholder={t('admin.audit.filterTargetTypePlaceholder')}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
            <span style={{ fontSize: '12.5px', fontWeight: 600 }}>{t('admin.audit.filterTargetId')}</span>
            <input
              type="text"
              className="input mono"
              value={targetId}
              onChange={(e) => setTargetId(e.target.value)}
              placeholder={t('admin.audit.filterTargetIdPlaceholder')}
            />
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
            <span style={{ fontSize: '12.5px', fontWeight: 600 }}>{t('admin.audit.filterActorId')}</span>
            <input
              type="text"
              className="input mono"
              value={actorUserId}
              onChange={(e) => setActorUserId(e.target.value)}
              placeholder={t('admin.audit.filterActorIdPlaceholder')}
            />
          </label>
        </div>
        <div style={{ display: 'flex', gap: '8px', alignItems: 'center' }}>
          <button type="submit" className="btn btn-sm btn-primary">
            {t('admin.audit.searchButton')}
          </button>
          <button type="button" className="btn btn-sm" onClick={handleReset}>
            {t('admin.audit.resetButton')}
          </button>
          <span style={{ marginLeft: 'auto', fontSize: '13px', color: 'var(--text-soft)' }}>
            {t('admin.audit.totalCount', { count: logs.length })}
          </span>
        </div>
      </form>

      {/* Audit Logs Table */}
      <section className="card">
        {loading ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('common.loading')}
          </div>
        ) : logs.length === 0 ? (
          <div className="card-pad" style={{ color: 'var(--text-soft)' }}>
            {t('admin.audit.empty')}
          </div>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>{t('admin.audit.colTime')}</th>
                  <th>{t('admin.audit.colActor')}</th>
                  <th>{t('admin.audit.colAction')}</th>
                  <th>{t('admin.audit.colTarget')}</th>
                  <th>{t('admin.audit.colIp')}</th>
                  <th>{t('admin.audit.colMetadata')}</th>
                </tr>
              </thead>
              <tbody>
                {logs.map((rec) => (
                  <tr key={rec.id}>
                    <td className="mono" style={{ fontSize: '12.5px', whiteSpace: 'nowrap' }}>
                      {formatDateTime(rec.created_at, locale)}
                    </td>
                    <td className="mono" style={{ fontSize: '12.5px' }}>
                      <div>{rec.actor_type}</div>
                      {rec.actor_user_id && (
                        <div style={{ color: 'var(--text-soft)' }}>{rec.actor_user_id}</div>
                      )}
                    </td>
                    <td>
                      <span className="badge badge-accent mono">{rec.action}</span>
                    </td>
                    <td className="mono" style={{ fontSize: '12.5px' }}>
                      <div>{rec.target_type}</div>
                      <div style={{ color: 'var(--text-soft)' }}>{rec.target_id}</div>
                    </td>
                    <td className="mono" style={{ fontSize: '12.5px' }}>
                      {rec.ip_address || '-'}
                    </td>
                    <td className="mono" style={{ fontSize: '12px', maxWidth: '340px', wordBreak: 'break-all' }}>
                      {JSON.stringify(rec.metadata ?? {})}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
}
