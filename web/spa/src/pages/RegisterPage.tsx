import { useEffect, useState, type FormEvent } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import * as authApi from '../api/auth';
import { ApiError } from '../api/client';
import { AuthLayout } from '../components/layout/AuthLayout';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';

export function RegisterPage() {
  const { setSessionNotice } = useAuth();
  const { t } = useLocale();
  const navigate = useNavigate();

  const [selfRegEnabled, setSelfRegEnabled] = useState<boolean | null>(null);
  const [username, setUsername] = useState('');
  const [email, setEmail] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [password, setPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    authApi
      .getAuthConfig()
      .then((cfg) => {
        if (active) setSelfRegEnabled(cfg.self_registration_enabled);
      })
      .catch(() => {
        if (active) setSelfRegEnabled(false);
      });
    return () => {
      active = false;
    };
  }, []);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setErrorMsg(null);

    if (!username.trim() || !email.trim() || !password) {
      setErrorMsg(t('auth.requiredFields'));
      return;
    }
    if (password.length < 8) {
      setErrorMsg(t('auth.passwordTooShort'));
      return;
    }
    if (password !== confirmPassword) {
      setErrorMsg(t('auth.passwordMismatch'));
      return;
    }

    setSubmitting(true);
    try {
      await authApi.register({
        username: username.trim(),
        email: email.trim(),
        display_name: displayName.trim() || undefined,
        password,
      });
      setSessionNotice('registered');
      navigate('/login', {
        replace: true,
        state: { prefillUsername: username.trim() },
      });
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.code === 'SELF_REGISTRATION_DISABLED') {
          setSelfRegEnabled(false);
          setErrorMsg(t('auth.selfRegistrationDisabledTitle'));
        } else if (err.code === 'CONFLICT') {
          setErrorMsg(t('auth.conflictError'));
        } else {
          setErrorMsg(err.message || t('common.unknownError'));
        }
      } else {
        setErrorMsg(t('common.networkError'));
      }
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <AuthLayout>
      <section className="card">
        <div className="card-head">
          <div>
            <h1 style={{ margin: 0, fontSize: '19px', fontWeight: 700 }}>
              {t('auth.registerTitle')}
            </h1>
            <p style={{ margin: '4px 0 0', fontSize: '13.5px', color: 'var(--text-soft)' }}>
              {t('auth.registerSubtitle')}
            </p>
          </div>
        </div>

        <div className="card-pad">
          {selfRegEnabled === null && (
            <p style={{ margin: 0, color: 'var(--text-muted)' }}>{t('common.loading')}</p>
          )}

          {selfRegEnabled === false && (
            <div>
              <div className="alert alert-warn" role="status" style={{ marginBottom: '16px' }}>
                <div style={{ fontWeight: 700, marginBottom: '4px' }}>
                  {t('auth.selfRegistrationDisabledTitle')}
                </div>
                <div>{t('auth.selfRegistrationDisabledBody')}</div>
              </div>
              <Link to="/login" className="btn btn-primary" style={{ width: '100%' }}>
                {t('auth.goToLogin')}
              </Link>
            </div>
          )}

          {selfRegEnabled === true && (
            <>
              {errorMsg && (
                <div className="alert alert-err" role="alert" style={{ marginBottom: '14px' }}>
                  {errorMsg}
                </div>
              )}

              <form onSubmit={handleSubmit} noValidate>
                <div style={{ marginBottom: '12px' }}>
                  <label
                    htmlFor="reg-username"
                    style={{
                      display: 'block',
                      fontSize: '13.5px',
                      fontWeight: 600,
                      color: 'var(--text-muted)',
                      marginBottom: '5px',
                    }}
                  >
                    {t('auth.registerUsernameLabel')}
                  </label>
                  <input
                    id="reg-username"
                    type="text"
                    autoComplete="username"
                    className="input"
                    placeholder={t('auth.registerUsernamePlaceholder')}
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                    disabled={submitting}
                    required
                  />
                </div>

                <div style={{ marginBottom: '12px' }}>
                  <label
                    htmlFor="reg-email"
                    style={{
                      display: 'block',
                      fontSize: '13.5px',
                      fontWeight: 600,
                      color: 'var(--text-muted)',
                      marginBottom: '5px',
                    }}
                  >
                    {t('auth.emailLabel')}
                  </label>
                  <input
                    id="reg-email"
                    type="email"
                    autoComplete="email"
                    className="input"
                    placeholder={t('auth.emailPlaceholder')}
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    disabled={submitting}
                    required
                  />
                </div>

                <div style={{ marginBottom: '12px' }}>
                  <label
                    htmlFor="reg-display-name"
                    style={{
                      display: 'block',
                      fontSize: '13.5px',
                      fontWeight: 600,
                      color: 'var(--text-muted)',
                      marginBottom: '5px',
                    }}
                  >
                    {t('auth.displayNameLabel')}
                  </label>
                  <input
                    id="reg-display-name"
                    type="text"
                    className="input"
                    placeholder={t('auth.displayNamePlaceholder')}
                    value={displayName}
                    onChange={(e) => setDisplayName(e.target.value)}
                    disabled={submitting}
                  />
                </div>

                <div style={{ marginBottom: '12px' }}>
                  <label
                    htmlFor="reg-password"
                    style={{
                      display: 'block',
                      fontSize: '13.5px',
                      fontWeight: 600,
                      color: 'var(--text-muted)',
                      marginBottom: '5px',
                    }}
                  >
                    {t('auth.passwordLabel')}
                  </label>
                  <input
                    id="reg-password"
                    type="password"
                    autoComplete="new-password"
                    className="input"
                    placeholder={t('auth.passwordPlaceholder')}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    disabled={submitting}
                    required
                  />
                </div>

                <div style={{ marginBottom: '18px' }}>
                  <label
                    htmlFor="reg-confirm-password"
                    style={{
                      display: 'block',
                      fontSize: '13.5px',
                      fontWeight: 600,
                      color: 'var(--text-muted)',
                      marginBottom: '5px',
                    }}
                  >
                    {t('auth.confirmPasswordLabel')}
                  </label>
                  <input
                    id="reg-confirm-password"
                    type="password"
                    autoComplete="new-password"
                    className="input"
                    placeholder={t('auth.confirmPasswordPlaceholder')}
                    value={confirmPassword}
                    onChange={(e) => setConfirmPassword(e.target.value)}
                    disabled={submitting}
                    required
                  />
                </div>

                <button
                  type="submit"
                  className="btn btn-primary"
                  style={{ width: '100%' }}
                  disabled={submitting}
                >
                  {submitting ? t('auth.registering') : t('auth.registerButton')}
                </button>
              </form>

              <div
                style={{
                  marginTop: '16px',
                  paddingTop: '14px',
                  borderTop: '1px solid var(--border)',
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  fontSize: '13.5px',
                  color: 'var(--text-muted)',
                }}
              >
                <span>{t('auth.haveAccountPrompt')}</span>
                <Link to="/login" style={{ color: 'var(--accent)', fontWeight: 600 }}>
                  {t('auth.goToLogin')}
                </Link>
              </div>
            </>
          )}
        </div>
      </section>
    </AuthLayout>
  );
}
