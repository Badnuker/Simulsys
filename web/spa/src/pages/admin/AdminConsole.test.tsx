import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { clearCsrfToken } from '../../api/client';
import { AppRoutes } from '../../App';
import { AuthProvider } from '../../contexts/AuthContext';
import { LocaleProvider } from '../../contexts/LocaleContext';
import { ThemeProvider } from '../../contexts/ThemeContext';
import type { JudgeNodeView, OpsStatusSummary } from '../../types/api';

const CJK_RE = /[\u4e00-\u9fff\u3400-\u4dbf]/;

function jsonRes(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

const ADMIN_ME = {
  user: {
    id: 'u-admin-1',
    username: 'root_admin',
    email: 'admin@example.edu',
    display_name: 'Site Admin',
    global_role: 'admin',
    is_active: true,
  },
  principal_type: 'human_session',
  csrf_token: 'csrf-admin-test-999',
};

const HEALTHY_OPS: OpsStatusSummary = {
  online_nodes: 2,
  draining_nodes: 0,
  revoked_nodes: 0,
  offline_nodes: 0,
  total_capacity: {
    lightweight_slots: 16,
    isolated_single_slots: 8,
    isolated_single_memory_mb: 16384,
    heavy_parallel_cpu_cores: 16,
    heavy_parallel_memory_mb: 32768,
  },
  available_credits: {
    lightweight_slots: 12,
    isolated_single_slots: 6,
    isolated_single_memory_mb: 12288,
    heavy_parallel_cpu_cores: 12,
    heavy_parallel_memory_mb: 24576,
  },
  queues: {
    lightweight: { depth: 1, oldest_wait_seconds: 2.5 },
    isolated_single: { depth: 3, oldest_wait_seconds: 12.0 },
    heavy_parallel: { depth: 0, oldest_wait_seconds: 0 },
  },
  blob_gc: {
    last_run_at: '2026-12-08T00:00:00Z',
    last_outcome: 'ok',
    consecutive_failures: 0,
  },
  storage_free_bytes: 50 * 1024 * 1024 * 1024,
  storage_free_percent: 62.5,
  red_flags: {
    disk_redline_nodes: [],
    sidecar_unhealthy_nodes: [],
    open_circuit_plugins: [],
    offline_active_nodes: [],
    unmatchable_work_units: 0,
    blob_gc_failing: false,
    panel_storage_low_space: false,
  },
};

const ALL_FIVE_RED_FLAGS_OPS: OpsStatusSummary = {
  ...HEALTHY_OPS,
  online_nodes: 1,
  offline_nodes: 1,
  blob_gc: {
    last_run_at: '2026-12-08T00:10:00Z',
    last_outcome: 'failed',
    consecutive_failures: 3,
  },
  storage_free_bytes: 512 * 1024 * 1024,
  storage_free_percent: 3.2,
  red_flags: {
    disk_redline_nodes: ['node-disk-01'],
    sidecar_unhealthy_nodes: ['node-sidecar-02'],
    open_circuit_plugins: ['node-disk-01:ext-ml-eval@1.2.0'],
    offline_active_nodes: ['node-offline-03'],
    unmatchable_work_units: 7,
    blob_gc_failing: true,
    panel_storage_low_space: true,
  },
};

const SAMPLE_NODE: JudgeNodeView = {
  id: 'node-disk-01',
  name: 'judge-lab-01',
  status: 'active',
  online: true,
  draining: false,
  capabilities: ['linux-x64', 'go-judge'],
  plugins: [
    {
      plugin_id: 'ext-ml-eval',
      version: '1.2.0',
      plugin_api_version: 'v1',
      execution_mode: 'external_process',
      circuit_state: 'open',
      last_error_code: 'PLUGIN_CRASH',
    },
  ],
  total_capacity: {
    lightweight_slots: 8,
    isolated_single_slots: 4,
    isolated_single_memory_mb: 8192,
    heavy_parallel_cpu_cores: 8,
    heavy_parallel_memory_mb: 16384,
  },
  available_credits: {
    lightweight_slots: 0,
    isolated_single_slots: 0,
    isolated_single_memory_mb: 0,
    heavy_parallel_cpu_cores: 0,
    heavy_parallel_memory_mb: 0,
  },
  active_lease_count: 1,
  heartbeat_count: 42,
  telemetry: {
    cpu_utilization: 0.45,
    memory_utilization: 0.62,
    free_disk_bytes: 800 * 1024 * 1024,
    disk_watermark: 'redline',
    disk_redline: true,
    sidecar_healthy: false,
    plugins: [],
  },
  red_flags: ['disk_redline', 'sidecar_unhealthy', 'plugin_circuit_open:ext-ml-eval'],
  created_at: '2026-12-01T00:00:00Z',
};

function renderAdminRoute(initialPath: string) {
  return render(
    <MemoryRouter initialEntries={[initialPath]}>
      <ThemeProvider>
        <LocaleProvider>
          <AuthProvider>
            <AppRoutes />
          </AuthProvider>
        </LocaleProvider>
      </ThemeProvider>
    </MemoryRouter>,
  );
}

describe('Admin Ops Dashboard, Governance & Troubleshooting Workbench (Ticket 07)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    clearCsrfToken();
  });

  it('renders healthy state when 0 red flags are active and hides all 5 red flag banners', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') return jsonRes(ADMIN_ME);
      if (url === '/api/v1/admin/ops/status') return jsonRes(HEALTHY_OPS);
      if (url === '/api/v1/admin/nodes') return jsonRes({ nodes: [] });
      return jsonRes({}, 404);
    });

    renderAdminRoute('/admin/ops');

    await screen.findByTestId('ops-healthy-banner');
    expect(screen.queryByTestId('red-flag-unmatchable')).not.toBeInTheDocument();
    expect(screen.queryByTestId('red-flag-disk-redline')).not.toBeInTheDocument();
    expect(screen.queryByTestId('red-flag-open-circuit')).not.toBeInTheDocument();
    expect(screen.queryByTestId('red-flag-sidecar-or-offline')).not.toBeInTheDocument();
    expect(screen.queryByTestId('red-flag-storage-or-gc')).not.toBeInTheDocument();

    // All 3 Execution Class cards are rendered
    expect(screen.getByTestId('queue-card-lightweight')).toBeInTheDocument();
    expect(screen.getByTestId('queue-card-isolated_single')).toBeInTheDocument();
    expect(screen.getByTestId('queue-card-heavy_parallel')).toBeInTheDocument();
  });

  it('conditionally renders all 5 ADR-0010 red flag banners and supports pure monolingual zh-CN/en-US switching', async () => {
    const user = userEvent.setup();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') return jsonRes(ADMIN_ME);
      if (url === '/api/v1/admin/ops/status') return jsonRes(ALL_FIVE_RED_FLAGS_OPS);
      if (url === '/api/v1/admin/nodes') return jsonRes({ nodes: [SAMPLE_NODE] });
      return jsonRes({}, 404);
    });

    renderAdminRoute('/admin/ops');

    // All 5 red flag banners visible in zh-CN
    const rf1 = await screen.findByTestId('red-flag-unmatchable');
    const rf2 = screen.getByTestId('red-flag-disk-redline');
    const rf3 = screen.getByTestId('red-flag-open-circuit');
    const rf4 = screen.getByTestId('red-flag-sidecar-or-offline');
    const rf5 = screen.getByTestId('red-flag-storage-or-gc');

    expect(rf1).toHaveTextContent('7');
    expect(rf2).toHaveTextContent('node-disk-01');
    expect(rf3).toHaveTextContent('node-disk-01:ext-ml-eval@1.2.0');
    expect(rf4).toHaveTextContent('node-sidecar-02');
    expect(rf4).toHaveTextContent('node-offline-03');
    expect(rf5).toHaveTextContent('3');
    expect(rf5).toHaveTextContent('3.2%');
    expect(screen.queryByTestId('ops-healthy-banner')).not.toBeInTheDocument();

    // Pause polling toggle works
    await user.click(screen.getByTestId('ops-pause-toggle'));
    expect(screen.getByTestId('ops-polling-status')).toHaveTextContent('自动轮询已暂停');

    // Switch to en-US and verify zero CJK characters remain in the admin ops page
    await user.click(screen.getByTestId('locale-toggle'));
    const opsPage = screen.getByTestId('admin-ops-page');
    expect(opsPage).toHaveTextContent('Live Operations Dashboard');
    expect(opsPage).toHaveTextContent('Polling Paused');
    expect(CJK_RE.test(opsPage.textContent || '')).toBe(false);
  });

  it('expands failed evaluations to render Work Unit attempt timeline, redacted logs, and 14d TTL overflow artifact preview', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/api/v1/auth/me') return jsonRes(ADMIN_ME);
      if (url.startsWith('/api/v1/submissions?status=Failed')) {
        return jsonRes({
          submissions: [
            {
              id: 'sub-fail-100',
              user_id: 'u-stu-1',
              problem_id: 'prob-oi-1',
              problem_revision_id: 'rev-1',
              is_late: false,
              late_penalty_ratio: 0,
              active_evaluation_id: 'eval-fail-200',
              rejudge_in_progress: false,
              effective_status: 'Failed',
              effective_verdict: 'SystemError',
              has_review_record: false,
              late_waived: false,
              created_at: '2026-12-08T00:05:00Z',
            },
          ],
        });
      }
      if (url === '/api/v1/admin/evaluations/eval-fail-200/work-units') {
        return jsonRes({
          evaluation_id: 'eval-fail-200',
          submission_id: 'sub-fail-100',
          work_units: [
            {
              work_unit_id: 'wu-1',
              stage_id: 'stage-judge',
              unit_id: 'unit-case-04',
              kind: 'evaluate',
              execution_class: 'isolated_single',
              status: 'Failed',
              node_id: 'node-lab-01',
              lease_id: 'lease-abc-789',
              attempt_no: 2,
              max_attempts: 3,
              unit_outcome: 'SystemError',
              created_at: '2026-12-08T00:05:01Z',
              dispatched_at: '2026-12-08T00:05:02Z',
              finished_at: '2026-12-08T00:05:09Z',
              diagnostic_summary: {
                evaluation_id: 'eval-fail-200',
                error_category: 'SIDECAR_UNAVAILABLE',
                message: 'go-judge connection refused after retry [REDACTED]',
                stderr_tail: 'dial tcp 127.0.0.1:5050: connect: connection refused',
                overflow: true,
                attempts: [
                  {
                    attempt_no: 1,
                    node_id: 'node-lab-01',
                    lease_id: 'lease-abc-788',
                    error_category: 'LEASE_TIMEOUT',
                    recorded_at: '2026-12-08T00:05:03Z',
                  },
                ],
              },
              diagnostic_overflow_artifact: {
                name: 'diagnostic-overflow.json',
                sha256: 'abcdef0123456789abcdef0123456789',
                size_bytes: 4096,
                kind: 'blob',
                purpose: 'diagnostic_overflow',
                media_type: 'application/json',
                download_url: '/data/v1/submissions/sub-fail-100/artifacts/abcdef0123456789',
                expires_at: '2026-12-22T00:05:09Z',
              },
            },
          ],
        });
      }
      if (url === '/data/v1/submissions/sub-fail-100/artifacts/abcdef0123456789') {
        return new Response('{"full_trace":"sanitized-overflow-log-line"}', {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return jsonRes({}, 404);
    });

    renderAdminRoute('/admin/diagnostics');

    const expandBtn = await screen.findByTestId('expand-eval-eval-fail-200');
    await user.click(expandBtn);

    const timelinePanel = await screen.findByTestId('work-unit-timeline-panel');
    expect(timelinePanel).toHaveTextContent('stage-judge / unit-case-04');
    expect(timelinePanel).toHaveTextContent('lease-abc-789');
    expect(timelinePanel).toHaveTextContent('node-lab-01');
    expect(timelinePanel).toHaveTextContent('SIDECAR_UNAVAILABLE');
    expect(timelinePanel).toHaveTextContent('go-judge connection refused after retry [REDACTED]');
    expect(timelinePanel).toHaveTextContent('dial tcp 127.0.0.1:5050: connect: connection refused');

    // Preview 14d TTL diagnostic overflow artifact inline
    const overflowBox = screen.getByTestId('wu-overflow-artifact');
    expect(overflowBox).toHaveTextContent('diagnostic-overflow.json');
    await user.click(screen.getByRole('button', { name: '在线查看' }));
    await screen.findByText(/sanitized-overflow-log-line/);

    // Switch to en-US and verify zero CJK characters remain in diagnostics workbench
    await user.click(screen.getByTestId('locale-toggle'));
    const diagPage = screen.getByTestId('admin-diagnostics-page');
    expect(diagPage).toHaveTextContent('SystemError Troubleshooting Workbench');
    expect(CJK_RE.test(diagPage.textContent || '')).toBe(false);

    expect(
      fetchSpy.mock.calls.some(([u]) => u === '/api/v1/admin/evaluations/eval-fail-200/work-units'),
    ).toBe(true);
  });

  it('issues 15m enrollment token, toggles draining, and shows archive security error on plugin upload', async () => {
    const user = userEvent.setup();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = (init?.method || 'GET').toUpperCase();
      if (url === '/api/v1/auth/me') return jsonRes(ADMIN_ME);
      if (url === '/api/v1/admin/nodes' && method === 'GET') return jsonRes({ nodes: [SAMPLE_NODE] });
      if (url === '/api/v1/admin/nodes/enrollment-tokens' && method === 'POST') {
        return jsonRes(
          {
            token_id: 'enr-1',
            enrollment_token: 'sim_enr_one_time_secret_15m',
            note: 'Lab 01',
            expires_at: '2026-12-08T00:30:00Z',
          },
          201,
        );
      }
      if (url === '/api/v1/admin/nodes/node-disk-01/drain' && method === 'POST') {
        return jsonRes({ node: { ...SAMPLE_NODE, draining: true } });
      }
      if (url === '/api/v1/plugins' && method === 'GET') return jsonRes({ plugins: [] });
      if (url === '/api/v1/admin/plugins/packages' && method === 'POST') {
        return jsonRes(
          {
            error: {
              code: 'VALIDATION_ERROR',
              message: 'archive contains forbidden path traversal entry',
            },
          },
          400,
        );
      }
      return jsonRes({}, 404);
    });

    renderAdminRoute('/admin/nodes');

    await screen.findByText('judge-lab-01');
    await user.click(screen.getByRole('button', { name: '签发准入令牌' }));
    await screen.findByText('sim_enr_one_time_secret_15m');

    await user.click(screen.getByRole('button', { name: '切换排空' }));
    await waitFor(() => {
      expect(
        fetchSpy.mock.calls.some(
          ([u, init]) => u === '/api/v1/admin/nodes/node-disk-01/drain' && init?.method === 'POST',
        ),
      ).toBe(true);
    });

    // Switch to Plugins tab and verify security rejection feedback
    await user.click(screen.getByTestId('admin-tab-plugins'));
    const fileInput = await screen.findByTestId('plugin-package-input');
    const badArchive = new File(['bad'], 'evil.tar.gz', { type: 'application/gzip' });
    await user.upload(fileInput, badArchive);
    await user.click(screen.getByRole('button', { name: '上传并注册插件包' }));

    const errBanner = await screen.findByTestId('plugin-upload-error');
    expect(errBanner).toHaveTextContent('VALIDATION_ERROR');
    expect(errBanner).toHaveTextContent('archive contains forbidden path traversal entry');
  });
});
