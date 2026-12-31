import { setTimeout as delay } from 'node:timers/promises';
import { command, isolateEngine } from './smoke.mjs';

// The hosted runner saves a native image before we enter the same offline
// namespace used by the ZIP smoke tests. Never open the host socket here.
isolateEngine();
const run = (exe, ...args) => command(process.cwd(), process.env, exe, args);
const docker = (...args) => run('docker', '--host', 'unix:///var/run/docker.sock', ...args);
for (const family of ['-4', '-6']) {
  if (run('ip', family, 'route', 'show', 'default')) throw new Error('Unexpected external route in offline namespace');
}
if (docker('image', 'ls', '-aq') || docker('ps', '-aq')) throw new Error('Expected a fresh private daemon');
console.log('No external route; fresh private Docker daemon ready');
docker('load', '--input', process.argv[2]);
const id = docker('run', '--detach', '--pull=never', '--network=none', '--read-only', '--cap-drop=ALL',
  '--user=65534:65534', '--health-cmd=test -r /proc/1/status', '--health-interval=1s', '--health-timeout=2s',
  '--health-retries=3', '--entrypoint=/bin/sh', 'simulsys-diagnostics:offline', '-ec', 'exec sleep 90');
try {
  const exec = docker('exec', id, '/bin/sh', '-ec', 'test -r /proc/1/status && echo ready');
  if (exec !== 'ready') throw new Error('Private Docker exec did not return the probe result');
  console.log('Private Docker exec passed');
  const until = Date.now() + 30_000;
  for (;;) {
    const health = docker('inspect', '--format', '{{.State.Health.Status}}', id);
    if (health === 'healthy') break;
    if (health !== 'starting' || Date.now() >= until) throw new Error('Private Docker health check failed');
    await delay(500);
  }
  console.log('Private Docker health check passed');
} finally {
  docker('rm', '-fv', id);
}
