export interface CaseRunLike {
  case_id: string;
  verdict: string;
  note?: string;
  metrics?: Record<string, unknown>;
}

export interface StageLike {
  stage_id: string;
  kind?: string;
  verdict?: string;
  case_runs?: CaseRunLike[];
}

export interface ArtifactLike {
  artifact_id?: string;
  name: string;
  sha256: string;
  size_bytes: number;
  media_type?: string;
  label?: string;
}

export interface GradeReportLike {
  verdict?: string | null;
  normalized_score?: number | null;
  stages?: StageLike[];
  artifacts?: ArtifactLike[];
}

export interface ReportPayloadLike {
  evaluation_id?: string;
  submission_id?: string;
  status?: string;
  verdict?: string | null;
  report?: GradeReportLike | null;
}

export type FirstExitedSide = 'user' | 'interactor' | 'simultaneous' | 'unknown';

export interface InteractiveCaseSummary {
  stageId: string;
  caseId: string;
  verdict: string;
  exitOrder: number | null;
  exitCode: number | null;
  signal: number | null;
  interactorExitOrder: number | null;
  interactorExitCode: number | null;
  interactorSignal: number | null;
  cpuTimeMs: number | null;
  clockTimeMs: number | null;
  memoryPeakKb: number | null;
  firstExited: FirstExitedSide;
}

export type TimelineSectionKind =
  | 'meta'
  | 'user'
  | 'interactor'
  | 'stderr'
  | 'tout'
  | 'truncated';

export interface TimelineSection {
  kind: TimelineSectionKind;
  lines: string[];
}

const INTERACTIVE_LOG_PATTERN = /^interactive-.*\.log$/i;

function readNum(metrics: Record<string, unknown> | undefined, key: string): number | null {
  if (!metrics) return null;
  const val = metrics[key];
  return typeof val === 'number' && Number.isFinite(val) ? val : null;
}

function determineFirstExited(
  userOrder: number | null,
  interactorOrder: number | null,
): FirstExitedSide {
  if (userOrder === null || interactorOrder === null) return 'unknown';
  if (userOrder <= 0 && interactorOrder <= 0) return 'unknown';
  if (userOrder > 0 && (interactorOrder <= 0 || userOrder < interactorOrder)) return 'user';
  if (interactorOrder > 0 && (userOrder <= 0 || interactorOrder < userOrder)) return 'interactor';
  return 'simultaneous';
}

/** Extracts case runs across all stages with normalized dual-process interactive metrics. */
export function extractCaseSummaries(report: GradeReportLike | null | undefined): InteractiveCaseSummary[] {
  if (!report?.stages) return [];
  const rows: InteractiveCaseSummary[] = [];
  for (const stage of report.stages) {
    for (const cr of stage.case_runs ?? []) {
      const exitOrder = readNum(cr.metrics, 'exit_order');
      const interactorExitOrder = readNum(cr.metrics, 'interactor_exit_order');
      rows.push({
        stageId: stage.stage_id,
        caseId: cr.case_id,
        verdict: cr.verdict,
        exitOrder,
        exitCode: readNum(cr.metrics, 'exit_code'),
        signal: readNum(cr.metrics, 'signal'),
        interactorExitOrder,
        interactorExitCode: readNum(cr.metrics, 'interactor_exit_code'),
        interactorSignal: readNum(cr.metrics, 'interactor_signal'),
        cpuTimeMs: readNum(cr.metrics, 'cpu_time_ms'),
        clockTimeMs: readNum(cr.metrics, 'clock_time_ms'),
        memoryPeakKb: readNum(cr.metrics, 'memory_peak_kb'),
        firstExited: determineFirstExited(exitOrder, interactorExitOrder),
      });
    }
  }
  return rows;
}

/** Filters redacted GradeReport artifacts to `interactive-*.log` files. */
export function findInteractiveLogArtifacts(
  report: GradeReportLike | null | undefined,
): ArtifactLike[] {
  if (!report?.artifacts) return [];
  return report.artifacts.filter((art) => INTERACTIVE_LOG_PATTERN.test(art.name));
}

/** Returns true when the evaluation contains interactive logs or dual-process exit_order metrics. */
export function hasInteractiveData(report: GradeReportLike | null | undefined): boolean {
  if (findInteractiveLogArtifacts(report).length > 0) return true;
  return extractCaseSummaries(report).some(
    (row) => row.exitOrder !== null || row.interactorExitOrder !== null,
  );
}

/**
 * Parses `plugins/oi_coding` bounded interactive log text into structured timeline sections.
 */
export function parseInteractiveLog(rawText: string): TimelineSection[] {
  const sections: TimelineSection[] = [];
  const lines = rawText.replace(/\r\n/g, '\n').split('\n');

  let currentKind: TimelineSectionKind | null = null;
  let currentLines: string[] = [];

  const flush = () => {
    if (currentKind && currentLines.length > 0) {
      sections.push({ kind: currentKind, lines: currentLines });
    }
    currentKind = null;
    currentLines = [];
  };

  for (const line of lines) {
    const trimmed = line.trim();
    if (!trimmed) {
      continue;
    }
    if (trimmed === '--- interactor stderr ---') {
      flush();
      currentKind = 'stderr';
      continue;
    }
    if (trimmed === '--- interactor tout ---') {
      flush();
      currentKind = 'tout';
      continue;
    }
    if (trimmed === '... [truncated]') {
      flush();
      sections.push({ kind: 'truncated', lines: [trimmed] });
      continue;
    }

    if (currentKind === 'stderr' || currentKind === 'tout') {
      currentLines.push(line);
      continue;
    }

    if (trimmed.startsWith('user:')) {
      flush();
      sections.push({ kind: 'user', lines: [trimmed] });
      continue;
    }
    if (trimmed.startsWith('interactor:')) {
      flush();
      sections.push({ kind: 'interactor', lines: [trimmed] });
      continue;
    }

    if (currentKind !== 'meta') {
      flush();
      currentKind = 'meta';
    }
    currentLines.push(trimmed);
  }

  flush();
  return sections;
}
