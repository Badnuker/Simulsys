#!/usr/bin/env node
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';

// The local hook and CI must interpret the same first line, not Git's folded %s.
const title = /^(feat|fix|perf|refactor|test|build|ci|docs|style|chore|revert|license)\([a-z0-9]+(?:-[a-z0-9]+)*\)!?: [A-Za-z][ -~]*$/;
function check(message, label) {
  const [subject, second] = message.replaceAll('\r\n', '\n').split('\n', 2);
  if (!title.test(subject) || subject.trimEnd() !== subject || second) {
    console.error(`${label}: expected type(scope): English description, then a blank line before the body. See CONTRIBUTING.md.`);
    process.exitCode = 1;
  }
}

const [mode, value, ...extra] = process.argv.slice(2);
if (mode === '--file' && value && !extra.length) {
  check(readFileSync(value, 'utf8'), 'commit-msg');
} else if (mode === '--since' && /^[a-f0-9]{40}$/.test(value ?? '') && !extra.length) {
  // Use a reachable policy baseline rather than the previous remote tip: after a
  // history rewrite the old tip may be unavailable on a fresh Actions checkout.
  execFileSync('git', ['merge-base', '--is-ancestor', value, 'HEAD']);
  const log = execFileSync('git', ['log', '--no-merges', '-z', '--format=%H%x00%B', `${value}..HEAD`], { encoding: 'utf8' });
  const fields = log.split('\0');
  for (let i = 0; i < fields.length - 1; i += 2) check(fields[i + 1], fields[i].slice(0, 12));
  if (!process.exitCode) console.log(`Validated ${(fields.length - 1) / 2} non-merge commit messages.`);
} else {
  console.error('Usage: node scripts/check-commit-message.mjs --file <message-file> | --since <full-base-sha>');
  process.exitCode = 2;
}
