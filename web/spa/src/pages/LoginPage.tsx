import { useEffect, useState, type FormEvent } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import * as authApi from '../api/auth';
import { ApiError } from '../api/client';
import { AuthLayout } from '../components/layout/AuthLayout';
import { useAuth } from '../contexts/AuthContext';
import { useLocale } from '../contexts/LocaleContext';

interface LoginLocationState {
  from?: string;
  prefillUsername?: string;
}

export function LoginPage() {
  const { login, sessionNotice, setSessionNotice } = useAuth();
  const { t } = useLocale();
  const navigate = useNavigate();
  const location = useLocation();
  const navState = (location.state as LoginLocationState | null) ?? null;

  const [username, setUsername] = useState(navState?.prefillUsername ?? '');
  const [password, setPassword] = useState('');
  const [selfRegEnabled, setSelfRegEnabled] = useState<boolean | null>(null);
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
    if (!username.trim() || !password) {
      setErrorMsg(t('auth.requiredFields'));
      return;
    }

    setSubmitting(true);
    try {
      await login(username.trim(), password);
      const target =
        navState?.from && navState.from !== '/login' && navState.from !== '/register'
          ? navState.from
          : '/profile';
      navigate(target, { replace: true });
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.code === 'UNAUTHORIZED') {
          setErrorMsg(t('auth.invalidCredentials'));
        } else if (err.code === 'ACCOUNT_DISABLED') {
          setErrorMsg(t('auth.accountDisabled'));
        } else if (err.code === 'RATE_LIMITED') {
          const secs =
            typeof (err.details as { retry_after_seconds?: unknown } | undefined)
              ?.retry_after_seconds === 'number'
              ? (err.details as { retry_after_seconds: number }).retry_after_seconds
              : 60;
          setErrorMsg(t('auth.rateLimited', { seconds: secs }));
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
            <h1 style={{ margin: 0, fontSize: '19px', fontWeight: 700 }}>{t('auth.loginTitle')}</h1>
            <p style={{ margin: '4px 0 0', fontSize: '13.5px', color: 'var(--text-soft)' }}>
              {t('auth.loginSubtitle')}
            </p>
          </div>
        </div>

        <div className="card-pad">
          {sessionNotice === 'registered' && (
            <div className="alert alert-ok" role="status" style={{ marginBottom: '14px' }}>
              {t('auth.registerSuccessBanner')}
            </div>
          )}
          {sessionNotice === 'password_changed' && (
            <div className="alert alert-ok" role="status" style={{ marginBottom: '14px' }}>
              {t('auth.passwordChangedBanner')}
            </div>
          )}
          {sessionNotice === 'expired' && (
            <div className="alert alert-warn" role="status" style={{ marginBottom: '14px' }}>
              {t('auth.sessionExpiredBanner')}
            </div>
          )}

          {errorMsg && (
            <div className="alert alert-err" role="alert" style={{ marginBottom: '14px' }}>
              {errorMsg}
            </div>
          )}

          <form onSubmit={handleSubmit} noValidate>
            <div style={{ marginBottom: '14px' }}>
              <label
                htmlFor="login-username"
                style={{
                  display: 'block',
                  fontSize: '13.5px',
                  fontWeight: 600,
                  color: 'var(--text-muted)',
                  marginBottom: '6px',
                }}
              >
                {t('auth.usernameLabel')}
              </label>
              <input
                id="login-username"
                name="username"
                type="text"
                autoComplete="username"
                className="input"
                placeholder={t('auth.usernamePlaceholder')}
                value={username}
                onChange={(e) => {
                  setUsername(e.target.value);
                  if (sessionNotice) setSessionNotice(null);
                }}
                disabled={submitting}
                required
              />
            </div>

            <div style={{ marginBottom: '18px' }}>
              <label
                htmlFor="login-password"
                style={{
                  display: 'block',
                  fontSize: '13.5px',
                  fontWeight: 600,
                  color: 'var(--text-muted)',
                  marginBottom: '6px',
                }}
              >
                {t('auth.passwordLabel')}
              </label>
              <input
                id="login-password"
                name="password"
                type="password"
                autoComplete="current-password"
                className="input"
                placeholder={t('auth.passwordPlaceholder')}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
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
              {submitting ? t('auth.signingIn') : t('auth.signInButton')}
            </button>
          </form>

          {selfRegEnabled === true && (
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
              <span>{t('auth.noAccountPrompt')}</span>
              <Link to="/register" style={{ color: 'var(--accent)', fontWeight: 600 }}>
                {t('auth.goToRegister')}
              </Link>
            </div>
          )}
        </div>
      </section>
    </AuthLayout>
  );
}
