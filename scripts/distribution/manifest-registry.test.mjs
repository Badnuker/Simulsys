import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import fs from 'node:fs';
import { createServer } from 'node:http';
import path from 'node:path';
import test from 'node:test';
import { promisify } from 'node:util';
import { cli, fixture, oci, write } from './manifest-fixture.mjs';

test('a registry digest produces the same release as its unpublished OCI layout', async (t) => {
  const { input, inputs } = fixture(t, (service, type, index) => {
    if (type === `${oci}index.v1+json` && ['panel', 'judge-node', 'go-judge'].includes(service)) {
      index.manifests.pop();
    }
  });
  input.platforms = ['linux/amd64'];
  const { layout, ref } = input.images.panel;
  const published = JSON.parse(cli('create', write(inputs, input)).stdout);
  // Serve the same content-addressed documents through the read-only Distribution endpoints.
  const server = createServer((request, response) => {
    if (request.url === '/v2/') return response.end('{}');
    const match = request.url.match(/^\/v2\/staging\/panel\/(manifests|blobs)\/sha256:([a-f0-9]{64})$/);
    if (!match) return response.writeHead(404).end();
    const bytes = fs.readFileSync(path.join(layout, 'blobs', 'sha256', match[2]));
    response.writeHead(200, {
      'Content-Type': JSON.parse(bytes).mediaType ?? 'application/octet-stream',
      'Content-Length': bytes.length,
      'Docker-Content-Digest': `sha256:${match[2]}`,
    });
    response.end(bytes);
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => server.close());
  input.images.panel = ref.replace('localhost:5000', `127.0.0.1:${server.address().port}`);
  const { stdout } = await promisify(execFile)(process.execPath,
    [path.join(import.meta.dirname, 'manifest.mjs'), 'create', write(inputs, input)], { timeout: 10000 });
  assert.deepEqual(JSON.parse(stdout), published);
});
