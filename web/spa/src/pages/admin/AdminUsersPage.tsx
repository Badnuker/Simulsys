import { useCallback, useEffect, useState, type ChangeEvent, type FormEvent } from 'react';
import { adminApi } from '../../api/admin';
import { useLocale } from '../../contexts/LocaleContext';
import type { GlobalRole, User } from '../../types/api';

const ROLES: readonly GlobalRole[] = ['admin', 'instructor', 'student'];

export function AdminUsersPage() {
  const { t } = useLocale();
  const [users, setUsers] = useState<User[]>([]);
  const [loadingUsers, setLoadingUsers] = useState(true);
  const [roleFilter, setRoleFilter] = useState('');
  const [activeFilter, setActiveFilter] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [successMsg, setSuccessMsg] = useState<string | null>(null);

  // Global settings
  const [selfRegEnabled, setSelfRegEnabled] = useState<boolean>(false);
  const [loadingSettings, setLoadingSettings] = useState(true);
  const [savingSettings, setSavingSettings] = useState(false);

  // Batch import
  const [importFormat, setImportFormat] = useState<'csv' | 'json'>('csv');
  const [importText, setImportText] = useState('');
  const [importing, setImporting] = useState(false);

  // Per-row action state
  const [busyUserId, setBusyUserId] = useState<string | null>(null);
  const [confirmDisableId, setConfirmDisableId] = useState<string | null>(null);

  const loadSettings = useCallback(async () => {
    setLoadingSettings(true);
    try {
      const res = await adminApi.getSettings();
      setSelfRegEnabled(Boolean(res.self_registration_enabled));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoadingSettings(false);
    }
  }, [t]);

  const loadUsers = useCallback(async () => {
    setLoadingUsers(true);
    setError(null);
    try {
      const res = await adminApi.listUsers({
        role: roleFilter || undefined,
        is_active: activeFilter || undefined,
      });
      setUsers(res.users ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setLoadingUsers(false);
    }
  }, [activeFilter, roleFilter, t]);

  useEffect(() => {
    void loadSettings();
  }, [loadSettings]);

  useEffect(() => {
    void loadUsers();
  }, [loadUsers]);

  async function handleToggleSelfReg() {
    setSavingSettings(true);
    setError(null);
    setSuccessMsg(null);
    try {
      const res = await adminApi.updateSettings(!selfRegEnabled);
      setSelfRegEnabled(Boolean(res.self_registration_enabled));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setSavingSettings(false);
    }
  }

  async function handleRoleChange(user: User, nextRole: GlobalRole) {
    if (user.global_role === nextRole) {
      return;
    }
    setBusyUserId(user.id);
    setError(null);
    setSuccessMsg(null);
    try {
      await adminApi.updateUser(user.id, { global_role: nextRole });
      await loadUsers();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusyUserId(null);
    }
  }

  async function handleSetActive(user: User, nextActive: boolean) {
    setBusyUserId(user.id);
    setError(null);
    setSuccessMsg(null);
    try {
      await adminApi.updateUser(user.id, { is_active: nextActive });
      setConfirmDisableId(null);
      await loadUsers();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setBusyUserId(null);
    }
  }

  function handleFileSelected(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    if (file.name.toLowerCase().endsWith('.json')) {
      setImportFormat('json');
    } else if (file.name.toLowerCase().endsWith('.csv')) {
      setImportFormat('csv');
    }
    const reader = new FileReader();
    reader.onload = () => {
      setImportText(typeof reader.result === 'string' ? reader.result : '');
    };
    reader.readAsText(file);
  }

  async function handleBatchImport(e: FormEvent) {
    e.preventDefault();
    setError(null);
    setSuccessMsg(null);
    const trimmed = importText.trim();
    if (!trimmed) {
      setError(t('admin.users.importEmptyError'));
      return;
    }
    setImporting(true);
    try {
      let res;
      if (importFormat === 'csv') {
        res = await adminApi.importUsersCSV(trimmed);
      } else {
        const parsed = JSON.parse(trimmed);
        res = await adminApi.importUsersJSON(parsed);
      }
      setSuccessMsg(t('admin.users.importSuccess', { count: res.imported_count }));
      setImportText('');
      await loadUsers();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setImporting(false);
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }} data-testid="admin-users-page">
      <div>
        <h1 style={{ margin: '0 0 4px', fontSize: '20px', fontWeight: 700 }}>
          {t('admin.users.title')}
        </h1>
        <p style={{ margin: 0, color: 'var(--text-muted)', fontSize: '14px' }}>
          {t('admin.users.subtitle')}
        </p>
      </div>

      {successMsg && (
        <div className="alert alert-ok" role="status">
          {successMsg}
        </div>
      )}
      {error && (
        <div className="alert alert-err" role="alert">
          {error}
        </div>
      )}

      {/* Global Settings Card */}
      <section className="card">
        <div className="card-head">
          <strong>{t('admin.users.settingsTitle')}</strong>
          <span className={`badge ${selfRegEnabled ? 'badge-ok' : 'badge-warn'}`}>
            {selfRegEnabled ? t('admin.users.selfRegEnabled') : t('admin.users.selfRegDisabled')}
          </span>
        </div>
        <div
          className="card-pad"
          style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '14px', flexWrap: 'wrap' }}
        >
          <div>
            <div style={{ fontWeight: 600 }}>{t('admin.users.selfRegLabel')}</div>
            <div style={{ fontSize: '13.5px', color: 'var(--text-muted)' }}>
              {t('admin.users.selfRegHint')}
            </div>
          </div>
          <button
            type="button"
            className={`btn btn-sm ${selfRegEnabled ? 'btn-danger' : 'btn-primary'}`}
            disabled={loadingSettings || savingSettings}
            onClick={() => void handleToggleSelfReg()}
            data-testid="toggle-self-registration"
          >
            {savingSettings
              ? t('admin.users.savingSettings')
              : selfRegEnabled
                ? t('admin.users.selfRegDisabled')
                : t('admin.users.selfRegEnabled')}
          </button>
        </div>
      </section>

      {/* Batch User Import Card */}
      <section className="card">
        <div className="card-head">
          <strong>{t('admin.users.importTitle')}</strong>
          <div style={{ display: 'flex', gap: '6px' }}>
            <button
              type="button"
              className={`btn btn-xs ${importFormat === 'csv' ? 'btn-primary' : ''}`}
              onClick={() => setImportFormat('csv')}
            >
              {t('admin.users.importFormatCSV')}
            </button>
            <button
              type="button"
              className={`btn btn-xs ${importFormat === 'json' ? 'btn-primary' : ''}`}
              onClick={() => setImportFormat('json')}
            >
              {t('admin.users.importFormatJSON')}
            </button>
          </div>
        </div>
        <form
          className="card-pad"
          onSubmit={handleBatchImport}
          style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}
        >
          <p style={{ margin: 0, fontSize: '13.5px', color: 'var(--text-muted)' }}>
            {t('admin.users.importHint')}
          </p>
          <textarea
            className="input mono"
            rows={5}
            value={importText}
            onChange={(e) => setImportText(e.target.value)}
            placeholder={
              importFormat === 'csv'
                ? 'username,email,display_name,password,global_role\nalice,alice@example.edu,Alice,Passw0rd123!,student'
                : '[{"username":"alice","email":"alice@example.edu","display_name":"Alice","password":"Passw0rd123!","global_role":"student"}]'
            }
            data-testid="batch-import-textarea"
          />
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '10px', flexWrap: 'wrap' }}>
            <label className="btn btn-xs" style={{ cursor: 'pointer' }}>
              <span>{t('admin.users.importFileButton')}</span>
              <input
                type="file"
                accept=".csv,.json"
                style={{ display: 'none' }}
                onChange={handleFileSelected}
              />
            </label>
            <button type="submit" className="btn btn-sm btn-primary" disabled={importing}>
              {importing ? t('admin.users.importing') : t('admin.users.importSubmitButton')}
            </button>
          </div>
        </form>
      </section>

      {/* Users List & Management Table */}
      <section className="card">
        <div className="card-head">
          <strong>{t('admin.users.listTitle')}</strong>
          <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
            <select
              className="input"
              style={{ width: 'auto', padding: '5px 10px', fontSize: '13px' }}
              value={roleFilter}
              onChange={(e) => setRoleFilter(e.target.value)}
              aria-label={t('admin.users.colRole')}
              data-testid="users-role-filter"
            >
              <option value="">{t('admin.users.filterAllRoles')}</option>
              {ROLES.map((r) => (
                <option key={r} value={r}>
                  {t(`roles.${r}`)}
                </option>
              ))}
            </select>
            <select
              className="input"
              style={{ width: 'auto', padding: '5px 10px', fontSize: '13px' }}
              value={activeFilter}
              onChange={(e) => setActiveFilter(e.target.value)}
              aria-label={t('admin.users.colStatus')}
              data-testid="users-active-filter"
            >
              <option value="">{t('admin.users.filterAllStatuses')}</option>
              <option value="true">{t('admin.users.filterActiveOnly')}</option>
              <option value="false">{t('admin.users.filterInactiveOnly')}</option>
            </select>
            <button type="button" className="btn btn-xs" onClick={() => void loadUsers()}>
              {t('admin.users.refresh')}
            </button>
          </div>
        </div>

        {loadingUsers ? (
          <div className="card-pad" style={{ color: 'var(--text-muted)' }}>
            {t('common.loading')}
          </div>
        ) : users.length === 0 ? (
          <div className="card-pad" style={{ color: 'var(--text-soft)' }}>
            {t('admin.users.empty')}
          </div>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table className="tbl">
              <thead>
                <tr>
                  <th>{t('admin.users.colUser')}</th>
                  <th>{t('admin.users.colEmail')}</th>
                  <th>{t('admin.users.colRole')}</th>
                  <th>{t('admin.users.colStatus')}</th>
                  <th>{t('admin.users.colActions')}</th>
                </tr>
              </thead>
              <tbody>
                {users.map((u) => {
                  const isBusy = busyUserId === u.id;
                  return (
                    <tr key={u.id}>
                      <td>
                        <div style={{ fontWeight: 600 }}>{u.display_name || u.username}</div>
                        <div className="mono" style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                          @{u.username}
                        </div>
                      </td>
                      <td className="mono" style={{ fontSize: '13px' }}>
                        {u.email}
                      </td>
                      <td>
                        <select
                          className="input"
                          style={{ width: 'auto', padding: '4px 8px', fontSize: '13px' }}
                          value={u.global_role}
                          disabled={isBusy}
                          aria-label={`${u.username} ${t('admin.users.colRole')}`}
                          onChange={(e) => void handleRoleChange(u, e.target.value as GlobalRole)}
                        >
                          {ROLES.map((r) => (
                            <option key={r} value={r}>
                              {t(`roles.${r}`)}
                            </option>
                          ))}
                        </select>
                      </td>
                      <td>
                        <span className={`badge ${u.is_active ? 'badge-ok' : 'badge-err'}`}>
                          {u.is_active ? t('common.active') : t('common.inactive')}
                        </span>
                      </td>
                      <td>
                        {u.is_active ? (
                          confirmDisableId === u.id ? (
                            <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                              <div style={{ display: 'flex', gap: '6px' }}>
                                <button
                                  type="button"
                                  className="btn btn-xs btn-danger"
                                  disabled={isBusy}
                                  onClick={() => void handleSetActive(u, false)}
                                >
                                  {t('admin.users.confirmDisable')}
                                </button>
                                <button
                                  type="button"
                                  className="btn btn-xs"
                                  disabled={isBusy}
                                  onClick={() => setConfirmDisableId(null)}
                                >
                                  {t('common.cancel')}
                                </button>
                              </div>
                              <span style={{ fontSize: '12px', color: 'var(--err)' }}>
                                {t('admin.users.disableSessionWarning')}
                              </span>
                            </div>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-xs btn-danger"
                              disabled={isBusy}
                              onClick={() => setConfirmDisableId(u.id)}
                            >
                              {t('admin.users.disableButton')}
                            </button>
                          )
                        ) : (
                          <button
                            type="button"
                            className="btn btn-xs"
                            disabled={isBusy}
                            onClick={() => void handleSetActive(u, true)}
                          >
                            {t('admin.users.enableButton')}
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
}
