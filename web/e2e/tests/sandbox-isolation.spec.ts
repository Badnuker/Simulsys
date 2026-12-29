import { expect, loginViaUI, test, type StackInfo } from '../support/stack';
import { clearAnswer } from '../support/solve';
import type { Page } from '@playwright/test';

async function getCsrfToken(page: Page, baseUrl: string): Promise<string> {
  const cookies = await page.context().cookies(baseUrl);
  const csrf = cookies.find((c) => c.name === 'simulsys_csrf');
  if (!csrf) {
    throw new Error('simulsys_csrf cookie not found after login');
  }
  return csrf.value;
}

async function createAndPublishProblem(
  page: Page,
  stack: StackInfo,
  input: {
    title: string;
    plugin_id: string;
    plugin_version: string;
    draft_config: Record<string, unknown>;
  },
): Promise<string> {
  const csrf = await getCsrfToken(page, stack.baseUrl);
  const createRes = await page.request.post(`${stack.baseUrl}/api/v1/problems`, {
    headers: { 'X-CSRF-Token': csrf },
    data: {
      title: input.title,
      visibility: 'public',
      plugin_id: input.plugin_id,
      plugin_version: input.plugin_version,
      statement_md: `# ${input.title}\n\nVerify real sandbox isolation and MessageChannel bridge.`,
      draft_config: input.draft_config,
    },
  });
  expect(createRes.status(), await createRes.text()).toBe(201);
  const created = (await createRes.json()) as { problem: { id: string } };
  const problemId = created.problem.id;

  const pubRes = await page.request.post(`${stack.baseUrl}/api/v1/problems/${problemId}/publish`, {
    headers: { 'X-CSRF-Token': csrf },
  });
  expect(pubRes.status(), await pubRes.text()).toBe(201);
  return problemId;
}

test.describe('Real Chromium Sandbox Isolation, Opaque Origin, MessageChannel & Fallback', () => {
  test('clears a custom answer before its debounced edit reaches the host', async ({ page, stack }) => {
    await page.clock.install();
    await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);
    const problemId = await createAndPublishProblem(page, stack, {
      title: 'E2E Clear Pending Custom Answer',
      plugin_id: 'plugin.reference_slots',
      plugin_version: '1.0.0',
      draft_config: { prompt_note: 'Clear a pending answer', max_points: 100 },
    });
    await page.goto(`${stack.baseUrl}/problems/${problemId}`, { waitUntil: 'domcontentloaded' });
    const answer = page.frameLocator('[data-testid="plugin-slot-iframe-answer_input"]').getByTestId('ref-answer-textarea');
    const basic = page.getByTestId('widget-form-schema').getByRole('textbox');
    await expect(answer).toBeVisible();
    await expect(page.getByRole('heading', { name: 'E2E Clear Pending Custom Answer' })).toHaveCount(1);
    await expect(page.getByTestId('problem-detail-page')).not.toContainText('plugin.reference_slots');
    await page.clock.pauseAt(await page.evaluate(() => Date.now() + 1000));
    await answer.fill('Discard this text');
    await clearAnswer(page);
    await expect(answer).toHaveValue('');
    await page.clock.runFor(250);

    // The native view reads the host answer, not the iframe's local textarea.
    await page.getByTestId('plugin-slot-switch-basic-answer_input').click();
    await expect(basic).toHaveValue('');
    await page.getByTestId('plugin-slot-retry-answer_input').click();
    await answer.fill('After clear');
    await page.clock.runFor(250);
    await page.clock.resume();
    await page.getByTestId('plugin-slot-switch-basic-answer_input').click();
    await expect(basic).toHaveValue('After clear');
  });

  test('verifies sandbox=allow-scripts, Opaque Origin, connect-src none, CORS ESM, offline WASM, uploadBlob, zero-reload theme/locale sync, and ERROR + 5s timeout fallback', async ({
    page,
    stack,
  }) => {
    await loginViaUI(page, stack.baseUrl, stack.adminUser, stack.adminPass);

    const refProblemId = await createAndPublishProblem(page, stack, {
      title: 'E2E Reference All-Slots Problem',
      plugin_id: 'plugin.reference_slots',
      plugin_version: '1.0.0',
      draft_config: {
        prompt_note: 'Complete via sandboxed answer_input slot',
        max_points: 100,
      },
    });

    const timeoutProblemId = await createAndPublishProblem(page, stack, {
      title: 'E2E Reference 5s Timeout Problem',
      plugin_id: 'plugin.reference_timeout',
      plugin_version: '1.0.0',
      draft_config: {
        prompt_note: 'Trigger deterministic 5s handshake timeout in report_viewer',
        max_points: 100,
      },
    });

    // 1. Verify /plugin-assets CORS headers for offline ES Module loading across Origin: null.
    const jsAssetRes = await page.request.get(
      `${stack.baseUrl}/plugin-assets/plugin.reference_slots/1.0.0/report-viewer/app.js`,
    );
    expect(jsAssetRes.status()).toBe(200);
    expect(jsAssetRes.headers()['access-control-allow-origin']).toBe('*');
    expect(jsAssetRes.headers()['access-control-allow-credentials']).toBeUndefined();

    const htmlAssetRes = await page.request.get(
      `${stack.baseUrl}/plugin-assets/plugin.reference_slots/1.0.0/report-viewer/index.html`,
    );
    expect(htmlAssetRes.status()).toBe(200);
    const reportCsp = htmlAssetRes.headers()['content-security-policy'] ?? '';
    expect(reportCsp).toContain("connect-src 'none'");
    expect(reportCsp).toContain("'wasm-unsafe-eval'");

    // 2. Open reference_slots problem and exercise answer_input slot + uploadBlob over MessageChannel.
    await page.goto(`${stack.baseUrl}/problems/${refProblemId}`, { waitUntil: 'domcontentloaded' });

    const answerIframeEl = page.getByTestId('plugin-slot-iframe-answer_input');
    await expect(answerIframeEl).toBeVisible();
    const answerSandbox = await answerIframeEl.getAttribute('sandbox');
    expect(answerSandbox).toBe('allow-scripts');
    expect(answerSandbox).not.toContain('allow-same-origin');

    const answerFrame = page.frameLocator('[data-testid="plugin-slot-iframe-answer_input"]');
    await expect(answerFrame.getByTestId('ref-answer-textarea')).toBeVisible();
    await answerFrame.getByTestId('ref-answer-textarea').fill('Hello from opaque-origin answer_input');
    await answerFrame.getByTestId('ref-upload-blob-btn').click();
    await expect(answerFrame.getByTestId('ref-upload-status')).toContainText('reference-sketch.txt');

    // Submit the answer through the host Submit button and wait for real evaluation completion.
    await page.getByTestId('submit-answer-button').click();
    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
      timeout: 30_000,
    });
    await expect(page.getByTestId('report-verdict-value')).toContainText(/Accepted|通过/);

    // 3. Verify report_viewer iframe sandbox isolation, Opaque Origin, connect-src 'none', and offline WASM.
    const reportIframeEl = page.getByTestId('plugin-slot-iframe-report_viewer');
    await expect(reportIframeEl).toBeVisible();
    const reportSandbox = await reportIframeEl.getAttribute('sandbox');
    expect(reportSandbox).toBe('allow-scripts');
    expect(reportSandbox).not.toContain('allow-same-origin');

    const reportFrameLoc = page.frameLocator('[data-testid="plugin-slot-iframe-report_viewer"]');
    await expect(reportFrameLoc.getByTestId('ref-report-context')).toContainText('origin=null');
    await expect(reportFrameLoc.getByTestId('ref-wasm-result')).toHaveText('WASM OK: 19 + 23 = 42');

    // Locate the real Chromium Frame object for the sandboxed report_viewer iframe.
    const reportFrame = page
      .frames()
      .find((f) => f.url().includes('/plugin-assets/plugin.reference_slots/1.0.0/report-viewer/index.html'));
    expect(reportFrame, 'report_viewer Chromium Frame should be attached').toBeTruthy();

    // Run in-frame security isolation probes inside the real Chromium sandboxed iframe.
    const probe = await reportFrame!.evaluate(async () => {
      const origin = window.origin;
      let cookieAccessThrew = false;
      let cookieValue = '';
      try {
        cookieValue = document.cookie;
      } catch {
        cookieAccessThrew = true;
      }

      let parentDocBlocked = false;
      let parentDocErrName = '';
      try {
        // Attempting to read parent document across opaque origin MUST throw SecurityError.
        void window.parent.document.title;
      } catch (err) {
        parentDocBlocked = true;
        parentDocErrName = err instanceof Error ? err.name : String(err);
      }

      let sameHostFetchBlocked = false;
      try {
        await fetch('/api/v1/auth/me');
      } catch {
        sameHostFetchBlocked = true;
      }

      let externalFetchBlocked = false;
      try {
        await fetch('https://example.com/');
      } catch {
        externalFetchBlocked = true;
      }

      // Stamp an ephemeral JS sentinel on window to prove zero-reload during theme/locale sync.
      (window as unknown as Record<string, string>).__e2eNoReloadSentinel = 'alive-no-reload';

      return {
        origin,
        cookieAccessThrew,
        cookieValue,
        parentDocBlocked,
        parentDocErrName,
        sameHostFetchBlocked,
        externalFetchBlocked,
      };
    });

    expect(probe.origin).toBe('null');
    expect(probe.cookieValue).toBe('');
    expect(probe.parentDocBlocked).toBe(true);
    expect(probe.parentDocErrName).toBe('SecurityError');
    expect(probe.sameHostFetchBlocked).toBe(true);
    expect(probe.externalFetchBlocked).toBe(true);

    // 4. Verify zero-reload Theme (Light/Dark) and Locale (zh-CN/en-US) live sync via UPDATE_CONTEXT.
    const initialCtx = await reportFrameLoc.getByTestId('ref-report-context').textContent();
    const initialTheme = initialCtx?.includes('theme=dark') ? 'dark' : 'light';
    const expectedNextTheme = initialTheme === 'dark' ? 'light' : 'dark';
    const initialLocale = initialCtx?.includes('locale=en-US') ? 'en-US' : 'zh-CN';
    const expectedNextLocale = initialLocale === 'en-US' ? 'zh-CN' : 'en-US';

    await page.getByTestId('theme-toggle').click();
    await expect(reportFrameLoc.getByTestId('ref-report-context')).toContainText(
      `theme=${expectedNextTheme}`,
    );

    await page.getByTestId('locale-toggle').click();
    await expect(reportFrameLoc.getByTestId('ref-report-context')).toContainText(
      `locale=${expectedNextLocale}`,
    );

    // Confirm the active iframe was NEVER reloaded (sentinel survived both host toggles).
    const sentinelAfterSync = await reportFrame!.evaluate(
      () => (window as unknown as Record<string, string>).__e2eNoReloadSentinel,
    );
    expect(sentinelAfterSync).toBe('alive-no-reload');

    // Toggle back to default light/zh-CN for consistency.
    await page.getByTestId('theme-toggle').click();
    await page.getByTestId('locale-toggle').click();

    // 5. Verify deterministic runtime ERROR fallback + Retry Load recovery.
    await reportFrameLoc.getByTestId('ref-trigger-error').click();
    await expect(page.getByTestId('plugin-slot-iframe-report_viewer')).toHaveCount(0);
    await expect(page.getByTestId('plugin-slot-fallback-report_viewer')).toBeVisible();
    await expect(page.getByTestId('plugin-slot-fallback-report_viewer')).toContainText('SIMULATED_FATAL');

    await page.getByTestId('plugin-slot-retry-report_viewer').click();
    await expect(page.getByTestId('plugin-slot-iframe-report_viewer')).toHaveCount(1);
    await expect(
      page.frameLocator('[data-testid="plugin-slot-iframe-report_viewer"]').getByTestId('ref-wasm-result'),
    ).toHaveText('WASM OK: 19 + 23 = 42');

    // 6. Verify user "Switch to basic view" + "Restore" toggle.
    await page.getByTestId('plugin-slot-switch-basic-report_viewer').click();
    await expect(page.getByTestId('plugin-slot-iframe-report_viewer')).toHaveCount(0);
    await expect(page.getByTestId('plugin-slot-fallback-report_viewer')).toBeVisible();

    await page.getByTestId('plugin-slot-retry-report_viewer').click();
    await expect(page.getByTestId('plugin-slot-iframe-report_viewer')).toHaveCount(1);
    await expect(
      page.frameLocator('[data-testid="plugin-slot-iframe-report_viewer"]').getByTestId('ref-wasm-result'),
    ).toHaveText('WASM OK: 19 + 23 = 42');

    // 7. Verify deterministic 5s handshake timeout fallback on plugin.reference_timeout.
    await page.goto(`${stack.baseUrl}/problems/${timeoutProblemId}`, { waitUntil: 'domcontentloaded' });
    // Fill built-in form widget (plugin.reference_timeout only declares report_viewer slot).
    await page.locator('[data-testid="widget-form-schema"] input, [data-testid="widget-form-schema"] textarea').first().fill('trigger 5s timeout report');
    await page.getByTestId('submit-answer-button').click();
    await expect(page.getByTestId('subpage-report')).toBeVisible();
    await expect(page.getByTestId('report-status-value')).toContainText(/Completed|已完成/, {
      timeout: 30_000,
    });

    // Initially the timeout iframe mounts in connecting state, then deterministically unmounts after 5s.
    await expect(page.getByTestId('plugin-slot-fallback-report_viewer')).toBeVisible({
      timeout: 15_000,
    });
    await expect(page.getByTestId('plugin-slot-iframe-report_viewer')).toHaveCount(0);
  });
});
