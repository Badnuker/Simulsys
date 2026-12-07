import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { useNavigate } from 'react-router-dom';
import * as authApi from '../api/auth';
import { ApiError } from '../api/client';
import * as tokenApi from '../api/tokens';
import { CheckIcon, CopyIcon, KeyIcon, ShieldIcon, UserIcon } from '../components/icons/Icons';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import type { TranslationKey } from '../i18n';
import { ALL_PAT_SCOPES, type APIToken, type PATScope } from '../types/api';

type ExpiryPreset = '7d' | '30d' | '90d' | '365d' | 'custom';

const EXPIRY_SECONDS: Record<Exclude<ExpiryPreset, 'custom'>, number> = {
  '7d': 7 * 24 * 3600,
  '30d': 30 * 24 * 3600,
  '90d': 90 * 24 * 3600,
  '365d': 365 * 24 * 3600,
};

function formatDateTime(iso: string, locale: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) {
    return iso;
  }
  return date.toLocaleString(locale, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function getTokenStatus(tok: APIToken): 'revoked' | 'expired' | 'active' {
  if (tok.revoked_at) {
    return 'revoked';
  }
  if (new Date(tok.expires_at).getTime() <= Date.now()) {
    return 'expired';
  }
  return 'active';
}

export function ProfilePage() {
  const { user, clearLocalSession } = useAuth();
  const { locale, t } = useLocale();
  const navigate = useNavigate();

  // Change password state
  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmNewPassword, setConfirmNewPassword] = useState('');
  const [pwSubmitting, setPwSubmitting] = useState(false);
  const [pwError, setPwError] = useState<string | null>(null);

  // PAT state
  const [tokens, setTokens] = useState<APIToken[]>([]);
  const [tokensLoading, setTokensLoading] = useState(true);
  const [tokensError, setTokensError] = useState<string | null>(null);

  const [patName, setPatName] = useState('');
  const [patScopes, setPatScopes] = useState<PATScope[]>([]);
  const [expiryPreset, setExpiryPreset] = useState<ExpiryPreset>('30d');
  const [customExpiry, setCustomExpiry] = useState('');
  const [patCreating, setPatCreating] = useState(false);
  const [patFormError, setPatFormError] = useState<string | null>(null);
  const [newlyIssuedToken, setNewlyIssuedToken] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  const [confirmRevokeId, setConfirmRevokeId] = useState<string | null>(null);
  const [revokingId, setRevokingId] = useState<string | null>(null);

  const loadTokens = useCallback(async () => {
    setTokensLoading(true);
    setTokensError(null);
    try {
      const res = await tokenApi.listTokens();
      setTokens(res.api_tokens ?? []);
    } catch (err) {
      setTokensError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setTokensLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void loadTokens();
  }, [loadTokens]);

  if (!user) {
    return null;
  }

  const availableScopes: readonly PATScope[] =
    user.global_role === 'admin'
      ? ALL_PAT_SCOPES
      : ALL_PAT_SCOPES.filter((scope) => scope !== 'admin');

  const roleLabelKey = `roles.${user.global_role}` as TranslationKey;

  async function handleChangePassword(e: FormEvent) {
    e.preventDefault();
    setPwError(null);

    if (!currentPassword || !newPassword) {
      setPwError(t('auth.requiredFields'));
      return;
    }
    if (newPassword.length < 8) {
      setPwError(t('auth.passwordTooShort'));
      return;
    }
    if (newPassword !== confirmNewPassword) {
      setPwError(t('auth.passwordMismatch'));
      return;
    }

    setPwSubmitting(true);
    try {
      await authApi.changePassword(currentPassword, newPassword);
      clearLocalSession('password_changed');
      navigate('/login', { replace: true });
    } catch (err) {
      if (err instanceof ApiError && err.code === 'UNAUTHORIZED') {
        setPwError(t('profile.currentPasswordInvalid'));
      } else if (err instanceof ApiError) {
        setPwError(err.message || t('common.unknownError'));
      } else {
        setPwError(t('common.networkError'));
      }
    } finally {
      setPwSubmitting(false);
    }
  }

  function toggleScope(scope: PATScope) {
    setPatScopes((prev) =>
      prev.includes(scope) ? prev.filter((item) => item !== scope) : [...prev, scope],
    );
  }

  async function handleCreateToken(e: FormEvent) {
    e.preventDefault();
    setPatFormError(null);

    if (!patName.trim()) {
      setPatFormError(t('profile.patNameRequired'));
      return;
    }
    if (patScopes.length === 0) {
      setPatFormError(t('profile.patScopeRequired'));
      return;
    }

    let payload: Parameters<typeof tokenApi.createToken>[0];
    if (expiryPreset === 'custom') {
      const parsed = new Date(customExpiry);
      if (!customExpiry || Number.isNaN(parsed.getTime()) || parsed.getTime() <= Date.now()) {
        setPatFormError(t('profile.patExpiryInvalid'));
        return;
      }
      payload = {
        name: patName.trim(),
        scopes: patScopes,
        expires_at: parsed.toISOString(),
      };
    } else {
      payload = {
        name: patName.trim(),
        scopes: patScopes,
        expires_in_seconds: EXPIRY_SECONDS[expiryPreset],
      };
    }

    setPatCreating(true);
    try {
      const created = await tokenApi.createToken(payload);
      setNewlyIssuedToken(created.token);
      setCopied(false);
      setPatName('');
      setPatScopes([]);
      setTokens((prev) => [created.api_token, ...prev]);
    } catch (err) {
      setPatFormError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setPatCreating(false);
    }
  }

  async function handleCopyToken() {
    if (!newlyIssuedToken) return;
    try {
      await navigator.clipboard.writeText(newlyIssuedToken);
      setCopied(true);
    } catch {
      // Clipboard API may be unavailable in non-secure contexts.
    }
  }

  async function handleRevokeToken(tokenId: string) {
    setRevokingId(tokenId);
    setTokensError(null);
    try {
      await tokenApi.revokeToken(tokenId);
      setConfirmRevokeId(null);
      await loadTokens();
    } catch (err) {
      setTokensError(err instanceof Error ? err.message : t('common.unknownError'));
    } finally {
      setRevokingId(null);
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '20px', width: '100%' }}>
      <div>
        <h1 style={{ margin: 0, fontSize: '20px', fontWeight: 700 }}>{t('profile.title')}</h1>
        <p style={{ margin: '4px 0 0', color: 'var(--text-muted)', fontSize: '14px' }}>
          {t('profile.subtitle')}
        </p>
      </div>

      {/* Top row: Account Overview + Change Password */}
      <div
        style={{
          display: 'grid',
          gridTemplateColumns: 'repeat(auto-fit, minmax(360px, 1fr))',
          gap: '20px',
          alignItems: 'start',
        }}
      >
        <section className="card">
          <div className="card-head">
            <h2
              style={{
                margin: 0,
                fontSize: '15.5px',
                fontWeight: 700,
                display: 'inline-flex',
                alignItems: 'center',
                gap: '8px',
              }}
            >
              <UserIcon size={16} />
              <span>{t('profile.accountCardTitle')}</span>
            </h2>
            <span className={`badge ${user.is_active ? 'badge-ok' : 'badge-err'}`}>
              {user.is_active ? t('common.active') : t('common.inactive')}
            </span>
          </div>

          <div className="card-pad">
            <dl
              style={{
                margin: 0,
                display: 'grid',
                gridTemplateColumns: '120px 1fr',
                rowGap: '12px',
                columnGap: '12px',
              }}
            >
              <dt style={{ color: 'var(--text-soft)', fontSize: '13.5px' }}>
                {t('profile.username')}
              </dt>
              <dd className="mono" style={{ margin: 0, fontWeight: 600 }}>
                {user.username}
              </dd>

              <dt style={{ color: 'var(--text-soft)', fontSize: '13.5px' }}>
                {t('profile.displayName')}
              </dt>
              <dd style={{ margin: 0 }}>{user.display_name || user.username}</dd>

              <dt style={{ color: 'var(--text-soft)', fontSize: '13.5px' }}>{t('profile.email')}</dt>
              <dd className="mono" style={{ margin: 0 }}>
                {user.email}
              </dd>

              <dt style={{ color: 'var(--text-soft)', fontSize: '13.5px' }}>
                {t('profile.globalRole')}
              </dt>
              <dd style={{ margin: 0 }}>
                <span className="badge badge-accent">{t(roleLabelKey)}</span>
              </dd>
            </dl>
          </div>
        </section>

        <section className="card">
          <div className="card-head">
            <h2
              style={{
                margin: 0,
                fontSize: '15.5px',
                fontWeight: 700,
                display: 'inline-flex',
                alignItems: 'center',
                gap: '8px',
              }}
            >
              <ShieldIcon size={16} />
              <span>{t('profile.passwordCardTitle')}</span>
            </h2>
          </div>

          <div className="card-pad">
            <p style={{ margin: '0 0 14px', fontSize: '13.5px', color: 'var(--text-muted)' }}>
              {t('profile.passwordCardHint')}
            </p>

            {pwError && (
              <div className="alert alert-err" role="alert" style={{ marginBottom: '14px' }}>
                {pwError}
              </div>
            )}

            <form onSubmit={handleChangePassword} noValidate>
              <div style={{ marginBottom: '12px' }}>
                <label
                  htmlFor="pw-current"
                  style={{
                    display: 'block',
                    fontSize: '13px',
                    fontWeight: 600,
                    color: 'var(--text-muted)',
                    marginBottom: '5px',
                  }}
                >
                  {t('profile.currentPasswordLabel')}
                </label>
                <input
                  id="pw-current"
                  type="password"
                  autoComplete="current-password"
                  className="input"
                  value={currentPassword}
                  onChange={(e) => setCurrentPassword(e.target.value)}
                  disabled={pwSubmitting}
                  required
                />
              </div>

              <div style={{ marginBottom: '12px' }}>
                <label
                  htmlFor="pw-new"
                  style={{
                    display: 'block',
                    fontSize: '13px',
                    fontWeight: 600,
                    color: 'var(--text-muted)',
                    marginBottom: '5px',
                  }}
                >
                  {t('profile.newPasswordLabel')}
                </label>
                <input
                  id="pw-new"
                  type="password"
                  autoComplete="new-password"
                  className="input"
                  placeholder={t('profile.newPasswordHint')}
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  disabled={pwSubmitting}
                  required
                />
              </div>

              <div style={{ marginBottom: '16px' }}>
                <label
                  htmlFor="pw-confirm"
                  style={{
                    display: 'block',
                    fontSize: '13px',
                    fontWeight: 600,
                    color: 'var(--text-muted)',
                    marginBottom: '5px',
                  }}
                >
                  {t('profile.confirmNewPasswordLabel')}
                </label>
                <input
                  id="pw-confirm"
                  type="password"
                  autoComplete="new-password"
                  className="input"
                  value={confirmNewPassword}
                  onChange={(e) => setConfirmNewPassword(e.target.value)}
                  disabled={pwSubmitting}
                  required
                />
              </div>

              <button type="submit" className="btn btn-primary" disabled={pwSubmitting}>
                {pwSubmitting ? t('profile.changingPassword') : t('profile.changePasswordButton')}
              </button>
            </form>
          </div>
        </section>
      </div>

      {/* Personal API Tokens Management */}
      <section className="card">
        <div className="card-head">
          <h2
            style={{
              margin: 0,
              fontSize: '15.5px',
              fontWeight: 700,
              display: 'inline-flex',
              alignItems: 'center',
              gap: '8px',
            }}
          >
            <KeyIcon size={16} />
            <span>{t('profile.patCardTitle')}</span>
          </h2>
          <span className="badge mono">{tokens.length}</span>
        </div>

        <div className="card-pad" style={{ display: 'flex', flexDirection: 'column', gap: '20px' }}>
          <p style={{ margin: 0, fontSize: '13.5px', color: 'var(--text-muted)' }}>
            {t('profile.patCardHint')}
          </p>

          {newlyIssuedToken && (
            <div className="alert alert-ok" role="status" data-testid="pat-onetime-banner">
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: '12px',
                  flexWrap: 'wrap',
                  marginBottom: '8px',
                }}
              >
                <strong>{t('profile.patOneTimeTitle')}</strong>
                <div style={{ display: 'flex', gap: '8px' }}>
                  <button type="button" className="btn btn-xs" onClick={handleCopyToken}>
                    {copied ? <CheckIcon size={13} /> : <CopyIcon size={13} />}
                    <span>{copied ? t('common.copied') : t('common.copy')}</span>
                  </button>
                  <button
                    type="button"
                    className="btn btn-xs"
                    onClick={() => setNewlyIssuedToken(null)}
                  >
                    {t('common.dismiss')}
                  </button>
                </div>
              </div>
              <p style={{ margin: '0 0 8px', fontSize: '13px' }}>{t('profile.patOneTimeWarning')}</p>
              <code
                style={{
                  display: 'block',
                  padding: '10px 12px',
                  borderRadius: 'var(--radius-sm)',
                  background: 'var(--code-bg)',
                  color: 'var(--code-text)',
                  wordBreak: 'break-all',
                  fontSize: '13px',
                }}
              >
                {newlyIssuedToken}
              </code>
            </div>
          )}

          {/* Create PAT Form */}
          <form
            onSubmit={handleCreateToken}
            noValidate
            style={{
              padding: '16px',
              borderRadius: 'var(--radius)',
              border: '1px solid var(--border)',
              background: 'var(--surface-subtle)',
            }}
          >
            <h3 style={{ margin: '0 0 12px', fontSize: '14.5px', fontWeight: 700 }}>
              {t('profile.patCreateTitle')}
            </h3>

            {patFormError && (
              <div className="alert alert-err" role="alert" style={{ marginBottom: '12px' }}>
                {patFormError}
              </div>
            )}

            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))',
                gap: '14px',
                marginBottom: '14px',
              }}
            >
              <div>
                <label
                  htmlFor="pat-name"
                  style={{
                    display: 'block',
                    fontSize: '13px',
                    fontWeight: 600,
                    color: 'var(--text-muted)',
                    marginBottom: '5px',
                  }}
                >
                  {t('profile.patNameLabel')}
                </label>
                <input
                  id="pat-name"
                  type="text"
                  className="input"
                  placeholder={t('profile.patNamePlaceholder')}
                  value={patName}
                  onChange={(e) => setPatName(e.target.value)}
                  disabled={patCreating}
                />
              </div>

              <div>
                <label
                  htmlFor="pat-expiry-preset"
                  style={{
                    display: 'block',
                    fontSize: '13px',
                    fontWeight: 600,
                    color: 'var(--text-muted)',
                    marginBottom: '5px',
                  }}
                >
                  {t('profile.patExpiryLabel')}
                </label>
                <select
                  id="pat-expiry-preset"
                  className="input"
                  value={expiryPreset}
                  onChange={(e) => setExpiryPreset(e.target.value as ExpiryPreset)}
                  disabled={patCreating}
                >
                  <option value="7d">{t('profile.patExpiryPreset7d')}</option>
                  <option value="30d">{t('profile.patExpiryPreset30d')}</option>
                  <option value="90d">{t('profile.patExpiryPreset90d')}</option>
                  <option value="365d">{t('profile.patExpiryPreset365d')}</option>
                  <option value="custom">{t('profile.patExpiryCustom')}</option>
                </select>
              </div>

              {expiryPreset === 'custom' && (
                <div>
                  <label
                    htmlFor="pat-custom-expiry"
                    style={{
                      display: 'block',
                      fontSize: '13px',
                      fontWeight: 600,
                      color: 'var(--text-muted)',
                      marginBottom: '5px',
                    }}
                  >
                    {t('profile.patCustomExpiryLabel')}
                  </label>
                  <input
                    id="pat-custom-expiry"
                    type="datetime-local"
                    className="input"
                    value={customExpiry}
                    onChange={(e) => setCustomExpiry(e.target.value)}
                    disabled={patCreating}
                  />
                </div>
              )}
            </div>

            <div style={{ marginBottom: '16px' }}>
              <div
                style={{
                  fontSize: '13px',
                  fontWeight: 600,
                  color: 'var(--text-muted)',
                  marginBottom: '8px',
                }}
              >
                {t('profile.patScopesLabel')}
              </div>
              <div
                style={{
                  display: 'grid',
                  gridTemplateColumns: 'repeat(auto-fill, minmax(230px, 1fr))',
                  gap: '8px',
                }}
              >
                {availableScopes.map((scope) => {
                  const checked = patScopes.includes(scope);
                  const scopeDescKey = `profile.scopes.${scope}` as TranslationKey;
                  return (
                    <label
                      key={scope}
                      style={{
                        display: 'flex',
                        alignItems: 'flex-start',
                        gap: '8px',
                        padding: '8px 10px',
                        borderRadius: 'var(--radius-sm)',
                        border: `1px solid ${checked ? 'var(--accent-border)' : 'var(--border)'}`,
                        background: checked ? 'var(--accent-soft)' : 'var(--surface)',
                        cursor: 'pointer',
                        fontSize: '13px',
                      }}
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => toggleScope(scope)}
                        disabled={patCreating}
                        style={{ marginTop: '3px' }}
                      />
                      <span>
                        <span className="mono" style={{ fontWeight: 600, display: 'block' }}>
                          {scope}
                        </span>
                        <span style={{ fontSize: '12px', color: 'var(--text-soft)' }}>
                          {t(scopeDescKey)}
                        </span>
                      </span>
                    </label>
                  );
                })}
              </div>
            </div>

            <button type="submit" className="btn btn-primary" disabled={patCreating}>
              {patCreating ? t('profile.patCreating') : t('profile.patCreateButton')}
            </button>
          </form>

          {/* Issued PAT Table */}
          <div>
            <h3 style={{ margin: '0 0 10px', fontSize: '14.5px', fontWeight: 700 }}>
              {t('profile.patListTitle')}
            </h3>

            {tokensError && (
              <div className="alert alert-err" role="alert" style={{ marginBottom: '12px' }}>
                {tokensError}
              </div>
            )}

            {tokensLoading ? (
              <p style={{ margin: 0, color: 'var(--text-muted)' }}>{t('common.loading')}</p>
            ) : tokens.length === 0 ? (
              <p style={{ margin: 0, color: 'var(--text-muted)' }}>{t('profile.patEmpty')}</p>
            ) : (
              <div style={{ width: '100%', overflowX: 'auto' }}>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>{t('profile.patColName')}</th>
                      <th>{t('profile.patColPrefix')}</th>
                      <th>{t('profile.patColScopes')}</th>
                      <th>{t('profile.patColCreated')}</th>
                      <th>{t('profile.patColExpires')}</th>
                      <th>{t('profile.patColLastUsed')}</th>
                      <th>{t('profile.patColStatus')}</th>
                      <th>{t('profile.patColAction')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {tokens.map((tok) => {
                      const status = getTokenStatus(tok);
                      const isConfirming = confirmRevokeId === tok.id;
                      const isRevoking = revokingId === tok.id;
                      return (
                        <tr key={tok.id}>
                          <td style={{ fontWeight: 600 }}>{tok.name}</td>
                          <td className="mono">{tok.token_prefix}</td>
                          <td>
                            <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                              {tok.scopes.map((sc) => (
                                <span key={sc} className="badge mono">
                                  {sc}
                                </span>
                              ))}
                            </div>
                          </td>
                          <td className="mono" style={{ fontSize: '12.5px' }}>
                            {formatDateTime(tok.created_at, locale)}
                          </td>
                          <td className="mono" style={{ fontSize: '12.5px' }}>
                            {formatDateTime(tok.expires_at, locale)}
                          </td>
                          <td className="mono" style={{ fontSize: '12.5px', color: 'var(--text-soft)' }}>
                            {tok.last_used_at
                              ? formatDateTime(tok.last_used_at, locale)
                              : t('profile.patNeverUsed')}
                          </td>
                          <td>
                            {status === 'active' && (
                              <span className="badge badge-ok">{t('profile.patStatusActive')}</span>
                            )}
                            {status === 'revoked' && (
                              <span className="badge badge-err">{t('profile.patStatusRevoked')}</span>
                            )}
                            {status === 'expired' && (
                              <span className="badge badge-warn">{t('profile.patStatusExpired')}</span>
                            )}
                          </td>
                          <td>
                            {status === 'active' ? (
                              isConfirming ? (
                                <div style={{ display: 'flex', gap: '6px' }}>
                                  <button
                                    type="button"
                                    className="btn btn-xs btn-danger"
                                    disabled={isRevoking}
                                    onClick={() => handleRevokeToken(tok.id)}
                                  >
                                    {isRevoking
                                      ? t('profile.patRevoking')
                                      : t('profile.patRevokeConfirm')}
                                  </button>
                                  <button
                                    type="button"
                                    className="btn btn-xs"
                                    disabled={isRevoking}
                                    onClick={() => setConfirmRevokeId(null)}
                                  >
                                    {t('common.cancel')}
                                  </button>
                                </div>
                              ) : (
                                <button
                                  type="button"
                                  className="btn btn-xs btn-danger"
                                  onClick={() => setConfirmRevokeId(tok.id)}
                                >
                                  {t('profile.patRevokeButton')}
                                </button>
                              )
                            ) : (
                              <span style={{ color: 'var(--text-soft)', fontSize: '12.5px' }}>—</span>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      </section>
    </div>
  );
}
