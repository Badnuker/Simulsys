import { useCallback, useRef, useState, type FormEvent } from 'react';
import { adminApi } from '../../api/admin';
import { ConfirmDialog, Dialog, DialogClose } from '../../components/ui/Dialog';
import { PersistentError } from '../../components/ui/Feedback';
import { useLocale } from '../../contexts/LocaleContext';
import type { GlobalRole, User } from '../../types/api';
import { useAdminActions } from './AdminActions';
import { useAdminQuery } from './useAdminQuery';
import './admin.css';

const ROLES: readonly GlobalRole[] = ['admin', 'instructor', 'student'];

export function AdminUsersPage() {
  const { t } = useLocale();
  const { confirm, notify, feedback } = useAdminActions();
  const [role, setRole] = useState('');
  const [active, setActive] = useState('');
  const [importOpen, setImportOpen] = useState(false);
  const refreshButton = useRef<HTMLButtonElement>(null);
  const settings = useAdminQuery(adminApi.getSettings);
  const registration = settings.data?.self_registration_enabled;
  const registrationAction = registration ? t('admin.users.closeRegistration') : t('admin.users.openRegistration');
  const list = useAdminQuery(useCallback(() => adminApi.listUsers({ role, is_active: active }), [role, active]));

  function changeUser(user: User, nextRole?: GlobalRole) {
    if (list.loading) return;
    const name = user.username;
    const toggle = user.is_active ? t('admin.users.disableButton') : t('admin.users.enableButton');
    confirm({
      title: nextRole ? t('admin.users.changeRole', { name }) : toggle + ' · @' + name,
      description: nextRole ? t(`roles.${user.global_role}`) + ' → ' + t(`roles.${nextRole}`)
        : user.is_active ? t('admin.users.disableSessionWarning') : t('admin.users.enableWarning'),
      confirmLabel: nextRole ? t('admin.users.confirmRole') : user.is_active ? t('admin.users.confirmDisable') : toggle,
      returnFocus: (nextRole ? role : active) ? refreshButton : undefined,
      async run() {
        await adminApi.updateUser(user.id, nextRole ? { global_role: nextRole } : { is_active: !user.is_active });
        list.refresh();
        return t('admin.users.updated', { name });
      },
    });
  }

  return (
    <div className="admin-page" data-testid="admin-users-page">
      {feedback}
      <div className="admin-toolbar">
        <h1 className="page-title">{t('admin.users.title')}</h1>
        <button className="btn btn-sm btn-primary" data-testid="open-user-import" onClick={() => setImportOpen(true)}>
          {t('admin.users.importTitle')}
        </button>
      </div>
      {importOpen && <ImportUsers onClose={() => setImportOpen(false)} onSuccess={count => {
        setImportOpen(false);
        notify(t('admin.users.importSuccess', { count }));
        list.refresh();
      }} />}
      <PersistentError message={settings.error} onRetry={settings.refresh} />
      {registration !== undefined && <div className="admin-controls">
        <span className={registration ? 'badge badge-ok' : 'badge'}>
          {registration ? t('admin.users.selfRegEnabled') : t('admin.users.selfRegDisabled')}
        </span>
        <button className="btn btn-xs" data-testid="toggle-self-registration" aria-disabled={settings.loading}
          onClick={() => !settings.loading && confirm({
            title: registrationAction,
            description: t('admin.users.selfRegHint'),
            confirmLabel: registrationAction,
            async run() {
              const result = await adminApi.updateSettings(!registration);
              settings.refresh();
              return result.self_registration_enabled ? t('admin.users.selfRegEnabled') : t('admin.users.selfRegDisabled');
            },
          })}>{registrationAction}</button>
      </div>}
      <section className="card" aria-busy={list.loading}>
        <div className="card-head admin-controls">
          <div className="admin-controls">
            <select className="input" value={role} onChange={e => setRole(e.target.value)}
              aria-label={t('admin.users.colRole')} data-testid="users-role-filter">
              <option value="">{t('admin.users.filterAllRoles')}</option>
              {ROLES.map(r => <option key={r} value={r}>{t(`roles.${r}`)}</option>)}
            </select>
            <select className="input" value={active} onChange={e => setActive(e.target.value)}
              aria-label={t('admin.users.colStatus')} data-testid="users-active-filter">
              <option value="">{t('admin.users.filterAllStatuses')}</option>
              <option value="true">{t('admin.users.filterActiveOnly')}</option>
              <option value="false">{t('admin.users.filterInactiveOnly')}</option>
            </select>
          </div>
          <button className="btn btn-xs" ref={refreshButton} onClick={list.refresh}>{t('admin.users.refresh')}</button>
        </div>
        <PersistentError message={list.error} onRetry={list.refresh} />
        {!list.data ? list.loading && <div className="card-pad">{t('common.loading')}</div>
          : !list.data.users?.length ? <div className="card-pad admin-muted">{t('admin.users.empty')}</div> : (
          <div className="admin-scroll">
            <table className="tbl">
              <thead><tr>
                <th>{t('admin.users.colUser')}</th>
                <th>{t('admin.users.colEmail')}</th>
                <th>{t('admin.users.colRole')}</th>
                <th>{t('admin.users.colStatus')}</th>
                <th>{t('admin.users.colActions')}</th>
              </tr></thead>
              <tbody>{list.data.users.map(u => (
                <tr key={u.id}>
                  <td><strong>{u.display_name || u.username}</strong><div className="mono admin-muted">@{u.username}</div></td>
                  <td>{u.email}</td>
                  <td>
                    <select className="input" value={u.global_role} aria-disabled={list.loading}
                      aria-label={u.username + ' ' + t('admin.users.colRole')}
                      onChange={e => {
                        e.currentTarget.focus({ preventScroll: true });
                        changeUser(u, e.target.value as GlobalRole);
                      }}>
                      {ROLES.map(r => <option key={r} value={r}>{t(`roles.${r}`)}</option>)}
                    </select>
                  </td>
                  <td><span className={u.is_active ? 'badge badge-ok' : 'badge badge-err'}>
                    {u.is_active ? t('common.active') : t('common.inactive')}
                  </span></td>
                  <td><button className="btn btn-xs" onClick={() => changeUser(u)} aria-disabled={list.loading}>
                    {u.is_active ? t('admin.users.disableButton') : t('admin.users.enableButton')}
                  </button></td>
                </tr>
              ))}</tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
}

function ImportUsers({ onClose, onSuccess }: { onClose: () => void; onSuccess: (count: number) => void }) {
  const { t } = useLocale();
  const [format, setFormat] = useState('csv');
  const [text, setText] = useState('');
  const [replacement, setReplacement] = useState<File | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function loadFile(file: File) {
    setReplacement(null);
    setBusy(true);
    setError(null);
    try {
      const content = await file.text();
      setText(content);
      setFormat(file.name.toLowerCase().endsWith('.json') ? 'json' : 'csv');
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusy(false);
    }
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    const payload = text.trim();
    if (!payload) return setError(t('admin.users.importEmptyError'));
    setBusy(true);
    setError(null);
    try {
      const res = format === 'csv' ? await adminApi.importUsersCSV(payload)
        : await adminApi.importUsersJSON(JSON.parse(payload));
      onSuccess(res.imported_count);
    } catch (err) {
      setError(err instanceof SyntaxError ? t('admin.users.importJSONError')
        : err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusy(false);
    }
  }

  return <Dialog open title={t('admin.users.importTitle')} onClose={onClose} dirty={!!text} busy={busy}>
    <form className="admin-form" onSubmit={submit}>
      <div className="admin-controls">
        <select className="input" value={format} onChange={e => setFormat(e.target.value)} disabled={busy}
          aria-label={t('admin.users.importFormat')}>
          <option value="csv">{t('admin.users.importFormatCSV')}</option>
          <option value="json">{t('admin.users.importFormatJSON')}</option>
        </select>
        <input type="file" accept=".csv,.json" disabled={busy} aria-label={t('admin.users.importFileButton')}
          onChange={e => {
            const file = e.target.files?.[0];
            e.target.value = '';
            if (file) {
              if (text) setReplacement(file);
              else void loadFile(file);
            }
          }} />
      </div>
      <label>{t('admin.users.importHint')}
        <textarea className="input mono" rows={8} value={text} disabled={busy} spellCheck={false}
          aria-describedby={error ? 'import-error' : undefined} data-testid="batch-import-textarea"
          onChange={e => { setText(e.target.value); setError(null); }}
          placeholder={format === 'csv' ? 'username,email,display_name,password,global_role'
            : '[{"username":"alice","email":"alice@example.edu","display_name":"Alice","password":"…","global_role":"student"}]'} />
      </label>
      <PersistentError id="import-error" message={error} />
      <div className="ui-actions">
        <DialogClose className="btn" disabled={busy}>{t('common.cancel')}</DialogClose>
        <button type="submit" className="btn btn-primary" disabled={busy}>
          {busy ? t('admin.users.importing') : t('admin.users.importSubmitButton')}
        </button>
      </div>
    </form>
    {replacement && <ConfirmDialog open title={t('admin.users.replace')} description={replacement.name}
      confirmLabel={t('admin.users.replaceLabel')} onClose={() => setReplacement(null)} onConfirm={() => loadFile(replacement)} />}
  </Dialog>;
}
