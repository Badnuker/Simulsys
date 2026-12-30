import { useEffect, useState, type ReactNode } from 'react';
import { assessmentsApi, type AssessmentCollaboration } from './api/assessments';
import { Navigate, Route, Routes, useLocation } from 'react-router-dom';
import { AppShell } from './components/layout/AppShell';
import { ACCOUNT_SECTIONS } from './components/layout/navigation';
import { UnavailablePage } from './components/layout/UnavailablePage';
import { LatencyRouteObserver } from './components/layout/LatencyRouteObserver';
import { UnsavedChangesProvider } from './components/ui/Dialog';
import { AuthProvider, useAuth } from './contexts/AuthContext';
import { CountdownProvider } from './contexts/CountdownContext';
import { LocaleProvider, useLocale } from './contexts/LocaleContext';
import { ThemeProvider } from './contexts/ThemeContext';
import { LoginPage } from './pages/LoginPage';
import { HomePage } from './pages/HomePage';
import { AssessmentDetailPage } from './pages/AssessmentDetailPage';
import { AssessmentsPage } from './pages/AssessmentsPage';
import { ProblemAuthoringPage } from './pages/ProblemAuthoringPage';
import { AuthoringProblemsPage } from './pages/AuthoringProblemsPage';
import { ReviewWorkbenchPage } from './pages/ReviewWorkbenchPage';
import { ProblemDetailPage } from './pages/ProblemDetailPage';
import { ProblemsPage } from './pages/ProblemsPage';
import { ProfilePage } from './pages/ProfilePage';
import { RegisterPage } from './pages/RegisterPage';
import { SubmissionsPage } from './pages/SubmissionsPage';
import { AdminAuditPage } from './pages/admin/AdminAuditPage';
import { AdminNodesPage } from './pages/admin/AdminNodesPage';
import { AdminOpsPage } from './pages/admin/AdminOpsPage';
import { AdminTroubleshootingPage } from './pages/admin/AdminTroubleshootingPage';
import { AdminUsersPage } from './pages/admin/AdminUsersPage';
import type { GlobalRole } from './types/api';

function LoadingScreen() {
  const { t } = useLocale();
  return (
    <div
      style={{
        minHeight: '100vh',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        color: 'var(--text-muted)',
      }}
    >
      {t('common.loading')}
    </div>
  );
}

function RequireAuth({
  children,
  allowedRoles,
  collaboration,
}: {
  children: ReactNode;
  allowedRoles?: readonly GlobalRole[];
  collaboration?: keyof AssessmentCollaboration;
}) {
  const { status, user } = useAuth();
  const [attempt, setAttempt] = useState(0);
  const location = useLocation();
  const [grants, setGrants] = useState<{ userId: string; path: string; access?: AssessmentCollaboration }>();
  const path = location.pathname;
  const userId = user?.global_role === 'admin' ? undefined : user?.id;
  useEffect(() => {
    if (!userId) return;
    const controller = new AbortController();
    assessmentsApi.collaboration(controller.signal).then(access => {
      if (!controller.signal.aborted) setGrants({ userId, path, access });
    }).catch(() => {
      if (!controller.signal.aborted) setGrants({ userId, path });
    });
    return () => controller.abort();
  }, [userId, path, attempt]);

  if (status === 'loading') {
    return <LoadingScreen />;
  }
  if (status !== 'authenticated' || !user) {
    // A deliberate sign-out ends the navigation, even when another user signs in on the same device.
    const state = status === 'signed_out' ? null : { from: location.pathname + location.search + location.hash };
    return <Navigate to="/login" replace state={state} />;
  }

  const current = grants?.userId === user.id && grants.path === path ? grants : undefined;
  if (allowedRoles && !allowedRoles.includes(user.global_role) && !(collaboration && current?.access?.[collaboration])) {
    if (collaboration && !current) return <LoadingScreen />;
    return (
      <AppShell collaboration={current?.access}>
        <UnavailablePage retry={collaboration && !current?.access ? () => {
          setGrants(undefined);
          setAttempt(n => n + 1);
        } : undefined} />
      </AppShell>
    );
  }

  return <AppShell collaboration={current?.access}>{children}</AppShell>;
}

function loginDestination(from: unknown): string {
  if (from == null) return '/';
  if (typeof from !== 'string' || /[\u0000-\u001f\u007f]/.test(from)) return '/unavailable';
  // Routes contain only fixed segments and opaque IDs. Keep query and fragment bytes intact.
  const path = from.split(/[?#]/, 1)[0];
  if (!/^\/(?:[a-z0-9_-]+(?:\/[a-z0-9_-]+)*\/?)?$/i.test(path) || /^\/(login|register)\/?$/i.test(path)) {
    return '/unavailable';
  }
  return from;
}

function GuestOnly({ children }: { children: ReactNode }) {
  const { status } = useAuth();
  const { state, search } = useLocation();
  if (status === 'loading') {
    return <LoadingScreen />;
  }
  if (status === 'authenticated') {
    return <Navigate to={loginDestination(state?.from ?? new URLSearchParams(search).get('returnTo'))} replace />;
  }
  return <>{children}</>;
}

const STAFF_ROLES: readonly GlobalRole[] = ['instructor', 'admin'];
const ADMIN_ROLES: readonly GlobalRole[] = ['admin'];

export function AppRoutes() {
  return (
    <Routes>
      <Route
        path="/login"
        element={
          <GuestOnly>
            <LoginPage />
          </GuestOnly>
        }
      />
      <Route
        path="/register"
        element={
          <GuestOnly>
            <RegisterPage />
          </GuestOnly>
        }
      />

      {ACCOUNT_SECTIONS.map(({ id, to }) => (
        <Route key={id} path={to} element={<RequireAuth><ProfilePage section={id} /></RequireAuth>} />
      ))}
      <Route
        path="/problems"
        element={
          <RequireAuth>
            <ProblemsPage />
          </RequireAuth>
        }
      >
        <Route path=":problemId" element={<ProblemDetailPage />} />
      </Route>
      <Route
        path="/assessments"
        element={
          <RequireAuth>
            <AssessmentsPage />
          </RequireAuth>
        }
      />
      <Route
        path="/assessments/:assessmentId"
        element={
          <RequireAuth>
            <AssessmentDetailPage />
          </RequireAuth>
        }
      />
      <Route
        path="/submissions"
        element={
          <RequireAuth>
            <SubmissionsPage />
          </RequireAuth>
        }
      />

      <Route
        path="/authoring"
        element={<Navigate to="/authoring/problems" replace />}
      />
      <Route
        path="/authoring/problems"
        element={
          <RequireAuth allowedRoles={STAFF_ROLES}>
            <AuthoringProblemsPage />
          </RequireAuth>
        }
      />
      <Route
        path="/authoring/problems/:problemId"
        element={
          <RequireAuth>
            <ProblemAuthoringPage />
          </RequireAuth>
        }
      />
      <Route
        path="/authoring/assessments"
        element={
          <RequireAuth allowedRoles={STAFF_ROLES} collaboration="manage">
            <AssessmentsPage key="manage" managementMode />
          </RequireAuth>
        }
      />
      <Route
        path="/authoring/assessments/:assessmentId"
        element={
          <RequireAuth allowedRoles={STAFF_ROLES} collaboration="manage">
            <AssessmentDetailPage managementMode />
          </RequireAuth>
        }
      />
      <Route
        path="/review"
        element={
          <RequireAuth allowedRoles={ADMIN_ROLES} collaboration="review">
            <ReviewWorkbenchPage />
          </RequireAuth>
        }
      />

      <Route
        path="/admin/ops"
        element={
          <RequireAuth allowedRoles={ADMIN_ROLES}>
            <AdminOpsPage />
          </RequireAuth>
        }
      />
      <Route
        path="/admin/nodes"
        element={
          <RequireAuth allowedRoles={ADMIN_ROLES}>
            <AdminNodesPage initialTab="nodes" />
          </RequireAuth>
        }
      />
      <Route
        path="/admin/plugins"
        element={
          <RequireAuth allowedRoles={ADMIN_ROLES}>
            <AdminNodesPage initialTab="plugins" />
          </RequireAuth>
        }
      />
      <Route
        path="/admin/users"
        element={
          <RequireAuth allowedRoles={ADMIN_ROLES}>
            <AdminUsersPage />
          </RequireAuth>
        }
      />
      <Route
        path="/admin/audit"
        element={
          <RequireAuth allowedRoles={ADMIN_ROLES}>
            <AdminAuditPage />
          </RequireAuth>
        }
      />
      <Route
        path="/admin/diagnostics"
        element={
          <RequireAuth allowedRoles={ADMIN_ROLES}>
            <AdminTroubleshootingPage />
          </RequireAuth>
        }
      />

      <Route path="/" element={<RequireAuth><HomePage /></RequireAuth>} />
      <Route path="*" element={<RequireAuth><UnavailablePage /></RequireAuth>} />
    </Routes>
  );
}

export function App() {
  return (
    <>
      <LatencyRouteObserver />
      <ThemeProvider>
        <LocaleProvider>
          <AuthProvider>
            <CountdownProvider>
              <UnsavedChangesProvider>
                <AppRoutes />
              </UnsavedChangesProvider>
            </CountdownProvider>
          </AuthProvider>
        </LocaleProvider>
      </ThemeProvider>
    </>
  );
}
