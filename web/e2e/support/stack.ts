import { spawn, type ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import { fileURLToPath } from 'node:url';
import { test as base, type Page } from '@playwright/test';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
export const REPO_ROOT = path.resolve(__dirname, '../../..');

export function reviewQueueEntry(page: Page, submissionId: string) {
  return page.getByTestId('review-workbench-3col').getByRole('button').filter({
    has: page.getByTitle(submissionId, { exact: true }),
  });
}

export interface StackInfo {
  baseUrl: string;
  opsUrl: string;
  nodeOpsUrl: string;
  adminUser: string;
  adminPass: string;
  nodeName: string;
}

interface ReadyPayload {
  ready: boolean;
  base_url: string;
  ops_url: string;
  node_ops_url: string;
  admin_user: string;
  admin_pass: string;
  node_name: string;
}

function newestMtimeMs(dir: string): number {
  let latest = 0;
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      latest = Math.max(latest, newestMtimeMs(full));
    } else if (!/\.test\.(ts|tsx)$/.test(entry.name)) {
      latest = Math.max(latest, fs.statSync(full).mtimeMs);
    }
  }
  return latest;
}

function assertFreshEmbeddedSPA(): void {
  const distIndex = path.join(REPO_ROOT, 'internal/panel/webui/dist/index.html');
  if (!fs.existsSync(distIndex)) {
    throw new Error('Embedded SPA dist is missing. Run `pnpm -r build` before `test:e2e`.');
  }
  const distMtime = fs.statSync(distIndex).mtimeMs;
  const srcMtime = Math.max(
    newestMtimeMs(path.join(REPO_ROOT, 'web/spa/src')),
    newestMtimeMs(path.join(REPO_ROOT, 'web/plugin-bridge-sdk/src')),
    fs.statSync(path.join(REPO_ROOT, 'web/spa/index.html')).mtimeMs,
  );
  if (srcMtime > distMtime + 1000) {
    throw new Error('Embedded SPA dist is older than web/spa/src. Run `pnpm -r build` before `test:e2e`.');
  }
}

async function startGoHarness(): Promise<{ info: StackInfo; stop: () => Promise<void> }> {
  assertFreshEmbeddedSPA();
  const child: ChildProcess = spawn('go', ['run', './web/e2e/harness'], {
    cwd: REPO_ROOT,
    env: process.env,
    stdio: ['pipe', 'pipe', 'pipe'],
  });

  const stderrLines: string[] = [];
  if (child.stderr) {
    const errRl = readline.createInterface({ input: child.stderr });
    errRl.on('line', (line) => {
      stderrLines.push(line);
      if (stderrLines.length > 80) stderrLines.shift();
    });
  }
  const readyDeferred = Promise.withResolvers<StackInfo>();
  const timeout = setTimeout(() => {
    readyDeferred.reject(
      new Error(
        `Timed out waiting for Go E2E harness readiness (60s).\nRecent stderr:\n${stderrLines.join('\n')}`,
      ),
    );
  }, 60_000);

  child.once('error', (err) => {
    clearTimeout(timeout);
    readyDeferred.reject(err);
  });

  child.once('exit', (code, signal) => {
    clearTimeout(timeout);
    readyDeferred.reject(
      new Error(
        `Go E2E harness exited prematurely (code=${code}, signal=${signal}).\nRecent stderr:\n${stderrLines.join('\n')}`,
      ),
    );
  });

  if (!child.stdout) {
    clearTimeout(timeout);
    readyDeferred.reject(new Error('Go E2E harness stdout is not available'));
  } else {
    const outRl = readline.createInterface({ input: child.stdout });
    outRl.on('line', (line) => {
      const trimmed = line.trim();
      if (!trimmed.startsWith('{')) return;
      try {
        const parsed = JSON.parse(trimmed) as Partial<ReadyPayload>;
        if (parsed.ready && parsed.base_url) {
          clearTimeout(timeout);
          outRl.close();
          readyDeferred.resolve({
            baseUrl: parsed.base_url,
            opsUrl: parsed.ops_url ?? '',
            nodeOpsUrl: parsed.node_ops_url ?? '',
            adminUser: parsed.admin_user ?? 'admin',
            adminPass: parsed.admin_pass ?? 'AdminPass123!',
            nodeName: parsed.node_name ?? 'e2e-node-1',
          });
        }
      } catch {
        // Ignore non-JSON log lines.
      }
    });
  }

  const info = await readyDeferred.promise;

  const stop = async () => {
    if (child.exitCode !== null) return;
    const exitDeferred = Promise.withResolvers<void>();
    const killTimer = setTimeout(() => {
      child.kill('SIGKILL');
      exitDeferred.resolve();
    }, 15_000);

    child.once('exit', () => {
      clearTimeout(killTimer);
      exitDeferred.resolve();
    });

    // Closing stdin triggers graceful shutdown + DB drop reliably on both Windows and Linux.
    child.stdin?.end();
    if (process.platform !== 'win32') {
      child.kill('SIGTERM');
    }
    await exitDeferred.promise;
  };

  return { info, stop };
}

export const test = base.extend<object, { stack: StackInfo }>({
  stack: [
    async ({ }, use) => {
      const externalUrl = process.env.SIMULSYS_E2E_BASE_URL;
      if (externalUrl) {
        await use({
          baseUrl: externalUrl.replace(/\/$/, ''),
          opsUrl: process.env.SIMULSYS_E2E_OPS_URL ?? '',
          nodeOpsUrl: '',
          adminUser: process.env.SIMULSYS_E2E_ADMIN_USER ?? 'admin',
          adminPass: process.env.SIMULSYS_E2E_ADMIN_PASS ?? 'AdminPass123!',
          nodeName: process.env.SIMULSYS_E2E_NODE_NAME ?? 'e2e-node-1',
        });
        return;
      }

      const handle = await startGoHarness();
      try {
        await use(handle.info);
      } finally {
        await handle.stop();
      }
    },
    { scope: 'worker' },
  ],
});

export { expect } from '@playwright/test';

export async function startTimedAttempt(page: Page) {
  await page.getByTestId('start-attempt-btn').click();
  // The slot is visible before the attempt starts, while the pre-start editors are still mounted.
  await test.expect(page.getByTestId('topbar-countdown-slot')).toHaveClass(/countdown-active/);
}

export async function loginViaUI(
  page: Page,
  baseUrl: string,
  username: string,
  password: string,
): Promise<void> {
  await page.goto(`${baseUrl}/login`, { waitUntil: 'domcontentloaded' });
  await page.locator('#login-username').fill(username);
  await page.locator('#login-password').fill(password);
  await page.locator('form button[type="submit"]').click();
  await page.waitForURL((u) => u.pathname === '/', { timeout: 15_000 });
  await test.expect(page.getByRole('heading', { level: 1, name: /工作台|Dashboard/ })).toBeVisible();
}

export async function logoutViaUI(page: Page): Promise<void> {
  await page.getByTestId('account-menu').click();
  await page.getByTestId('logout-button').click();
  await page.getByRole('alertdialog').getByRole('button', { name: /退出登录|Sign Out/ }).click();
  await page.waitForURL((u) => u.pathname.endsWith('/login'), { timeout: 15_000 });
}

/**
 * Builds a minimal valid POSIX USTAR tar buffer in memory for uploading problem datasets
 * through the real dataset upload input without needing external tar binaries.
 */
export function buildTarArchive(files: Record<string, string | Uint8Array>): Buffer {
  const chunks: Buffer[] = [];
  for (const [name, raw] of Object.entries(files)) {
    const content = typeof raw === 'string' ? Buffer.from(raw, 'utf8') : Buffer.from(raw);
    const header = Buffer.alloc(512, 0);
    header.write(name, 0, Math.min(name.length, 100), 'utf8');
    header.write('0000644\0', 100, 8, 'ascii');
    header.write('0000000\0', 108, 8, 'ascii');
    header.write('0000000\0', 116, 8, 'ascii');
    header.write(content.length.toString(8).padStart(11, '0') + '\0', 124, 12, 'ascii');
    header.write(Math.floor(Date.now() / 1000).toString(8).padStart(11, '0') + '\0', 136, 12, 'ascii');
    header.fill(0x20, 148, 156); // checksum placeholder spaces
    header.write('0', 156, 1, 'ascii'); // regular file
    header.write('ustar\0', 257, 6, 'ascii');
    header.write('00', 263, 2, 'ascii');

    let sum = 0;
    for (let i = 0; i < 512; i++) sum += header[i];
    header.write(sum.toString(8).padStart(6, '0') + '\0 ', 148, 8, 'ascii');

    chunks.push(header);
    if (content.length > 0) {
      chunks.push(content);
      const pad = (512 - (content.length % 512)) % 512;
      if (pad > 0) chunks.push(Buffer.alloc(pad, 0));
    }
  }
  chunks.push(Buffer.alloc(1024, 0)); // two 512-byte EOF blocks
  return Buffer.concat(chunks);
}
