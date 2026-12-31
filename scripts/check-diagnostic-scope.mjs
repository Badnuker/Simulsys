import { execFileSync } from 'node:child_process';

// Only probes and their tests may use an older unsigned ZIP. Never accept
// changes to the build, deployment payload, promotion code or Actions YAML.
const paths = new Set([
  'scripts/tests/distribution-diagnostics.test.mjs',
  ...['contracts.mjs', 'diagnostics.mjs', 'diagnostics-engine.mjs', 'install.test.mjs',
    'isolated-engine.sh', 'smoke.mjs', 'standalone-smoke.mjs', 'standalone-smoke.test.mjs',
    'multinode-smoke.mjs', 'multinode-smoke.test.mjs'].map(name => `scripts/distribution/${name}`),
]);

export const diagnosticPath = path => paths.has(path);

export function diagnosticScope(cwd, base) {
  const git = (...args) => execFileSync('git', ['--no-replace-objects', ...args], { cwd, encoding: 'utf8' }).trimEnd();
  const branch = git('branch', '--show-current');
  if (!/^diagnostics\/[a-z0-9][a-z0-9_-]*$/.test(branch)) throw new Error('Require diagnostics/<slug>');
  if (git('status', '--porcelain')) throw new Error('Require a clean diagnostic checkout');
  const tip = git('rev-parse', 'HEAD');
  if (!/^[0-9a-f]{40}$/.test(base) || git('merge-base', base, tip) !== base) throw new Error('Branch is not based on current main');
  const range = `${base}..${tip}`;
  if (git('rev-list', '--merges', '--max-count=1', range)) throw new Error('Diagnostic history must be linear');
  // Walk every patch, not only the final diff. A revert also pushes the
  // intermediate commit. Disabling rename detection checks both paths.
  const changed = git('log', '--format=', '--name-only', '--no-renames', '-z', range).split('\0').filter(Boolean);
  if (!changed.length) throw new Error('Empty diagnostic change');
  for (const path of changed) {
    if (!diagnosticPath(path)) throw new Error(`Change outside diagnostic scope: ${path}`);
  }
  return { branch, base, tip };
}

if (import.meta.main) {
  const base = execFileSync('git', ['ls-remote', '--exit-code', 'origin', 'refs/heads/main'], { encoding: 'utf8' }).split('\t')[0];
  console.log(JSON.stringify(diagnosticScope(process.cwd(), base)));
}
