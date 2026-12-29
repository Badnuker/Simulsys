import { useRef, useState, type FormEvent } from 'react';
import { NavLink } from 'react-router-dom';
import { adminApi } from '../../api/admin';
import { Dialog, DialogClose } from '../../components/ui/Dialog';
import { PersistentError, Toast } from '../../components/ui/Feedback';
import { useLocale } from '../../contexts/LocaleContext';
import type { EnrollmentTokenResponse, JudgeNodeView } from '../../types/api';
import { formatDateTime } from '../../utils/format';
import { useAdminActions } from './AdminActions';
import { AdminPluginsPage } from './AdminPluginsPage';
import { NodeTable } from './NodeTable';
import { useAdminQuery } from './useAdminQuery';
import './admin.css';

interface AdminNodesPageProps {
  initialTab?: 'nodes' | 'plugins';
}

export function AdminNodesPage({ initialTab = 'nodes' }: AdminNodesPageProps) {
  const { t } = useLocale();
  return <div className="admin-page" data-testid="admin-nodes-page">
    <h1 className="page-title">{t('admin.nodes.title')}</h1>
    <nav className="va-subtabs" aria-label={t('admin.nodes.title')}>
      <div className="va-subtab-list">
        <NavLink to="/admin/nodes" className="va-subtab" data-testid="admin-tab-nodes">{t('admin.nodes.tabNodes')}</NavLink>
        <NavLink to="/admin/plugins" className="va-subtab" data-testid="admin-tab-plugins">{t('admin.nodes.tabPlugins')}</NavLink>
      </div>
    </nav>
    {initialTab === 'plugins' ? <AdminPluginsPage /> : <Nodes />}
  </div>;
}

function Nodes() {
  const { t } = useLocale();
  const { confirm, feedback } = useAdminActions();
  const [issuing, setIssuing] = useState(false);
  const refreshButton = useRef<HTMLButtonElement>(null);
  const { data, refresh, loading, error } = useAdminQuery(adminApi.listNodes);

  function update(node: JudgeNodeView, revoke: boolean) {
    if (loading) return;
    const label = revoke ? t('admin.nodes.revokeNode')
      : node.draining ? t('admin.nodes.disableDrain') : t('admin.nodes.enableDrain');
    const warning = revoke ? t('admin.nodes.revokeWarning')
      : node.draining ? t('admin.nodes.resumeWarning') : t('admin.nodes.drainWarning');
    confirm({
      title: label + ' · ' + node.name,
      description: node.id + ' — ' + warning,
      confirmLabel: revoke ? t('admin.nodes.confirmRevoke') : label,
      returnFocus: revoke ? refreshButton : undefined,
      async run() {
        if (revoke) await adminApi.revokeNode(node.id);
        else await adminApi.setNodeDraining(node.id, !node.draining);
        refresh();
        return t('admin.nodes.updated', { name: node.name });
      },
    });
  }

  return <section className="card" aria-busy={loading}>
    {feedback}
    <div className="card-head admin-controls">
      <button className="btn btn-xs" ref={refreshButton} onClick={refresh}>{t('admin.nodes.refresh')}</button>
      <button className="btn btn-sm btn-primary" onClick={() => setIssuing(true)}>{t('admin.nodes.issueTokenButton')}</button>
    </div>
    {issuing && <EnrollmentDialog onClose={() => setIssuing(false)} />}
    <PersistentError message={error} onRetry={refresh} />
    {loading && !data && <div className="card-pad">{t('common.loading')}</div>}
    {data && <NodeTable nodes={data.nodes ?? []} actions={node => <div className="admin-controls">
      <button className="btn btn-xs" aria-disabled={loading} onClick={() => update(node, false)}>
        {node.draining ? t('admin.nodes.disableDrain') : t('admin.nodes.enableDrain')}
      </button>
      <button className="btn btn-xs" aria-disabled={loading} onClick={() => update(node, true)}>{t('admin.nodes.revokeNode')}</button>
    </div>} />}
  </section>;
}

function EnrollmentDialog({ onClose }: { onClose: () => void }) {
  const { locale, t } = useLocale();
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [token, setToken] = useState<EnrollmentTokenResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [copies, setCopies] = useState(0);

  async function issue(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      setToken(await adminApi.issueEnrollmentToken(note.trim(), 900));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusy(false);
    }
  }

  async function copy(value: string) {
    try {
      await navigator.clipboard.writeText(value);
      setError(null);
      setCopies(n => n + 1);
    } catch {
      setCopies(0);
      setError(t('admin.nodes.copyFailed'));
    }
  }

  return <Dialog open title={token ? t('admin.nodes.tokenOneTimeTitle') : t('admin.nodes.issueTokenTitle')}
    description={token ? t('admin.nodes.tokenOneTimeWarning') : t('admin.nodes.issueTokenHint')}
    dirty={!token && !!note} busy={busy} onClose={onClose}>
    <PersistentError message={error} />
    {token ? <>
      <code data-testid="enrollment-token-value">{token.enrollment_token}</code>
      <div className="admin-muted">{t('admin.nodes.tokenExpiresAt')}: {formatDateTime(token.expires_at, locale)}</div>
      <div className="ui-actions">
        <DialogClose className="btn">{t('common.dismiss')}</DialogClose>
        <button autoFocus className="btn btn-primary" onClick={() => copy(token.enrollment_token)}>{t('common.copy')}</button>
      </div>
      {copies > 0 && <Toast key={copies} message={t('common.copied')} />}
    </> : <form className="admin-form" onSubmit={issue}>
      <label>{t('admin.nodes.tokenNoteLabel')}
        <input className="input" value={note} onChange={e => setNote(e.target.value)} disabled={busy}
          placeholder={t('admin.nodes.tokenNotePlaceholder')} />
      </label>
      <div className="ui-actions">
        <DialogClose className="btn" disabled={busy}>{t('common.cancel')}</DialogClose>
        <button type="submit" className="btn btn-primary" disabled={busy}>
          {busy ? t('admin.nodes.issuingToken') : t('admin.nodes.issueTokenButton')}
        </button>
      </div>
    </form>}
  </Dialog>;
}
