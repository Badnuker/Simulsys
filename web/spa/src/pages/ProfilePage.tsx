import { useEffect, useState, type FormEvent } from 'react';
import { useLocation } from 'react-router-dom';
import { changePassword } from '../api/auth';
import { ApiError } from '../api/client';
import { ShieldIcon, SunIcon, UserIcon } from '../components/icons/Icons';
import { ConfirmDialog, Dialog, DialogClose, Sheet } from '../components/ui/Dialog';
import { PersistentError, Toast } from '../components/ui/Feedback';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import { useTheme } from '../contexts/ThemeContext';
import { PersonalTokens } from './PersonalTokens';

function PasswordDialog({ onClose }: { onClose: () => void }) {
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
    <Dialog open title={t('profile.passwordCardTitle')} onClose={onClose} dirty={!!(current || next || repeat)} busy={busy}>
      <form className="account-form" onSubmit={submit} noValidate>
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
        <div className="ui-actions">
          <DialogClose className="btn" type="button">{t('common.cancel')}</DialogClose>
          <button type="submit" className="btn btn-primary">{t('profile.changePasswordButton')}</button>
        </div>
      </form>
      <ConfirmDialog open={confirming} title={t('profile.passwordCardTitle')} description={t('profile.passwordCardHint')}
        confirmLabel={t(busy ? 'profile.changingPassword' : 'profile.changePasswordButton')}
        busy={busy} onClose={() => setConfirming(false)} onConfirm={update} />
    </Dialog>
  );
}

function Preferences({ onClose, onSave }: { onClose: () => void; onSave: () => void }) {
  const { t, locale, setLocale } = useLocale();
  const { theme, setTheme } = useTheme();
  const [color, setColor] = useState(theme);
  const [language, setLanguage] = useState(locale);
  const dirty = color !== theme || language !== locale;

  function save(event: FormEvent) {
    event.preventDefault();
    setTheme(color);
    setLocale(language);
    onSave();
  }

  return (
    <Sheet open title={t('account.preferences')} description={t('account.browser')} dirty={dirty} onClose={onClose}>
      <form className="account-form" onSubmit={save}>
        <label>{t('account.theme')}
          <select className="input" value={color} onChange={event => setColor(event.target.value === 'dark' ? 'dark' : 'light')}>
            <option value="light">{t('account.light')}</option>
            <option value="dark">{t('account.dark')}</option>
          </select>
        </label>
        <label>{t('account.language')}
          <select className="input" value={language} onChange={event => setLanguage(event.target.value === 'en-US' ? 'en-US' : 'zh-CN')}>
            <option value="zh-CN" lang="zh-CN">简体中文</option>
            <option value="en-US" lang="en-US">English</option>
          </select>
        </label>
        <div className="ui-actions">
          <DialogClose className="btn" type="button">{t('common.cancel')}</DialogClose>
          <button type="submit" className="btn btn-primary" disabled={!dirty}>{t('account.save')}</button>
        </div>
      </form>
    </Sheet>
  );
}

export function ProfilePage() {
  const { user } = useAuth();
  const { t, locale } = useLocale();
  const { theme } = useTheme();
  const location = useLocation();
  const [password, setPassword] = useState(false);
  const [preferences, setPreferences] = useState(false);
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    const id = location.hash.slice(1);
    if (!['profile', 'security', 'tokens', 'preferences'].includes(id)) return;
    const target = document.getElementById(id);
    target?.focus({ preventScroll: true });
    target?.scrollIntoView?.({ block: 'nearest' });
  }, [location]);

  if (!user) return null;
  return (
    <div className="profile-page">
      <h1 className="page-title">{t('profile.title')}</h1>
      <div className="profile-grid">
        <section id="profile" tabIndex={-1} className="card profile-identity">
          <div className="card-head">
            <h2><UserIcon />{t('account.profile')}</h2>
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
        <div className="profile-controls">
          <section id="security" tabIndex={-1} className="card card-pad">
            <h2><ShieldIcon />{t('account.security')}</h2>
            <p>{t('profile.passwordCardHint')}</p>
            <button className="btn btn-sm" type="button" onClick={() => setPassword(true)}>
              {t('profile.passwordCardTitle')}
            </button>
          </section>
          <section id="preferences" tabIndex={-1} className="card card-pad">
            <h2><SunIcon />{t('account.theme')} · {t('account.language')}</h2>
            <p>{t(theme === 'dark' ? 'account.dark' : 'account.light')} · {locale === 'zh-CN' ? '简体中文' : 'English'}</p>
            <button className="btn btn-sm" type="button" onClick={() => { setSaved(false); setPreferences(true); }}>
              {t('account.preferences')}
            </button>
          </section>
        </div>
      </div>
      <PersonalTokens key={user.id} admin={user.global_role === 'admin'} />
      {password && <PasswordDialog onClose={() => setPassword(false)} />}
      {preferences && <Preferences onClose={() => setPreferences(false)} onSave={() => {
        setPreferences(false);
        setSaved(true);
      }} />}
      {saved && <Toast message={t('account.saved')} />}
    </div>
  );
}
