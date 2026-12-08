import { describe, expect, it } from 'vitest';
import {
  extractCaseSummaries,
  findInteractiveLogArtifacts,
  hasInteractiveData,
  parseInteractiveLog,
  type GradeReportLike,
} from './interactiveLog';

describe('oi-coding interactive report helpers', () => {
  it('treats standard coding reports without exit_order or interactive logs as non-interactive', () => {
    const standardReport: GradeReportLike = {
      verdict: 'Accepted',
      stages: [
        {
          stage_id: 'run',
          case_runs: [
            {
              case_id: 'case_1',
              verdict: 'Accepted',
              metrics: { cpu_time_ms: 14, clock_time_ms: 21, memory_peak_kb: 4096, exit_code: 0, signal: 0 },
            },
          ],
        },
      ],
      artifacts: [
        { name: 'compile.log', sha256: 'a'.repeat(64), size_bytes: 120 },
      ],
    };

    expect(hasInteractiveData(standardReport)).toBe(false);
    expect(findInteractiveLogArtifacts(standardReport)).toEqual([]);
    const rows = extractCaseSummaries(standardReport);
    expect(rows).toHaveLength(1);
    expect(rows[0].firstExited).toBe('unknown');
  });

  it('extracts dual-process exit_order, signals, durations, and interactive-*.log artifacts', () => {
    const interactiveReport: GradeReportLike = {
      verdict: 'Accepted',
      stages: [
        {
          stage_id: 'interactive_batch',
          case_runs: [
            {
              case_id: 'case_01',
              verdict: 'Accepted',
              metrics: {
                cpu_time_ms: 35,
                clock_time_ms: 52,
                memory_peak_kb: 8192,
                exit_code: 0,
                signal: 0,
                exit_order: 1,
                interactor_exit_order: 2,
                interactor_exit_code: 0,
                interactor_signal: 0,
              },
            },
            {
              case_id: 'case_02',
              verdict: 'WrongAnswer',
              metrics: {
                cpu_time_ms: 12,
                clock_time_ms: 40,
                memory_peak_kb: 4096,
                exit_code: 0,
                signal: 13,
                exit_order: 2,
                interactor_exit_order: 1,
                interactor_exit_code: 1,
                interactor_signal: 0,
              },
            },
          ],
        },
      ],
      artifacts: [
        { artifact_id: 'art-1', name: 'interactive-case_01.log', sha256: '1'.repeat(64), size_bytes: 512 },
        { artifact_id: 'art-2', name: 'other.txt', sha256: '2'.repeat(64), size_bytes: 10 },
      ],
    };

    expect(hasInteractiveData(interactiveReport)).toBe(true);
    expect(findInteractiveLogArtifacts(interactiveReport)).toHaveLength(1);
    const rows = extractCaseSummaries(interactiveReport);
    expect(rows[0].firstExited).toBe('user');
    expect(rows[1].firstExited).toBe('interactor');
    expect(rows[1].signal).toBe(13);
  });

  it('parses buildBoundedInteractiveLog output into structured timeline sections', () => {
    const sample = [
      'case_id: case_01',
      'verdict: Accepted',
      'score: 1.0000',
      'user: status=OK exit_code=0 signal=0 exit_order=1 cpu_ms=20 mem_kb=4096',
      'interactor: status=OK exit_code=0 signal=0 exit_order=2',
      '',
      '--- interactor stderr ---',
      'ok guessed 42 in 6 queries',
      '',
      '--- interactor tout ---',
      'Q 50 -> <',
      'Q 25 -> >',
      'A 42 -> OK',
      '... [truncated]',
    ].join('\n');

    const sections = parseInteractiveLog(sample);
    expect(sections.map((s) => s.kind)).toEqual([
      'meta',
      'user',
      'interactor',
      'stderr',
      'tout',
      'truncated',
    ]);
    expect(sections[0].lines).toEqual(['case_id: case_01', 'verdict: Accepted', 'score: 1.0000']);
    expect(sections[3].lines).toEqual(['ok guessed 42 in 6 queries']);
    expect(sections[4].lines).toEqual(['Q 50 -> <', 'Q 25 -> >', 'A 42 -> OK']);
  });
});
