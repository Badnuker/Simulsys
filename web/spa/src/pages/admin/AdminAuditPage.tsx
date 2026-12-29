import { useCallback, useState, type FormEvent } from 'react';
import { adminApi, type AuditLogQueryParams } from '../../api/admin';
import { ResourceRow } from '../../components/common/ResourceRow';
import { DialogClose, Sheet } from '../../components/ui/Dialog';
import { PersistentError, Toast } from '../../components/ui/Feedback';
import { Menu, MenuItem } from '../../components/ui/Menu';
import { useLocale } from '../../contexts/LocaleContext';
import type { AuditLogEntry } from '../../types/api';
import { formatDateTime } from '../../utils/format';
import { useAdminQuery } from './useAdminQuery';
import './admin.css';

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

type Format = 'json' | 'ndjson' | 'csv';
const initialFilters = { from: '', to: '', action: '', target_type: '', target_id: '', actor_user_id: '' };

export function AdminAuditPage() {
  const { locale, t } = useLocale();
  const [filters, setFilters] = useState(initialFilters);
  const [params, setParams] = useState<AuditLogQueryParams>({ limit: 100 });
  const [detail, setDetail] = useState<AuditLogEntry | null>(null);
  const [exporting, setExporting] = useState(false);
  const [download, setDownload] = useState(0);
  const [failure, setFailure] = useState<{ message: string; format: Format; params: AuditLogQueryParams } | null>(null);
  const { data, loading, error, refresh } = useAdminQuery(useCallback(() => adminApi.listAuditLogs(params), [params]));

  function buildParams(): AuditLogQueryParams {
    return {
      from: toRFC3339(filters.from), to: toRFC3339(filters.to), action: filters.action.trim(),
      target_type: filters.target_type.trim(), target_id: filters.target_id.trim(),
      actor_user_id: filters.actor_user_id.trim(), limit: 100,
    };
  }

  function search(event: FormEvent) {
    event.preventDefault();
    setParams(buildParams());
  }

  async function exportLogs(format: Format, request: AuditLogQueryParams) {
    setExporting(true);
    setFailure(null);
    try {
      const { blob, filename } = await adminApi.exportAuditLogs(request, format);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
      setDownload(id => id + 1);
    } catch (err) {
      setFailure({ message: err instanceof Error ? err.message : t('common.unknownError'), format, params: request });
    } finally {
      setExporting(false);
    }
  }

  const fields = [
    ['from', t('admin.audit.filterFrom')], ['to', t('admin.audit.filterTo')],
    ['action', t('admin.audit.filterAction'), t('admin.audit.filterActionPlaceholder')],
    ['target_type', t('admin.audit.filterTargetType'), t('admin.audit.filterTargetTypePlaceholder')],
    ['target_id', t('admin.audit.filterTargetId'), t('admin.audit.filterTargetIdPlaceholder')],
    ['actor_user_id', t('admin.audit.filterActorId'), t('admin.audit.filterActorIdPlaceholder')],
  ] as const;
  return <div className="admin-page" data-testid="admin-audit-page">
    {download > 0 && <Toast key={download} message={t('admin.audit.downloadStarted')} />}
    <div className="admin-toolbar">
      <h1 className="page-title">{t('admin.audit.title')}</h1>
      <Menu trigger={<button className="btn btn-sm" disabled={exporting}>
        {exporting ? t('admin.audit.exporting') : t('admin.audit.export')}
      </button>}>
        <MenuItem onSelect={() => exportLogs('csv', buildParams())}>{t('admin.audit.exportCsv')}</MenuItem>
        <MenuItem onSelect={() => exportLogs('json', buildParams())}>{t('admin.audit.exportJson')}</MenuItem>
        <MenuItem onSelect={() => exportLogs('ndjson', buildParams())}>{t('admin.audit.exportNdjson')}</MenuItem>
      </Menu>
    </div>
    {failure && <PersistentError message={failure.message} onRetry={() => exportLogs(failure.format, failure.params)} />}
    <form className="card card-pad admin-form" onSubmit={search}>
      <div className="admin-meta-grid">
        {fields.map(([name, label, hint]) => <label key={name}>{label}
          <input className="input" type={name === 'from' || name === 'to' ? 'datetime-local' : 'text'}
            value={filters[name]} onChange={e => setFilters({ ...filters, [name]: e.target.value })} placeholder={hint} />
        </label>)}
      </div>
      <div className="admin-controls">
        <button type="submit" className="btn btn-sm btn-primary">{t('admin.audit.searchButton')}</button>
        <button type="button" className="btn btn-sm" onClick={() => {
          setFilters(initialFilters);
          setParams({ limit: 100 });
        }}>{t('admin.audit.resetButton')}</button>
        {data && <span className="admin-muted">{t('admin.audit.totalCount', { count: data.audit_logs?.length ?? 0 })}</span>}
      </div>
    </form>
    <PersistentError message={error} onRetry={refresh} />
    {loading && <div className="card card-pad">{t('common.loading')}</div>}
    {data && (!data.audit_logs?.length ? <div className="card card-pad admin-muted">{t('admin.audit.empty')}</div> : (
      <div className="card admin-scroll">
        <table className="tbl">
          <thead><tr>
            <th>{t('admin.audit.colTime')}</th>
            <th>{t('admin.audit.colActor')}</th>
            <th>{t('admin.audit.colAction')}</th>
            <th>{t('admin.audit.colTarget')}</th>
            <th>{t('admin.audit.colIp')}</th>
          </tr></thead>
          <tbody>{data.audit_logs.map(rec => <ResourceRow key={rec.id}>
            <td>{formatDateTime(rec.created_at, locale)}</td>
            <td>{rec.actor_type}<div className="mono admin-muted">{rec.actor_user_id}</div></td>
            <td><button className="admin-detail mono" data-row-link onClick={event => {
              event.currentTarget.focus({ preventScroll: true });
              setDetail(rec);
            }}>{rec.action}</button></td>
            <td>{rec.target_type}<div className="mono admin-muted">{rec.target_id}</div></td>
            <td className="mono">{rec.ip_address || '–'}</td>
          </ResourceRow>)}</tbody>
        </table>
      </div>
    ))}
    {detail && <Sheet open title={detail.action} description={detail.id} onClose={() => setDetail(null)}>
      <div>{t('admin.audit.colTime')}: {formatDateTime(detail.created_at, locale)}</div>
      <div>{t('admin.audit.colActor')}: {detail.actor_type} {detail.actor_user_id}</div>
      <div>{t('admin.audit.colTarget')}: {detail.target_type} {detail.target_id}</div>
      <div>{t('admin.audit.colIp')}: {detail.ip_address || '–'}</div>
      <strong>{t('admin.audit.colMetadata')}</strong>
      <pre className="mono admin-json">{JSON.stringify(detail.metadata ?? {}, null, 2)}</pre>
      <DialogClose className="btn">{t('common.dismiss')}</DialogClose>
    </Sheet>}
  </div>;
}
