import type { ReactNode } from 'react';
import { BrowserRouter, Navigate, Route, Routes, useLocation } from 'react-router-dom';
import { AppShell } from './components/layout/AppShell';
import { LatencyRouteObserver } from './components/layout/LatencyRouteObserver';
import { AuthProvider, useAuth } from './contexts/AuthContext';
import { CountdownProvider } from './contexts/CountdownContext';
import { LocaleProvider, useLocale } from './contexts/LocaleContext';
import { ThemeProvider } from './contexts/ThemeContext';
import { LoginPage } from './pages/LoginPage';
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
}: {
  children: ReactNode;
  allowedRoles?: readonly GlobalRole[];
}) {
  const { status, user } = useAuth();
  const { t } = useLocale();
  const location = useLocation();

  if (status === 'loading') {
    return <LoadingScreen />;
  }
  if (status !== 'authenticated' || !user) {
    return <Navigate to="/login" replace state={{ from: location.pathname }} />;
  }

  if (allowedRoles && !allowedRoles.includes(user.global_role)) {
    return (
      <AppShell>
        <section className="card card-pad">
          <h1 style={{ margin: '0 0 8px', fontSize: '18px' }}>{t('common.accessDeniedTitle')}</h1>
          <p style={{ margin: 0, color: 'var(--text-muted)' }}>{t('common.accessDeniedBody')}</p>
        </section>
      </AppShell>
    );
  }

  return <AppShell>{children}</AppShell>;
}

function GuestOnly({ children }: { children: ReactNode }) {
  const { status } = useAuth();
  if (status === 'loading') {
    return <LoadingScreen />;
  }
  if (status === 'authenticated') {
    return <Navigate to="/profile" replace />;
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

      <Route
        path="/profile"
        element={
          <RequireAuth>
            <ProfilePage />
          </RequireAuth>
        }
      />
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
          <RequireAuth allowedRoles={STAFF_ROLES}>
            <ProblemAuthoringPage />
          </RequireAuth>
        }
      />
      <Route
        path="/authoring/assessments"
        element={
          <RequireAuth allowedRoles={STAFF_ROLES}>
            <AssessmentsPage managementMode />
          </RequireAuth>
        }
      />
      <Route
        path="/authoring/assessments/:assessmentId"
        element={
          <RequireAuth allowedRoles={STAFF_ROLES}>
            <AssessmentDetailPage />
          </RequireAuth>
        }
      />
      <Route
        path="/review"
        element={
          <RequireAuth>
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

      <Route path="/" element={<Navigate to="/profile" replace />} />
      <Route path="*" element={<Navigate to="/profile" replace />} />
    </Routes>
  );
}

export function App() {
  return (
    <BrowserRouter>
      <LatencyRouteObserver />
      <ThemeProvider>
        <LocaleProvider>
          <AuthProvider>
            <CountdownProvider>
              <AppRoutes />
            </CountdownProvider>
          </AuthProvider>
        </LocaleProvider>
      </ThemeProvider>
    </BrowserRouter>
  );
}
