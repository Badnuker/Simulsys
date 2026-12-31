#!/usr/bin/env node
// Compact, bounded, redacted summaries for Go, Vitest, pytest and Playwright logs.
// Exit status is 0 when logs were summarized (regardless of test outcome); 2 for usage/read errors.

import { readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import process from 'node:process';
import { pathToFileURL } from 'node:url';

const ANSI_RE = /\u001b(?:\[[0-?]*[ -/]*[@-~]|\][^\u0007]*(?:\u0007|\u001b\\)|[@-_])/g;
const VALID_FORMATS = new Set(['auto', 'go', 'vitest', 'pytest', 'playwright', 'generic']);
const PNPM_PREFIX_RE = /^(?:[@\w.-]+[\/\\])*[@\w.-]+\s+(?:test(?::[\w-]+)*|build|typecheck|lint):\s+/;
const SUMMARY_LINE_RE = /^\s*(\d+)\s+(passed|failed|flaky|skipped|interrupted|did not run)\b(?:\s*\([^)]*\))?\s*$/;
const LOCATION_RE = /((?:[A-Za-z]:[\\/])?[^\s()"'`,;]+?\.(?:[cm]?[jt]sx?|py|go)):(\d+)(?::\d+)?/;

export function stripAnsi(text) {
  return String(text).replace(ANSI_RE, '');
}

function cleanLine(line) {
  return stripAnsi(line).replace(/\r$/, '').replace(PNPM_PREFIX_RE, '');
}

function normalizeLines(text) {
  return stripAnsi(text).replace(/\r\n?/g, '\n').split('\n').map((line) => line.replace(PNPM_PREFIX_RE, ''));
}

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function clip(value, max = 240) {
  const text = String(value ?? '').replace(/\s+/g, ' ').trim();
  if (text.length <= max) return text;
  return `${text.slice(0, max - 1)}…`;
}

function clipLine(value, max = 300) {
  const raw = String(value ?? '').replace(/[\r\n\t]+/g, ' ');
  const leading = (raw.match(/^ */) || [''])[0];
  const text = raw.slice(leading.length).replace(/ {2,}/g, ' ').trimEnd();
  const result = `${leading}${text}`;
  if (result.length <= max) return result;
  return `${result.slice(0, max - 1)}…`;
}

function parseCounts(text) {
  const counts = {};
  const re = /(\d+)\s+(passed|failed|skipped|todo|pending|errors?|xfailed|xpassed|deselected|warnings?|flaky|interrupted|did not run)\b/g;
  let match;
  while ((match = re.exec(text))) {
    const key = match[2];
    counts[key] = (counts[key] || 0) + Number(match[1]);
  }
  return counts;
}

function addCounts(target, counts) {
  for (const [key, value] of Object.entries(counts)) {
    target[key] = (target[key] || 0) + value;
  }
  return target;
}

function hasCounts(totals) {
  return Object.values(totals).some((value) => value > 0);
}

export function detectFormat(text) {
  const clean = stripAnsi(text).replace(/\r\n?/g, '\n').split('\n')
    .map((line) => line.replace(PNPM_PREFIX_RE, '')).join('\n');
  if (/^\s*--- (?:FAIL|PASS|SKIP):/m.test(clean) ||
    /^FAIL\t\S+/m.test(clean) ||
    /^ok\s+\S+\s+[\d.]+s\b/m.test(clean) ||
    /^FAIL\s+\S+\s+(?:\[(?:build|setup) failed\]|[\d.]+s\b)/m.test(clean)) {
    return 'go';
  }
  if (/^\s*\d+\)\s+\[[^\]]+\]\s+›/m.test(clean) ||
    /^\s*\d+\s+(?:passed|failed|flaky|skipped|interrupted|did not run)(?:\s*\([^)]*\))?\s*$/m.test(clean) &&
    /(?:Running \d+ tests?|\s›\s|\.spec\.[cm]?[jt]sx?)/.test(clean)) {
    return 'playwright';
  }
  if (/^(?:=+\s+)?\d+ (?:passed|failed|errors?|skipped).* in [\d.]+s\b/m.test(clean) ||
    /^FAILED\s+\S+::/m.test(clean) ||
    /^=+\s+short test summary info\s+=+$/m.test(clean)) {
    return 'pytest';
  }
  if (/^\s*(?:Test Files|Tests)\s+.*\b\d+\s+(?:failed|passed|skipped|todo)\b/m.test(clean) ||
    /^\s*FAIL\s+\S+\s+>\s+/m.test(clean) ||
    /\bvitest\b/i.test(clean)) {
    return 'vitest';
  }
  return 'generic';
}

function extractLocation(line) {
  const match = line.match(LOCATION_RE);
  if (!match) return '';
  return `${match[1]}:${match[2]}`;
}

function firstMeaningful(lines, limit = 3) {
  const values = [];
  for (const line of lines) {
    const text = line.trim();
    if (!text) continue;
    values.push(text);
    if (values.length >= limit) break;
  }
  return values.join(' | ');
}

function collectGoFailure(lines, start) {
  const isBoundary = (line) =>
    /^\s*--- (?:PASS|FAIL|SKIP):/.test(line) ||
    /^=== (?:RUN|PAUSE|CONT|NAME)\b/.test(line) ||
    /^(?:ok|FAIL)\s+\S+/.test(line) ||
    /^(?:PASS|FAIL)\s*$/.test(line);
  let begin = start - 1;
  while (begin >= 0 && !isBoundary(lines[begin])) begin--;
  const block = lines.slice(begin + 1, start);
  for (let i = start + 1; i < lines.length; i++) {
    if (isBoundary(lines[i])) break;
    block.push(lines[i]);
  }
  let location = '';
  let assertion = '';
  for (let i = 0; i < block.length; i++) {
    const match = block[i].match(/^\s+([^\s:]+\.go):(\d+):\s*(.*)$/);
    if (!match) continue;
    location = `${match[1]}:${match[2]}`;
    const parts = [];
    if (match[3].trim()) parts.push(match[3].trim());
    for (let j = i + 1; j < block.length && parts.length < 4; j++) {
      const text = block[j].trim();
      if (!text || /^(?:===|---|panic:)/.test(text)) break;
      parts.push(text);
    }
    assertion = parts.join(' | ');
    break;
  }
  if (!assertion) {
    const panic = block.find((line) => /^\s*panic:/.test(line));
    if (panic) assertion = firstMeaningful([panic], 1);
  }
  return { assertion, location };
}

function parseGo(lines) {
  const totals = { passed: 0, failed: 0, skipped: 0 };
  let pkgPassed = 0;
  let pkgFailed = 0;
  const failures = [];
  const packagesWithFailures = [];
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const marker = line.match(/^\s*--- (PASS|FAIL|SKIP):\s+(.+?)\s+\([^)]*\)\s*$/);
    if (marker) {
      const status = marker[1];
      const name = marker[2].trim();
      if (status === 'PASS') totals.passed++;
      else if (status === 'SKIP') totals.skipped++;
      else {
        totals.failed++;
        const detail = collectGoFailure(lines, i);
        failures.push({ name, assertion: detail.assertion, location: detail.location });
      }
      continue;
    }
    const pkg = line.match(/^(ok|FAIL)\s+(\S+)(?:\s+(.*))?$/);
    if (pkg) {
      const [status, name, rest = ''] = [pkg[1], pkg[2], pkg[3] || ''];
      if (status === 'ok') pkgPassed++;
      else {
        pkgFailed++;
        packagesWithFailures.push({ name, rest, index: i });
      }
    }
  }
  for (const pkg of packagesWithFailures) {
    if (!/\[(?:build|setup) failed\]/.test(pkg.rest)) continue;
    let detail = { assertion: '', location: '' };
    for (let i = pkg.index - 1; i >= 0; i--) {
      const line = lines[i];
      if (/^(?:ok|FAIL)\s+\S+/.test(line) && i !== pkg.index) break;
      const match = line.match(/^\s*([^\s:]+\.go):(\d+)(?::\d+)?:\s*(.*)$/);
      if (match) {
        detail = { assertion: match[3].trim(), location: `${match[1]}:${match[2]}` };
        break;
      }
      const build = line.match(/^\s*(.+?):\s*(.+)$/);
      if (build && /error|cannot|undefined|failed/i.test(line)) {
        detail.assertion = line.trim();
      }
    }
    failures.push({ name: `build ${pkg.name}`, assertion: detail.assertion, location: detail.location });
  }
  if (pkgFailed > 0 && failures.length === 0) {
    for (const pkg of packagesWithFailures) {
      const detail = { assertion: firstMeaningful([pkg.rest], 1), location: '' };
      for (let i = pkg.index - 1; i >= 0; i--) {
        const line = lines[i];
        if (/^\s*panic:/.test(line)) {
          detail.assertion = line.trim();
          break;
        }
        const match = line.match(/^\s*([^\s:]+\.go):(\d+)(?::\d+)?:\s*(.*)$/);
        if (match) {
          detail.location = `${match[1]}:${match[2]}`;
          if (match[3].trim()) detail.assertion = match[3].trim();
          break;
        }
      }
      failures.push({ name: `package ${pkg.name}`, ...detail });
    }
  }
  const usePackages = !hasCounts(totals) && (pkgPassed > 0 || pkgFailed > 0);
  const packages = !usePackages && (pkgPassed > 0 || pkgFailed > 0) ? { passed: pkgPassed, failed: pkgFailed } : null;
  return {
    format: 'go',
    totals: usePackages ? { passed: pkgPassed, failed: pkgFailed, skipped: 0 } : (hasCounts(totals) ? totals : null),
    packages,
    failures,
  };
}

function parseVitest(lines) {
  const totals = { passed: 0, failed: 0, skipped: 0 };
  const files = { passed: 0, failed: 0, skipped: 0 };
  let hasTotals = false;
  let hasFiles = false;
  const failures = [];
  const seen = new Set();

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const tests = line.match(/^\s*Tests\s+(.+)$/);
    if (tests) {
      const counts = parseCounts(tests[1]);
      if (Object.keys(counts).length > 0) {
        totals.failed += counts.failed || 0;
        totals.passed += counts.passed || 0;
        totals.skipped += (counts.skipped || 0) + (counts.todo || 0) + (counts.pending || 0);
        hasTotals = true;
      }
      continue;
    }
    const fileSummary = line.match(/^\s*Test Files\s+(.+)$/);
    if (fileSummary) {
      const counts = parseCounts(fileSummary[1]);
      if (Object.keys(counts).length > 0) {
        files.failed += counts.failed || 0;
        files.passed += counts.passed || 0;
        files.skipped += counts.skipped || 0;
        hasFiles = true;
      }
      continue;
    }
    const fail = line.match(/^\s*FAIL\s+(.+?)\s*$/);
    if (!fail) continue;
    const name = fail[1].trim();
    if (!name || seen.has(name)) continue;
    seen.add(name);
    const block = [];
    for (let j = i + 1; j < lines.length; j++) {
      const next = lines[j];
      if (/^\s*FAIL\s+/.test(next) || /^\s*[⎯─]{4,}/.test(next) ||
        /^\s*(?:Test Files|Tests|Duration|Start at|Snapshots)\b/.test(next)) {
        break;
      }
      block.push(next);
    }
    let location = '';
    let assertion = '';
    for (const entry of block) {
      const text = entry.trim();
      if (!text) continue;
      if (!location) location = extractLocation(text);
      if (!assertion && /^(?:AssertionError|Error|TypeError|ReferenceError|RangeError|SyntaxError|Expected|Received|Unhandled|PromiseRejection|ViteError|.*expected\b)/i.test(text) &&
        !/^(?:at\s|❯\s)/.test(text)) {
        assertion = text;
      }
    }
    if (!location) location = extractLocation(name);
    if (!assertion) {
      const arrow = block.find((entry) => /^\s*(?:→|➜)/.test(entry));
      if (arrow) assertion = arrow.replace(/^\s*(?:→|➜)\s*/, '').trim();
    }
    failures.push({ name, assertion, location });
  }

  if (failures.length === 0) {
    let currentFile = '';
    for (const line of lines) {
      const fileLine = line.match(/^\s*[❯✓×]\s+(.+?\.(?:test|spec)\.[cm]?[jt]sx?)\s+\(/);
      if (fileLine) { currentFile = fileLine[1]; continue; }
      const row = line.match(/^\s*[×✗]\s+(.+?)\s*(?:\d+\s*ms)?\s*$/);
      if (!row) continue;
      const name = currentFile ? `${currentFile} > ${row[1].trim()}` : row[1].trim();
      if (seen.has(name)) continue;
      seen.add(name);
      failures.push({ name, assertion: '', location: '' });
    }
  }

  return {
    format: 'vitest',
    totals: hasTotals ? totals : null,
    files: hasFiles ? files : null,
    failures,
  };
}

function pytestDetailFor(lines, name, reason) {
  const [filePart, ...restParts] = name.split('::');
  const testName = restParts.join('::');
  const baseName = (testName.split('::').pop() || testName).replace(/\[.*$/, '');
  let assertion = reason || '';
  let location = '';
  let section = lines;

  if (baseName) {
    const escaped = escapeRegExp(baseName);
    const headerRe = new RegExp(`^_{3,}\\s+.*\\b${escaped}\\b.*\\s_{3,}\\s*$`);
    const start = lines.findIndex((line) => headerRe.test(line));
    if (start >= 0) {
      let end = lines.length;
      for (let i = start + 1; i < lines.length; i++) {
        if (/^_{3,}\s+.*\s_{3,}\s*$/.test(lines[i])) { end = i; break; }
      }
      section = lines.slice(start + 1, end);
    }
  }

  if (!location && filePart) {
    for (const candidate of [section, lines]) {
      for (const line of candidate) {
        const index = line.indexOf(`${filePart}:`);
        if (index < 0) continue;
        const match = line.slice(index + filePart.length + 1).match(/^(\d+)/);
        if (match) { location = `${filePart}:${match[1]}`; break; }
      }
      if (location) break;
    }
  }
  if (!assertion) {
    for (const candidate of [section, lines]) {
      for (const line of candidate) {
        const match = line.match(/^\s*E\s+(.+)$/);
        if (match) { assertion = match[1].trim(); break; }
      }
      if (assertion) break;
    }
  }
  if (!location) location = extractLocation(name);
  if (!assertion) {
    const plain = section.map((line) => line.trim()).find((line) => /^AssertionError\b|\bassert\b/.test(line));
    if (plain) assertion = plain;
  }
  return { assertion, location };
}

function parsePytest(lines) {
  let totals = null;
  for (const line of lines) {
    const match = line.match(/^(?:=+\s*)?(\d+ .+?)\s+in\s+[\d.]+s(?:\s*\([^)]*\))?\s*=*\s*$/);
    if (!match) continue;
    const counts = parseCounts(match[1]);
    if (Object.keys(counts).length === 0) continue;
    totals = {
      passed: counts.passed || 0,
      failed: counts.failed || 0,
      skipped: counts.skipped || 0,
      errors: counts.errors || counts.error || 0,
      xfailed: counts.xfailed || 0,
      xpassed: counts.xpassed || 0,
    };
  }
  const failures = [];
  const seen = new Set();
  for (const line of lines) {
    const match = line.match(/^(FAILED|ERROR)\s+(.+?)(?:\s+-\s+(.*))?$/);
    if (!match) continue;
    const name = match[2].trim();
    if (!name || (!name.includes('::') && !/\.py(?:\b|$)/.test(name))) continue;
    if (seen.has(name)) continue;
    seen.add(name);
    const detail = pytestDetailFor(lines, name, (match[3] || '').trim());
    failures.push(detail.location ? { name, ...detail } : { name, ...detail, location: '' });
  }
  return { format: 'pytest', totals, failures };
}

function playwrightFailureBlock(lines, start) {
  const block = [];
  for (let i = start + 1; i < lines.length; i++) {
    const line = lines[i];
    if (/^\s*\d+\)\s+/.test(line) || SUMMARY_LINE_RE.test(line)) {
      break;
    }
    block.push(line);
  }
  return block;
}

function parsePlaywright(lines) {
  const totals = { passed: 0, failed: 0, skipped: 0, flaky: 0, interrupted: 0, didNotRun: 0 };
  let hasTotals = false;
  const summary = {};
  const failures = [];
  const seen = new Set();

  for (let i = 0; i < lines.length; i++) {
    const summaryMatch = lines[i].match(SUMMARY_LINE_RE);
    if (summaryMatch) {
      const count = Number(summaryMatch[1]);
      const key = summaryMatch[2];
      if (count > 0 || Object.hasOwn(summary, key)) {
        summary[key] = count;
        hasTotals = true;
      }
    }
    const header = lines[i].match(/^\s*\d+\)\s+(.+?)\s*─{2,}\s*$/) ||
      lines[i].match(/^\s*\d+\)\s+(\[[^\]]+\]\s+›\s+.+?)\s*$/);
    if (!header) continue;
    const name = header[1].trim();
    if (!name || seen.has(name)) continue;
    seen.add(name);
    const block = playwrightFailureBlock(lines, i);
    let location = extractLocation(name);
    let assertion = '';
    const meaningful = block.map((line) => line.trim()).filter(Boolean);
    const errIndex = meaningful.findIndex((line) =>
      /^(?:Error:|AssertionError|TimeoutError|TypeError|expect\(|Test timeout|locator\.|page\.)/.test(line));
    if (errIndex >= 0) {
      const parts = [meaningful[errIndex]];
      for (let j = errIndex + 1; j < meaningful.length && parts.length < 4; j++) {
        if (/^(?:Expected|Received|Locator:|Timeout|Call log|expect\(|Error:)/.test(meaningful[j])) {
          parts.push(meaningful[j]);
        } else {
          break;
        }
      }
      assertion = parts.join(' | ');
    } else if (meaningful.length > 0) {
      assertion = firstMeaningful(meaningful, 1);
    }
    for (const line of meaningful) {
      const found = extractLocation(line);
      if (found && /\.(?:spec|test)\.[cm]?[jt]sx?/.test(found)) {
        location = found;
        break;
      }
    }
    failures.push({ name, assertion, location });
  }

  if (hasTotals) {
    totals.passed = summary.passed || 0;
    totals.failed = summary.failed || 0;
    totals.skipped = summary.skipped || 0;
    totals.flaky = summary.flaky || 0;
    totals.interrupted = summary.interrupted || 0;
    totals.didNotRun = summary['did not run'] || 0;
  }
  return { format: 'playwright', totals: hasTotals ? totals : null, failures };
}

// A long stream of runner output may mention "failed" many times before the
// actual process error or health probe. Keep the specific cause first.
const CAUSE_RE = /\b(?:ETIMEDOUT|ECONNREFUSED|ENOSPC|EACCES|unhealthy|(?:probe|exec)\s*[:=]\s*-?\d+)\b|##\[error\]/i;
const ERROR_RE = /(?:^|\b)(?:error|failed|failure|ERR_|ELIFECYCLE|Cannot find|not found|Exception|panic:|fatal:)/i;

function extractDiagnostics(lines, max = 6) {
  const causes = new Set();
  const priority = new Set();
  const fallback = [];
  for (const line of lines) {
    const text = line.trim();
    if (!text) continue;
    if (CAUSE_RE.test(text)) {
      causes.add(text);
      if (causes.size === max) break;
    } else if (ERROR_RE.test(text) && !/^[✓×]\s/.test(text) && !/^\d+\s+(?:passed|failed|skipped)\b/.test(text)) {
      if (priority.size < max) priority.add(text);
    } else if (!causes.size && !priority.size && !/^={3,}|^-{3,}/.test(text)) {
      if (fallback.length === max) fallback.shift();
      fallback.push(text);
    }
  }
  const chosen = causes.size || priority.size ? priority : fallback;
  for (const line of chosen) {
    if (causes.size >= max) break;
    causes.add(line);
  }
  return [...causes];
}

export function parseTestLog(text, requestedFormat = 'auto') {
  if (!VALID_FORMATS.has(requestedFormat)) {
    throw new Error(`Unsupported format: ${requestedFormat}`);
  }
  const lines = normalizeLines(text);
  // check.ps1 combines several test runners. Keep their counts in separate
  // units: a non-verbose Go package result is not a count of test cases.
  if (requestedFormat === 'auto' && /^==> go vet /m.test(text)) {
    const sections = stripAnsi(text).split(/^==> /m).filter(Boolean);
    const reports = sections.flatMap((section) => {
      const format = detectFormat(section);
      if (format === 'generic') return [];
      return [parseTestLog(section, format)];
    });
    return {
      format: 'check.ps1', reports, totals: null,
      failures: reports.flatMap((report) => report.failures),
      diagnostics: extractDiagnostics(lines),
    };
  }
  const format = requestedFormat === 'auto' ? detectFormat(text) : requestedFormat;
  let parsed;
  if (format === 'go') parsed = parseGo(lines);
  else if (format === 'vitest') parsed = parseVitest(lines);
  else if (format === 'pytest') parsed = parsePytest(lines);
  else if (format === 'playwright') parsed = parsePlaywright(lines);
  else parsed = { format: 'generic', totals: null, failures: [] };
  parsed.diagnostics = extractDiagnostics(lines);
  return parsed;
}

const SECRET_PATTERNS = [
  [/"(password|secret|token|csrf_token|access_token|refresh_token|cookie|authorization|api_key|answer_payload)"\s*:\s*"(?:\\.|[^"\\])*"/gi, '"$1":"[REDACTED]"'],
  [/\bsim_(?:node|enroll|pat|session|csrf)_[\w.-]+/gi, '[REDACTED]'],
  [/\b((?:set-)?cookie|(?:proxy-)?authorization|x-csrf-token)\s*:\s*[^\r\n]+/gi, '$1: [REDACTED]'],
  [/\b(Bearer)\s+[A-Za-z0-9._~+/=-]+/gi, '$1 [REDACTED]'],
  [/\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*/g, '[REDACTED_JWT]'],
  [/\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{16,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{10,})\b/g, '[REDACTED]'],
  [/\b(postgres(?:ql)?|mysql|mariadb|mongodb(?:\+srv)?|redis|amqps?|https?):\/\/([^/\s@]+)@/gi, '$1://[REDACTED]@'],
  [/([?&][A-Za-z0-9_.~%-]+)=([^&\s"'<>#]+)/g, '$1=[REDACTED]'],
  [/\b(api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|token|secret|password|passwd|pwd|client[_-]?secret|session[_-]?id|sessionid|csrf[_-]?token|private[_-]?key)\b(\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s"',;}\]]+)/gi, '$1$2[REDACTED]'],
  [/\b([A-Z0-9_]*(?:SECRET|TOKEN|PASSWORD|PASSWD|API_KEY|PRIVATE_KEY|COOKIE|AUTH)[A-Z0-9_]*)=([^\s"'<>]+)/g, '$1=[REDACTED]'],
];

export function redactText(input) {
  let text = stripAnsi(String(input)).replace(/\r\n?/g, '\n');
  for (const [pattern, replacement] of SECRET_PATTERNS) {
    text = text.replace(pattern, replacement);
  }
  return text;
}

function formatTotals(totals) {
  const parts = [
    `${totals.passed} passed`,
    `${totals.failed} failed`,
    `${totals.skipped} skipped`,
  ];
  if (totals.errors) parts.push(`${totals.errors} errors`);
  if (totals.xfailed) parts.push(`${totals.xfailed} xfailed`);
  if (totals.xpassed) parts.push(`${totals.xpassed} xpassed`);
  if (totals.flaky) parts.push(`${totals.flaky} flaky`);
  if (totals.interrupted) parts.push(`${totals.interrupted} interrupted`);
  if (totals.didNotRun) parts.push(`${totals.didNotRun} did not run`);
  return parts.join(', ');
}

function utf8Length(text) {
  return Buffer.byteLength(text, 'utf8');
}

function truncateUtf8(text, maxBytes) {
  if (utf8Length(text) <= maxBytes) return text;
  if (maxBytes <= 0) return '';
  let result = '';
  let used = 0;
  for (const char of text) {
    const bytes = utf8Length(char);
    if (used + bytes > maxBytes) break;
    result += char;
    used += bytes;
  }
  return result;
}

export function summarizeLog(text, options = {}) {
  const {
    format = 'auto',
    logPath = '<log>',
    exitCode = null,
    maxFailures = 10,
    maxBytes = 12000,
    allowLogTail = true,
  } = options;
  const byteBudget = Math.max(256, Number(maxBytes) || 12000);
  const maxFailureCount = Math.max(1, Number(maxFailures) || 10);
  const parsed = parseTestLog(text, format);
  const result = exitCode !== null && exitCode !== undefined && Number.isInteger(Number(exitCode))
    ? (Number(exitCode) === 0 && parsed.failures.length === 0 ? 'passed' : 'failed')
    : (parsed.failures.length > 0 || (parsed.totals && parsed.totals.failed > 0)
      ? 'failed'
      : (parsed.reports ? (/^==> All checks passed\./m.test(text) ? 'passed' : 'unknown')
        : parsed.totals && (parsed.totals.passed > 0 || parsed.totals.failed === 0) ? 'passed' : 'unknown'));

  const lines = [];
  lines.push(`Summary: ${logPath}`);
  lines.push(`Format: ${parsed.format}`);
  if (exitCode !== null && exitCode !== undefined) lines.push(`Exit code: ${exitCode}`);
  lines.push(`Result: ${result.toUpperCase()}`);
  if (parsed.reports?.length) {
    for (const report of parsed.reports) {
      if (report.totals) lines.push(`${report.format}: ${formatTotals(report.totals)}`);
      if (report.packages) lines.push(`Packages: ${report.packages.passed} passed, ${report.packages.failed} failed`);
    }
  } else if (parsed.totals) {
    lines.push(`Totals: ${formatTotals(parsed.totals)}`);
  } else {
    lines.push('Totals: not found in log');
  }
  if (parsed.files) {
    lines.push(`Test files: ${parsed.files.passed} passed, ${parsed.files.failed} failed, ${parsed.files.skipped} skipped`);
  }
  if (parsed.packages) {
    lines.push(`Packages: ${parsed.packages.passed} passed, ${parsed.packages.failed} failed`);
  }

  if (parsed.failures.length > 0) {
    for (const diagnostic of parsed.diagnostics) {
      if (CAUSE_RE.test(diagnostic)) lines.push(`Cause: ${diagnostic}`);
    }
    lines.push(`Failures: ${parsed.failures.length}`);
    const shown = parsed.failures.slice(0, maxFailureCount);
    shown.forEach((failure, index) => {
      lines.push(`  ${index + 1}. ${failure.name}`);
      if (failure.assertion) lines.push(`     assertion: ${failure.assertion}`);
      if (failure.location) lines.push(`     at: ${failure.location}`);
    });
    if (parsed.failures.length > shown.length) {
      lines.push(`  ... ${parsed.failures.length - shown.length} more failure(s) omitted`);
    }
  } else if (result === 'failed') {
    const diagnostics = allowLogTail ? parsed.diagnostics : parsed.diagnostics.filter(line => CAUSE_RE.test(line) || ERROR_RE.test(line));
    if (diagnostics.length > 0) {
      lines.push('Diagnostics:');
      for (const diagnostic of diagnostics.slice(0, 5)) lines.push(`  ${diagnostic}`);
    }
  }

  const rendered = lines.map((line) => clipLine(redactText(line), 300));
  const footer = clipLine(`Full log: ${redactText(logPath)}`, 1024).trim();
  const footerBytes = utf8Length(footer);
  let contentBudget = byteBudget - footerBytes - (rendered.length > 0 ? 1 : 0);
  if (contentBudget < 0) {
    return truncateUtf8(footer, byteBudget);
  }
  const kept = [];
  for (const line of rendered) {
    const cost = utf8Length(line) + (kept.length > 0 ? 1 : 0);
    if (cost > contentBudget) {
      const marker = '... output truncated (see full log)';
      const markerCost = utf8Length(marker) + (kept.length > 0 ? 1 : 0);
      if (markerCost <= contentBudget) kept.push(marker);
      break;
    }
    kept.push(line);
    contentBudget -= cost;
  }
  return `${kept.join('\n')}${kept.length > 0 ? '\n' : ''}${footer}`;
}

function usage() {
  return [
    'Usage: node scripts/summarize-test-logs.mjs [options] <log> [<log>...]',
    '',
    'Summarizes Go, Vitest, pytest and Playwright logs with bounded, redacted output.',
    '',
    'Options:',
    '  --format <auto|go|vitest|pytest|playwright|generic>  Log format (default: auto)',
    '  --exit-code <n>       Exit status of the command that produced the log',
    '  --max-failures <n>    Maximum failures to list per log (default: 10)',
    '  --max-bytes <n>       Maximum output bytes per log (default: 12000)',
    '  --sanitize-log        Rewrite each log with detected secrets redacted',
    '  -h, --help            Show this help',
  ].join('\n');
}

function parseArgs(argv) {
  const options = { format: 'auto', maxFailures: 10, maxBytes: 12000, exitCode: null, logs: [], help: false, sanitizeLog: false };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    const readValue = (name) => {
      if (arg.includes('=')) return arg.slice(arg.indexOf('=') + 1);
      if (i + 1 >= argv.length) throw new Error(`Missing value for ${name}`);
      return argv[++i];
    };
    if (arg === '-h' || arg === '--help') options.help = true;
    else if (arg === '--sanitize-log') options.sanitizeLog = true;
    else if (arg === '--format' || arg.startsWith('--format=')) {
      const value = readValue('--format');
      if (!VALID_FORMATS.has(value)) throw new Error(`Unsupported format: ${value}`);
      options.format = value;
    } else if (arg === '--exit-code' || arg.startsWith('--exit-code=')) {
      const value = Number(readValue('--exit-code'));
      if (!Number.isInteger(value)) throw new Error('--exit-code must be an integer');
      options.exitCode = value;
    } else if (arg === '--max-failures' || arg.startsWith('--max-failures=')) {
      const value = Number(readValue('--max-failures'));
      if (!Number.isInteger(value) || value < 1) throw new Error('--max-failures must be a positive integer');
      options.maxFailures = value;
    } else if (arg === '--max-bytes' || arg.startsWith('--max-bytes=')) {
      const value = Number(readValue('--max-bytes'));
      if (!Number.isInteger(value) || value < 256) throw new Error('--max-bytes must be an integer >= 256');
      options.maxBytes = value;
    } else if (arg.startsWith('-')) {
      throw new Error(`Unknown option: ${arg}`);
    } else {
      options.logs.push(arg);
    }
  }
  return options;
}

export function main(argv) {
  let options;
  try {
    options = parseArgs(argv);
  } catch (error) {
    console.error(`summarize-test-logs: ${error.message}`);
    console.error(usage());
    return 2;
  }
  if (options.help) {
    console.log(usage());
    return 0;
  }
  if (options.logs.length === 0) {
    console.error('summarize-test-logs: at least one log path is required');
    console.error(usage());
    return 2;
  }
  let status = 0;
  options.logs.forEach((logPath, index) => {
    let text;
    try {
      text = readFileSync(logPath, 'utf8');
    } catch (error) {
      console.error(`summarize-test-logs: cannot read ${logPath}: ${error.message}`);
      status = 2;
      return;
    }
    if (index > 0) console.log('');
    console.log(summarizeLog(text, {
      format: options.format,
      logPath,
      exitCode: options.exitCode,
      maxFailures: options.maxFailures,
      maxBytes: options.maxBytes,
    }));
    if (options.sanitizeLog) {
      try {
        writeFileSync(logPath, redactText(text), 'utf8');
      } catch (error) {
        console.error(`summarize-test-logs: cannot sanitize ${logPath}: ${error.message}`);
        status = 2;
      }
    }
  });
  return status;
}

const isMain = process.argv[1] && pathToFileURL(path.resolve(process.argv[1])).href === import.meta.url;
if (isMain) {
  process.exitCode = main(process.argv.slice(2));
}
