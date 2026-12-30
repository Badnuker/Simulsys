import { useEffect, useState, type FormEvent } from 'react';
import { NavLink } from 'react-router-dom';
import { changePassword } from '../api/auth';
import { ApiError } from '../api/client';
import { ShieldIcon, SunIcon, UserIcon } from '../components/icons/Icons';
import { ACCOUNT_SECTIONS } from '../components/layout/navigation';
import { ConfirmDialog, useUnsavedChanges } from '../components/ui/Dialog';
import { PersistentError, Toast } from '../components/ui/Feedback';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import { useTheme } from '../contexts/ThemeContext';
import { PersonalTokens } from './PersonalTokens';

function FormActions({ dirty, busy, onDiscard, label }: {
  dirty: boolean; busy?: boolean; onDiscard: () => void; label: string;
}) {
  const { t } = useLocale();
  const [discard, setDiscard] = useState(false);
  useUnsavedChanges(dirty, onDiscard, busy);
  return (
    <div className="ui-actions">
      <button className="btn" type="button" disabled={!dirty || busy} onClick={() => setDiscard(true)}>
        {t('common.cancel')}
      </button>
      <button type="submit" className="btn btn-primary" disabled={!dirty || busy}>{label}</button>
      <ConfirmDialog open={discard} title={t('account.discardTitle')} description={t('account.discardHint')}
        confirmLabel={t('account.discard')} onClose={() => setDiscard(false)} onConfirm={() => {
          setDiscard(false);
          onDiscard();
        }} />
    </div>
  );
}

function PasswordSection() {
  const { t } = useLocale();
  const { clearLocalSession } = useAuth();
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [repeat, setRepeat] = useState('');
  const [validate, setValidate] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [invalid, setInvalid] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);

  function reset() {
    setCurrent('');
    setNext('');
    setRepeat('');
    setValidate(false);
    setInvalid(false);
    setError(null);
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    setValidate(true);
    if (current && !invalid && next.length >= 8 && next === repeat) setConfirming(true);
  }

  async function update() {
    setBusy(true);
    setError(null);
    try {
      await changePassword(current, next);
      clearLocalSession('password_changed');
    } catch (err) {
      setConfirming(false);
      if (err instanceof ApiError && err.code === 'UNAUTHORIZED') setInvalid(true);
      else setError(err instanceof ApiError ? err.message : t('common.networkError'));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section id="security" className="card" tabIndex={-1} aria-labelledby="password-title">
      <div className="card-head"><h2 id="password-title"><ShieldIcon />{t('profile.passwordCardTitle')}</h2></div>
      <form className="account-form card-pad" onSubmit={submit} noValidate>
        <p>{t('profile.passwordCardHint')}</p>
        <label>{t('profile.currentPasswordLabel')}
          <input type="password" className="input" autoComplete="current-password" value={current} required
            aria-invalid={invalid || (validate && !current)} aria-describedby="current-error"
            onChange={event => { setCurrent(event.target.value); setInvalid(false); }} />
        </label>
        <PersistentError id="current-error" message={invalid ? t('profile.currentPasswordInvalid')
          : validate && !current ? t('auth.requiredFields') : null} />
        <label>{t('profile.newPasswordLabel')}
          <input type="password" className="input" autoComplete="new-password" value={next} required
            placeholder={t('profile.newPasswordHint')} aria-invalid={validate && next.length < 8}
            aria-describedby="new-error" onChange={event => setNext(event.target.value)} />
        </label>
        <PersistentError id="new-error" message={validate && next.length < 8 ? t('auth.passwordTooShort') : null} />
        <label>{t('profile.confirmNewPasswordLabel')}
          <input type="password" className="input" autoComplete="new-password" value={repeat} required
            aria-invalid={validate && repeat !== next} aria-describedby="repeat-error"
            onChange={event => setRepeat(event.target.value)} />
        </label>
        <PersistentError id="repeat-error" message={validate && repeat !== next ? t('auth.passwordMismatch') : null} />
        <PersistentError message={error} />
        <FormActions dirty={!!(current || next || repeat)} busy={busy} onDiscard={reset} label={t('profile.changePasswordButton')} />
      </form>
      <ConfirmDialog open={confirming} title={t('profile.passwordCardTitle')} description={t('profile.passwordCardHint')}
        confirmLabel={t(busy ? 'profile.changingPassword' : 'profile.changePasswordButton')}
        busy={busy} onClose={() => setConfirming(false)} onConfirm={update} />
    </section>
  );
}

function Preferences() {
  const { t, locale, setLocale } = useLocale();
  const { theme, setTheme } = useTheme();
  const [color, setColor] = useState<typeof theme>();
  const [language, setLanguage] = useState<typeof locale>();
  const [saved, setSaved] = useState(false);
  const dirty = (color ?? theme) !== theme || (language ?? locale) !== locale;

  // The top bar can commit either setting while the other is still being edited.
  useEffect(() => {
    if (color === theme) setColor(undefined);
    if (language === locale) setLanguage(undefined);
  }, [color, theme, language, locale]);

  function reset() {
    setColor(undefined);
    setLanguage(undefined);
  }

  function save(event: FormEvent) {
    event.preventDefault();
    if (color) setTheme(color);
    if (language) setLocale(language);
    reset();
    setSaved(true);
  }

  return (
    <section id="preferences" className="card" tabIndex={-1} aria-labelledby="preferences-title">
      <div className="card-head"><h2 id="preferences-title"><SunIcon />{t('account.preferences')}</h2></div>
      <form className="account-form card-pad" onSubmit={save} onChange={() => setSaved(false)}>
        <p>{t('account.browser')}</p>
        <label>{t('account.theme')}
          <select className="input" value={color ?? theme} onChange={event => setColor(event.target.value === 'dark' ? 'dark' : 'light')}>
            <option value="light">{t('account.light')}</option>
            <option value="dark">{t('account.dark')}</option>
          </select>
        </label>
        <label>{t('account.language')}
          <select className="input" value={language ?? locale} onChange={event => setLanguage(event.target.value === 'en-US' ? 'en-US' : 'zh-CN')}>
            <option value="zh-CN" lang="zh-CN">简体中文</option>
            <option value="en-US" lang="en-US">English</option>
          </select>
        </label>
        <FormActions dirty={dirty} onDiscard={reset} label={t('account.save')} />
      </form>
      {saved && <Toast message={t('account.saved')} />}
    </section>
  );
}

export function ProfilePage({ section }: { section: typeof ACCOUNT_SECTIONS[number]['id'] }) {
  const { user } = useAuth();
  const { t } = useLocale();

  useEffect(() => {
    document.getElementById(section)?.focus();
  }, [section]);

  if (!user) return null;
  return (
    <div className="profile-page">
      <h1 className="page-title">{t('nav.items.profile')}</h1>
      <nav className="profile-nav" aria-label={t('nav.items.profile')}>
        {ACCOUNT_SECTIONS.map(({ id, to, labelKey }) => (
          <NavLink key={id} to={to} end>{t(labelKey)}</NavLink>
        ))}
      </nav>
      {section === 'profile' && (
        <section id="profile" tabIndex={-1} className="card profile-identity" aria-labelledby="details-title">
          <div className="card-head">
            <h2 id="details-title"><UserIcon />{t('account.profile')}</h2>
            <span className={user.is_active ? 'badge badge-ok' : 'badge badge-err'}>
              {t(user.is_active ? 'common.active' : 'common.inactive')}
            </span>
          </div>
          <dl className="card-pad">
            <dt>{t('profile.username')}</dt><dd className="mono">{user.username}</dd>
            <dt>{t('profile.displayName')}</dt><dd>{user.display_name || user.username}</dd>
            <dt>{t('profile.email')}</dt><dd>{user.email}</dd>
            <dt>{t('profile.globalRole')}</dt><dd><span className="badge badge-accent">{t(`roles.${user.global_role}`)}</span></dd>
          </dl>
        </section>
      )}
      {section === 'security' && <PasswordSection />}
      {section === 'tokens' && <PersonalTokens key={user.id} admin={user.global_role === 'admin'} />}
      {section === 'preferences' && <Preferences />}
    </div>
  );
}
