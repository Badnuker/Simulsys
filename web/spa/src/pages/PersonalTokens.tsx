import { useEffect, useRef, useState, type FormEvent } from 'react';
import { ApiError } from '../api/client';
import * as tokenApi from '../api/tokens';
import { CheckIcon, CopyIcon, KeyIcon } from '../components/icons/Icons';
import { ConfirmDialog, Dialog, DialogClose } from '../components/ui/Dialog';
import { PersistentError, Toast } from '../components/ui/Feedback';
import { useLocale } from '../contexts/LocaleContext';
import { ALL_PAT_SCOPES, type APIToken, type PATScope } from '../types/api';
import { formatDateTime } from '../utils/format';

function TokenSecret({ token }: { token: string }) {
  const { t } = useLocale();
  const [copied, setCopied] = useState<boolean | null>(null);
  const secret = useRef<HTMLInputElement>(null);
  useEffect(() => { secret.current?.select(); }, []);
  async function copy() {
    try {
      await navigator.clipboard.writeText(token);
      setCopied(true);
    } catch {
      secret.current?.select();
      setCopied(false);
    }
  }
  return (
    <>
      <input ref={secret} className="input mono" value={token} readOnly aria-label={t('account.tokens')} />
      <PersistentError message={copied === false ? t('account.copyFailed') : null} />
      <div className="ui-actions">
        <button type="button" className="btn" onClick={copy}>
          {copied ? <CheckIcon /> : <CopyIcon />}{t(copied ? 'common.copied' : 'common.copy')}
        </button>
        <DialogClose className="btn btn-primary">{t('common.dismiss')}</DialogClose>
      </div>
    </>
  );
}

const presets = [7, 30, 90, 365] as const;

function IssueToken({ admin, onCreate, onClose }: {
  admin: boolean;
  onCreate: (token: APIToken) => void;
  onClose: () => void;
}) {
  const { t } = useLocale();
  const [name, setName] = useState('');
  const [scopes, setScopes] = useState<PATScope[]>([]);
  const [expiry, setExpiry] = useState('30');
  const [custom, setCustom] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [validate, setValidate] = useState(false);
  const [secret, setSecret] = useState('');
  const dirty = !!(name || scopes.length || expiry !== '30' || custom);
  const invalidDate = expiry === 'custom' && !(Date.parse(custom) > Date.now());

  async function create(event: FormEvent) {
    event.preventDefault();
    setValidate(true);
    setError(null);
    if (busy || !name.trim() || !scopes.length || invalidDate) return;
    setBusy(true);
    try {
      const result = await tokenApi.createToken({
        name: name.trim(), scopes,
        ...(expiry === 'custom' ? { expires_at: new Date(custom).toISOString() }
          : { expires_in_seconds: Number(expiry) * 86400 }),
      });
      setSecret(result.token);
      onCreate(result.api_token);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t('common.networkError'));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open onClose={onClose} busy={busy} dirty={!secret && dirty}
      title={t(secret ? 'profile.patOneTimeTitle' : 'profile.patCreateTitle')}
      description={t(secret ? 'profile.patOneTimeWarning' : 'profile.patCardHint')}>
      {secret ? <TokenSecret token={secret} /> : (
        <form className="account-form" onSubmit={create} noValidate>
          <label>{t('profile.patNameLabel')}
            <input className="input" value={name} onChange={event => setName(event.target.value)}
              disabled={busy} required placeholder={t('profile.patNamePlaceholder')}
              aria-invalid={validate && !name.trim()} aria-describedby="name-error" />
          </label>
          <PersistentError id="name-error" message={validate && !name.trim() ? t('profile.patNameRequired') : null} />
          <label>{t('profile.patExpiryLabel')}
            <select className="input" value={expiry} disabled={busy} onChange={event => setExpiry(event.target.value)}>
              {presets.map(days => <option key={days} value={days}>{t('profile.patExpiryDays', { days })}</option>)}
              <option value="custom">{t('profile.patExpiryCustom')}</option>
            </select>
          </label>
          {expiry === 'custom' && <label>{t('profile.patCustomExpiryLabel')}
            <input className="input" type="datetime-local" value={custom} disabled={busy} required
              aria-invalid={validate && invalidDate} aria-describedby="date-error"
              onChange={event => setCustom(event.target.value)} />
          </label>}
          <PersistentError id="date-error" message={validate && invalidDate ? t('profile.patExpiryInvalid') : null} />
          <fieldset disabled={busy} aria-describedby="scope-error">
            <legend>{t('profile.patScopesLabel')}</legend>
            {ALL_PAT_SCOPES.map(scope => (admin || scope !== 'admin') && (
              <label key={scope} className="account-scope">
                <input type="checkbox" checked={scopes.includes(scope)} onChange={event =>
                  setScopes(event.target.checked ? [...scopes, scope] : scopes.filter(item => item !== scope))} />
                <code>{scope}</code> <span>{t(`profile.scopes.${scope}`)}</span>
              </label>
            ))}
          </fieldset>
          <PersistentError id="scope-error" message={validate && !scopes.length ? t('profile.patScopeRequired') : null} />
          <PersistentError message={error} />
          <div className="ui-actions">
            <DialogClose type="button" className="btn" disabled={busy}>{t('common.cancel')}</DialogClose>
            <button className="btn btn-primary" disabled={busy} type="submit">
              {t(busy ? 'profile.patCreating' : 'profile.patCreateButton')}
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

export function PersonalTokens({ admin }: { admin: boolean }) {
  const { locale, t } = useLocale();
  const [tokens, setTokens] = useState<APIToken[] | null>(null);
  const [loadFailed, setLoadFailed] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [issuing, setIssuing] = useState(false);
  const [target, setTarget] = useState<APIToken | null>(null);
  const [revoking, setRevoking] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [revoked, setRevoked] = useState<string | null>(null);
  const section = useRef<HTMLElement>(null);

  useEffect(() => {
    if (loadFailed) return;
    let active = true;
    tokenApi.listTokens().then(result => {
      if (active) setTokens(result.api_tokens ?? []);
    }).catch(() => { if (active) setLoadFailed(true); });
    return () => { active = false; };
  }, [loadFailed, refresh]);

  async function revoke() {
    if (!target || revoking) return;
    setRevoking(true);
    setError(null);
    try {
      await tokenApi.revokeToken(target.id);
      setTokens(null);
      setRefresh(value => value + 1);
      setRevoked(target.id);
      setTarget(null);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t('common.networkError'));
    } finally {
      setRevoking(false);
    }
  }

  return (
    <section ref={section} id="tokens" tabIndex={-1} className="card" aria-labelledby="tokens-title">
      <div className="card-head">
        <h2 id="tokens-title"><KeyIcon />{t('profile.patCardTitle')}</h2>
        <button type="button" className="btn btn-primary btn-sm" disabled={!tokens}
          onClick={() => setIssuing(true)}>{t('profile.patCreateTitle')}</button>
      </div>
      <div className="card-pad account-form">
        {loadFailed ? <PersistentError message={t('account.tokenLoadFailed')} onRetry={() => setLoadFailed(false)} />
          : !tokens ? <p role="status">{t('common.loading')}</p>
          : !tokens.length ? <p>{t('profile.patEmpty')}</p> : (
            <div className="token-list">
              <table className="tbl" aria-label={t('profile.patListTitle')}>
                <thead><tr>
                  <th>{t('profile.patColName')}</th>
                  <th>{t('profile.patColScopes')}</th>
                  <th>{t('profile.patColCreated')}</th>
                  <th>{t('profile.patColExpires')}</th>
                  <th>{t('profile.patColLastUsed')}</th>
                  <th>{t('profile.patColStatus')}</th>
                  <th>{t('profile.patColAction')}</th>
                </tr></thead>
                <tbody>{tokens.map(token => {
                  const expired = Date.parse(token.expires_at) <= Date.now();
                  return (
                    <tr key={token.id}>
                      <td>{token.name}<br /><code title={t('profile.patColPrefix')}>{token.token_prefix}</code></td>
                      <td>{token.scopes.map(scope => <span className="badge mono" key={scope}>{scope}</span>)}</td>
                      <td>{formatDateTime(token.created_at, locale)}</td>
                      <td>{formatDateTime(token.expires_at, locale)}</td>
                      <td>{token.last_used_at ? formatDateTime(token.last_used_at, locale) : t('profile.patNeverUsed')}</td>
                      <td>{token.revoked_at ? <span className="badge badge-err">{t('profile.patStatusRevoked')}</span>
                        : expired ? <span className="badge badge-warn">{t('profile.patStatusExpired')}</span>
                        : <span className="badge badge-ok">{t('profile.patStatusActive')}</span>}</td>
                      <td>{!token.revoked_at && !expired && (
                        <button type="button" className="btn btn-xs btn-danger" onClick={() => {
                          setError(null);
                          setTarget(token);
                        }}>{t('profile.patRevokeButton')}</button>
                      )}</td>
                    </tr>
                  );
                })}</tbody>
              </table>
            </div>
          )}
      </div>
      {issuing && <IssueToken admin={admin} onClose={() => setIssuing(false)}
        onCreate={token => setTokens(list => list && [token, ...list])} />}
      <ConfirmDialog open={!!target} title={t('profile.patRevokeConfirm')} onClose={() => setTarget(null)}
        description={t('account.revokeHint', { name: target?.name ?? '' })} error={error} busy={revoking}
        confirmLabel={t(revoking ? 'profile.patRevoking' : 'profile.patRevokeConfirm')} onConfirm={revoke}
        returnFocus={!target && revoked ? section : undefined} />
      {revoked && <Toast key={revoked} message={t('account.revoked')} />}
    </section>
  );
}
