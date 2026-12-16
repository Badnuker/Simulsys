import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import * as authApi from '../api/auth';
import { clearCsrfToken, setUnauthorizedHandler } from '../api/client';
import type { User } from '../types/api';

export type AuthStatus = 'loading' | 'authenticated' | 'unauthenticated';

interface AuthContextValue {
  user: User | null;
  status: AuthStatus;
  sessionNotice: 'expired' | 'password_changed' | 'registered' | null;
  setSessionNotice: (notice: 'expired' | 'password_changed' | 'registered' | null) => void;
  login: (username: string, password: string) => Promise<User>;
  logout: () => Promise<void>;
  refreshSession: () => Promise<void>;
  clearLocalSession: (notice?: 'expired' | 'password_changed' | null) => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null);
  const [status, setStatus] = useState<AuthStatus>('loading');
  const [sessionNotice, setSessionNotice] = useState<
    'expired' | 'password_changed' | 'registered' | null
  >(null);

  const clearLocalSession = useCallback((notice: 'expired' | 'password_changed' | null = null) => {
    clearCsrfToken();
    setUser(null);
    setStatus('unauthenticated');
    if (notice !== null) {
      setSessionNotice(notice);
    }
  }, []);

  const refreshSession = useCallback(async () => {
    try {
      const me = await authApi.getMe();
      setUser(me.user);
      setStatus('authenticated');
    } catch {
      clearCsrfToken();
      setUser(null);
      setStatus('unauthenticated');
    }
  }, []);

  useEffect(() => {
    let active = true;
    authApi
      .getMe()
      .then((me) => {
        if (!active) return;
        setUser(me.user);
        setStatus('authenticated');
      })
      .catch(() => {
        if (!active) return;
        clearCsrfToken();
        setUser(null);
        setStatus('unauthenticated');
      });
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      clearLocalSession('expired');
    });
    return () => {
      setUnauthorizedHandler(null);
    };
  }, [clearLocalSession]);

  const login = useCallback(async (username: string, password: string): Promise<User> => {
    const res = await authApi.login(username, password);
    setSessionNotice(null);
    setUser(res.user);
    setStatus('authenticated');
    return res.user;
  }, []);

  const logout = useCallback(async () => {
    try {
      await authApi.logout();
    } finally {
      setUser(null);
      setStatus('unauthenticated');
      setSessionNotice(null);
    }
  }, []);

  const value = useMemo(
    () => ({
      user,
      status,
      sessionNotice,
      setSessionNotice,
      login,
      logout,
      refreshSession,
      clearLocalSession,
    }),
    [user, status, sessionNotice, login, logout, refreshSession, clearLocalSession],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error('useAuth must be used inside AuthProvider');
  }
  return ctx;
}

export function useOptionalAuth(): AuthContextValue | null {
  return useContext(AuthContext);
}
