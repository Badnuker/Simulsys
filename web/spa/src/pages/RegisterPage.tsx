import { useState, type FormEvent } from 'react';
import { Link, Navigate, useLocation } from 'react-router-dom';
import { register } from '../api/auth';
import { ApiError } from '../api/client';
import { AuthLayout } from '../components/layout/AuthLayout';
import { useUnsavedChanges } from '../components/ui/Dialog';
import { PersistentError } from '../components/ui/Feedback';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';
import { useRegistration } from './useRegistration';

export function RegisterPage() {
  const { setSessionNotice } = useAuth();
  const { t } = useLocale();
  const { state } = useLocation();
  const registration = useRegistration();
  const [username, setUsername] = useState('');
  const [email, setEmail] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [password, setPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [registered, setRegistered] = useState(false);
  const [validate, setValidate] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const dirty = !!(username || email || displayName || password || confirmPassword);
  useUnsavedChanges(!!registration.enabled && !registered && dirty, undefined, submitting);

  if (registered) return <Navigate to="/login" replace state={{ from: state?.from, prefillUsername: username.trim() }} />;

  async function handleSubmit(event: FormEvent) {
    event.preventDefault();
    setError(null);
    setValidate(true);
    if (!username.trim() || !email.trim() || password.length < 8 || password !== confirmPassword) return;
    setSubmitting(true);
    try {
      await register({ username: username.trim(), email: email.trim(), display_name: displayName.trim() || undefined, password });
      setSessionNotice('registered');
      setRegistered(true);
    } catch (err) {
      if (err instanceof ApiError && err.code === 'SELF_REGISTRATION_DISABLED') registration.disable();
      else if (err instanceof ApiError && err.code === 'CONFLICT') setError(t('auth.conflictError'));
      else setError(err instanceof ApiError ? err.message : t('common.networkError'));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <AuthLayout>
      <section className="auth-form">
        <header>
          <h1>{t('auth.registerTitle')}</h1>
        </header>
        {registration.failed ? <PersistentError message={t('account.registrationError')} onRetry={registration.retry} />
          : registration.enabled === null ? <p role="status">{t('common.loading')}</p>
          : !registration.enabled ? (
            <div className="alert alert-warn" role="status">
              <strong>{t('auth.selfRegistrationDisabledTitle')}</strong>
              <div>{t('auth.selfRegistrationDisabledBody')}</div>
            </div>
          ) : (
            <form className="account-form" onSubmit={handleSubmit} noValidate>
              <label>{t('auth.registerUsernameLabel')}
                <input id="reg-username" type="text" autoComplete="username" className="input" required
                  placeholder={t('auth.registerUsernamePlaceholder')} value={username} disabled={submitting}
                  aria-invalid={validate && !username.trim()} aria-describedby="username-error"
                  onChange={e => setUsername(e.target.value)} />
              </label>
              <PersistentError id="username-error" message={validate && !username.trim() ? t('auth.requiredFields') : null} />
              <label>{t('auth.emailLabel')}
                <input id="reg-email" type="email" autoComplete="email" className="input" required
                  placeholder={t('auth.emailPlaceholder')} value={email} disabled={submitting}
                  aria-invalid={validate && !email.trim()} aria-describedby="email-error"
                  onChange={e => setEmail(e.target.value)} />
              </label>
              <PersistentError id="email-error" message={validate && !email.trim() ? t('auth.requiredFields') : null} />
              <label>{t('auth.displayNameLabel')}
                <input id="reg-display-name" type="text" className="input" placeholder={t('auth.displayNamePlaceholder')}
                  value={displayName} disabled={submitting} onChange={e => setDisplayName(e.target.value)} />
              </label>
              <label>{t('auth.passwordLabel')}
                <input id="reg-password" type="password" className="input" autoComplete="new-password" required
                  placeholder={t('auth.passwordPlaceholder')} value={password} disabled={submitting}
                  aria-invalid={validate && password.length < 8} aria-describedby="password-error"
                  onChange={e => setPassword(e.target.value)} />
              </label>
              <PersistentError id="password-error" message={validate && password.length < 8 ? t('auth.passwordTooShort') : null} />
              <label>{t('auth.confirmPasswordLabel')}
                <input id="reg-confirm-password" type="password" className="input" autoComplete="new-password" required
                  placeholder={t('auth.confirmPasswordPlaceholder')} value={confirmPassword} disabled={submitting}
                  aria-invalid={validate && password !== confirmPassword} aria-describedby="repeat-error"
                  onChange={e => setConfirmPassword(e.target.value)} />
              </label>
              <PersistentError id="repeat-error" message={validate && password !== confirmPassword ? t('auth.passwordMismatch') : null} />
              <PersistentError message={error} />
              <button type="submit" className="btn btn-primary" disabled={submitting}>
                {t(submitting ? 'auth.registering' : 'auth.registerButton')}
              </button>
            </form>
          )}
        <p>{registration.enabled && t('auth.haveAccountPrompt')} <Link to="/login" state={state}>{t('auth.goToLogin')}</Link></p>
      </section>
    </AuthLayout>
  );
}
