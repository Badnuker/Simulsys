import { execFileSync, spawnSync } from 'node:child_process';
import { randomInt } from 'node:crypto';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readlinkSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { machine, tmpdir } from 'node:os';
import { join, relative, resolve, sep, isAbsolute } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { parseArgs } from 'node:util';
import { bundleMetadata, extractBundle } from './bundle.mjs';

export function requireSandboxVerdicts(passed) {
  for (const name of ['c_Accepted', 'cpp_Accepted', 'python3_Accepted', 'cpp_MemoryLimitExceeded_CgroupOOM',
    'cpp_RuntimeError_SIGFPE', 'Interactive_AdminCancel_ImmediateCgroupKill']) {
    if (!passed.some(test => test.endsWith(`/${name}`))) throw new Error(`missing required verdict: ${name}`);
  }
}

export function smokeOptions(args = process.argv.slice(2)) {
  const { values, positionals: [zip, platform, ...extra] } = parseArgs({
    args, allowPositionals: true, options: {
      candidate: { type: 'boolean' }, isolated: { type: 'boolean' }, inspect: { type: 'boolean' },
    }
  });
  if (!zip || !['linux/amd64', 'linux/arm64'].includes(platform) || extra.length ||
    (values.inspect && (!values.candidate || values.isolated))) {
    throw new Error('Expected ZIP linux/ARCH [--candidate [--inspect]] [--isolated]');
  }
  return { zip, platform, ...values };
}

// Runner logs are public. Classify known failure signals, never echo the
// matched text: even a single log line may contain passwords or node tokens.
const failureSignals = [
  [/checksum mismatch|wrong image identity|cannot import/i, 'image verification'],
  [/cannot create deployment|invalid compose settings/i, 'compose creation'],
  [/configuration failed/i, 'configuration'],
  [/services not ready|unhealthy/i, 'readiness'],
  [/permission denied|operation not permitted/i, 'permission denied'],
  [/address already in use|port is already allocated/i, 'port collision'],
  [/no space left/i, 'disk full'],
  [/read-only file system/i, 'read-only filesystem'],
  [/no such file or directory/i, 'missing file'],
  [/no such host|server misbehaving|temporary failure in name resolution/i, 'DNS'],
  [/connection refused/i, 'connection refused'],
  [/network is unreachable|no route to host/i, 'unreachable network'],
  [/deadline exceeded|timed? ?out/i, 'timeout'],
  [/x509|tls handshake/i, 'certificate'],
  [/authentication failed|unauthenticated|unauthorized/i, 'authentication'],
  [/bootstrap.*fail|failed to bootstrap/i, 'bootstrap'],
  [/panic:|fatal:/i, 'fatal error'],
  [/oci runtime|runc exec|exec failed|start exec|exec process|containerd/i, 'container runtime exec'],
  [/namespace|setns/i, 'namespace'],
  [/cgroup/i, 'cgroup'],
  [/apparmor/i, 'AppArmor'],
  [/not found|executable file/i, 'command not found'],
  [/no response|rejecting connections/i, 'database unavailable'],
  [/failed to connect|could not connect/i, 'connect failed'],
  [/accepting connections/i, 'database accepting connections'],
  [/no such process|process already finished/i, 'process unavailable'],
  [/\/proc\//i, 'procfs'],
  [/\/run\//i, 'runtime directory'],
  [/runc-process/i, 'exec spec'],
  [/\/run\/containerd\//i, 'containerd state'],
  [/\/run\/docker\//i, 'Docker state'],
  [/\/run\/user\//i, 'login session'],
  [/\/run\/systemd\//i, 'systemd state'],
  [/\/run\/lock\//i, 'lock directory'],
  [/\/bin\/sh/i, 'shell path'],
  [/chdir|current working directory/i, 'working directory'],
  [/resolv\.conf/i, 'resolver file'],
  [/log\.json/i, 'runtime log'],
  [/fork\/exec/i, 'spawn'],
];

function signals(text) {
  return failureSignals.filter(([pattern]) => pattern.test(text)).map(([, label]) => label).join(', ');
}

export function runInstaller(cwd, env, exe, args, config, input) {
  const result = run(cwd, env, exe, args, input);
  if (result.status === 0) return;
  const details = [signals(result.stderr)];
  const identity = join(config, 'deployment.id');
  if (existsSync(identity)) {
    const project = readFileSync(identity, 'utf8').trim();
    if (/^simulsys-[a-f0-9]{24}$/.test(project)) {
      const inspect = (...argv) => spawnSync('docker', argv, { cwd, env, encoding: 'utf8', timeout: 5000 });
      const ps = inspect('ps', '-aq', '--filter', `label=com.docker.compose.project=${project}`);
      for (const id of (ps.stdout ?? '').split(/\s+/).filter(Boolean)) {
        const status = inspect('inspect', '--format', '{{index .Config.Labels "com.docker.compose.service"}} ' +
          '{{.State.Status}} {{.State.ExitCode}} {{if .State.Health}}{{.State.Health.Status}}{{end}}', id).stdout?.trim();
        if (!/^(postgres|panel|go-judge|judge-node|caddy(?:-web)?) (created|running|restarting|exited|dead|paused) \d+(?: (healthy|starting|unhealthy))?$/.test(status)) continue;
        const logs = inspect('logs', '--tail', '50', id);
        const summary = [status, signals(`${logs.stdout}\n${logs.stderr}`)];
        if (status.endsWith(' unhealthy')) {
          const history = inspect('inspect', '--format', '{{json .State.Health.Log}}', id);
          const last = history.status === 0 ? JSON.parse(history.stdout)?.at(-1) : null;
          if (Number.isInteger(last?.ExitCode)) summary.push(`probe=${last.ExitCode}`, signals(last.Output));
          // Running the shell builtin separately distinguishes a service refusal
          // from an engine unable to launch *any* container health command.
          const shell = inspect('exec', id, '/bin/sh', '-c', ':');
          summary.push(`exec=${shell.status ?? 'timeout'}`, signals(`${shell.stdout}\n${shell.stderr}`));
        }
        details.push(summary.filter(Boolean).join(' '));
      }
    }
  }
  throw new Error([failure(exe, result), ...details].filter(Boolean).join('; '));
}

function failure(exe, result) {
  return `${exe} failed (${result.error?.code ?? result.signal ?? `exit ${result.status}`})`;
}

function run(cwd, env, exe, args, input) {
  return spawnSync(exe, args, { cwd, env, input, encoding: 'utf8', timeout: 900_000, maxBuffer: 16 << 20 });
}

// Never print stderr, argv or inspect output. They may contain bootstrap material.
export function command(cwd, env, exe, args, input) {
  const result = run(cwd, env, exe, args, input);
  if (result.status !== 0) throw new Error(failure(exe, result));
  return result.stdout.trim();
}

export async function freePorts(count) {
  const servers = [];
  try {
    while (servers.length < count) {
      const server = createServer();
      await new Promise((resolve, reject) => server.once('error', reject).listen(0, '127.0.0.1', resolve));
      servers.push(server);
    }
    return servers.map(server => server.address().port);
  } finally {
    for (const server of servers) server.close();
  }
}

function checkHost({ root, env, platform, images, offline }, candidate) {
  const [arch, hardware] = platform === 'linux/arm64' ? ['arm64', 'aarch64'] : ['x64', 'x86_64'];
  if (process.platform !== 'linux' || process.arch !== arch || machine() !== hardware ||
    (env.RUNNER_ARCH && env.RUNNER_ARCH.toLowerCase() !== arch)) {
    throw new Error(`Expected native ${platform}; use --candidate --inspect for ZIP inspection only`);
  }
  env.DOCKER_HOST = 'unix:///var/run/docker.sock';
  const docker = (...args) => command(root, env, 'docker', args);
  const info = docker('info', '--format', '{{.OSType}}/{{.Architecture}} {{.CgroupVersion}} {{.MemoryLimit}}');
  if (![`${platform} 2 true`, `linux/${hardware} 2 true`].includes(info)) {
    throw new Error(`Expected native ${platform} Docker with cgroup v2 and memory limits`);
  }
  const entries = docker('image', 'ls', '-a', '--no-trunc', '--digests', '--format',
    '{{.Repository}}:{{.Tag}} {{.ID}} {{.Digest}}').split('\n').map(line => line.split(' '));
  for (const [name, image] of Object.entries(images)) {
    const ids = new Set([image.id, image.digest, image.index]);
    for (const [tag, id, digest] of entries) {
      if (!candidate && (ids.has(id) || ids.has(digest))) throw new Error(`Clean Docker host required: ${name} already cached`);
      if (offline && tag.replace(/^docker.io\//, '') === image.ref && !ids.has(id)) {
        throw new Error(`Refusing to replace an existing ${name} offline image`);
      }
    }
  }
}

// Re-exec the CLI with its own loopback-only network, PID tree, /run and Docker
// daemon. This also contains platform.mjs, which uses /var/run/docker.sock.
export function isolateEngine() {
  const env = process.env;
  if (process.platform !== 'linux' || env.GITHUB_ACTIONS !== 'true' || env.RUNNER_ENVIRONMENT !== 'github-hosted') {
    throw new Error('--isolated requires a disposable GitHub-hosted Linux runner');
  }
  if (env.SIMULSYS_PRIVATE_ENGINE === '1') {
    const netns = readFileSync('/run/simulsys-netns', 'utf8').trim();
    if (netns !== readlinkSync('/proc/self/ns/net')) throw new Error('Missing isolated network namespace');
    return;
  }
  const pass = ['HOME', 'PATH', 'USER', 'LANG', 'CI', 'GITHUB_ACTIONS', 'RUNNER_ENVIRONMENT', 'RUNNER_ARCH',
    'PLAYWRIGHT_BROWSERS_PATH', 'GOROOT', 'GOPATH', 'GOMODCACHE', 'GOCACHE'];
  const child = spawnSync('sudo', ['-n', 'unshare', '--net', '--mount', '--pid', '--fork', '--kill-child', '--mount-proc',
    'sh', join(import.meta.dirname, 'isolated-engine.sh'), ...pass.filter(k => env[k]).map(k => `${k}=${env[k]}`),
    'GOPROXY=off', process.execPath, ...process.argv.slice(1)], { stdio: 'inherit' });
  if (child.status !== 0) throw new Error('Offline smoke failed in the disposable Docker namespace');
  process.exit(0);
}

export async function withBundle(zip, { platform, candidate, isolated, inspect }, run) {
  if (isolated) {
    if (!bundleMetadata(zip).offline) throw new Error('--isolated is only for offline ZIPs');
    isolateEngine();
  }
  const scratch = realpathSync(tmpdir());
  const fromRepo = relative(realpathSync(resolve(import.meta.dirname, '../..')), scratch);
  if (!isAbsolute(fromRepo) && fromRepo !== '..' && !fromRepo.startsWith(`..${sep}`)) {
    throw new Error('Set TMPDIR outside the project before running ZIP smoke tests');
  }
  const work = mkdtempSync(join(scratch, 'simulsys-smoke-'));
  try {
    const root = join(work, 'deploy');
    const bundle = extractBundle(zip, platform, root);
    const env = Object.fromEntries(Object.entries(process.env).filter(([key]) =>
      !/^(?:SIMULSYS_|COMPOSE_|DOCKER_|POSTGRES_|INTERNAL_DATA_BASE_URL|PUBLIC_BASE_URL|TRUSTED_PROXIES)/i.test(key)));
    env.DOCKER_CONFIG = join(work, 'docker');
    mkdirSync(env.DOCKER_CONFIG);
    // A nonempty auth map suppresses Docker CLI's automatic default credential helper discovery.
    writeFileSync(join(env.DOCKER_CONFIG, 'config.json'), JSON.stringify({ auths: { 'unused.invalid': {} } }));
    const context = { ...bundle, env, root, platform };
    if (inspect) return await run(context);
    if (isolated && !bundle.offline) throw new Error('Offline ZIP changed during isolation');
    if (!candidate && bundle.offline && !isolated) throw new Error('Formal offline smoke requires explicit --isolated');
    checkHost(context, candidate);
    return await run(context);
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

// These probes synchronously recreate containers between requests. Do not
// carry an idle socket from the previous container into its replacement.
export function probe(url, options = {}) {
  return fetch(url, { ...options, headers: { ...options.headers, Connection: 'close' } });
}

// Use only the installed Panel's public HTTP surface. Never pass credentials to
// curl, persist a cookie jar, or put a response body in a failure message.
export async function login(baseURL, password) {
  const headers = {};
  async function request(path, body) {
    const tar = Buffer.isBuffer(body);
    const options = body === undefined ? { headers } : {
      method: 'POST', body: tar ? body : JSON.stringify(body),
      headers: { ...headers, 'Content-Type': tar ? 'application/x-tar' : 'application/json' },
    };
    const result = await probe(baseURL + path, { ...options, redirect: 'error', signal: AbortSignal.timeout(30_000) });
    if (!result.ok) throw new Error(`${options.method ?? 'GET'} ${path.split('?')[0]}: HTTP ${result.status}`);
    return result;
  }
  const response = await request('/api/v1/auth/login', { username: 'admin', password });
  const cookies = response.headers.getSetCookie().map(cookie => cookie.split(';')[0]);
  const { csrf_token } = await response.json();
  headers.Cookie = cookies.join('; ');
  headers['X-CSRF-Token'] = cookies.find(cookie => cookie.startsWith('simulsys_csrf='))?.split('=')[1] || csrf_token;
  if (!headers.Cookie || !headers['X-CSRF-Token']) throw new Error('Missing Panel session or CSRF token');
  const api = async (path, body) => {
    const result = await request('/api/v1' + path, body);
    if (result.status !== 204) return result.json();
  };
  api.download = async path => Buffer.from(await (await request(path)).arrayBuffer());
  return api;
}

function dataset() {
  const dir = mkdtempSync(join(tmpdir(), 'simulsys-dataset-'));
  try {
    // Different data for each problem ensures another node cannot pass on an old cache hit.
    const value = randomInt(1, 1_000_000_000);
    const files = {
      'dataset.json': JSON.stringify({ subtasks: [{ id: 'st1', label: 'Basic', points: 100, count: 2, fail_fast: true, visibility: 'public' }] }),
      'cases/1.in': `${value} 20\n`, 'cases/1.out': `${value + 20}\n`, 'cases/2.in': '-7 15\n', 'cases/2.out': '8\n',
    };
    mkdirSync(join(dir, 'cases'));
    for (const [name, data] of Object.entries(files)) writeFileSync(join(dir, name), data);
    return execFileSync('tar', ['--format=ustar', '-cf', '-', ...Object.keys(files)], { cwd: dir });
  } finally {
    rmSync(dir, { recursive: true });
  }
}

const solutions = {
  c: '#include <stdio.h>\nint main(void){long long a,b;if(scanf("%lld%lld",&a,&b)!=2)return 1;printf("%lld\\n",a+b);return 0;}\n',
  cpp: '#include <iostream>\nint main(){long long a,b;std::cin>>a>>b;std::cout<<a+b<<"\\n";}\n',
  python3: 'a, b = map(int, input().split())\nprint(a + b)\n',
};

export async function createCodingProblem(api) {
  const { problem } = await api('/problems', {
    title: 'Deployment A+B', statement_md: 'Read two integers and output their sum.', visibility: 'public',
    plugin_id: 'plugin.oi_coding', plugin_version: '1.0.0', draft_config: {
      judge_mode: 'standard', allowed_languages: Object.keys(solutions), time_limit_ms: 1000,
      memory_limit_mb: 64, output_limit_kb: 64, io_mode: 'stdio', batch_size: 2, checker: { kind: 'token_ignore_ws' },
      subtasks: [{
        id: 'st1', label: 'Basic', points: 100, scoring_mode: 'min', fail_fast: true,
        cases: ['1', '2'].map(id => ({ id, input: `cases/${id}.in`, output: `cases/${id}.out`, visibility: 'public' })),
      }],
    },
  });
  const path = `/problems/${problem.id}`;
  const { problem: draft } = await api(path);
  await api(`${path}/dataset?expected_draft_version=${draft.draft_version}`, dataset());
  await api(`${path}/publish`, {});
  return problem.id;
}

export async function submitCoding(api, id, language = 'cpp') {
  const { evaluation } = await api(`/problems/${id}/submissions`, {
    answer_payload: {
      schema_version: 'v1', content: { language, source_code: solutions[language] }, attachments: [],
    }
  });
  return evaluation.id;
}

export async function accepted(api, id) {
  const until = Date.now() + 90_000;
  while (Date.now() < until) {
    const detail = await api(`/evaluations/${id}`);
    const { status, verdict } = detail.evaluation;
    if (status === 'Completed' && verdict === 'Accepted') return detail;
    if (['Completed', 'Failed', 'Canceled'].includes(status)) throw new Error(`Evaluation ${id}: ${status}/${verdict}`);
    await delay(1000);
  }
  throw new Error(`Evaluation ${id} did not finish`);
}
