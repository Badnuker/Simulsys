import type { CaseReorderCheckpoint } from './authoringRecovery';
import { orderedCases, readCodingConfig, type DirectCaseData } from './codingAuthoring';

export function undoCaseReorder(
  checkpoint: CaseReorderCheckpoint,
  current: Record<string, unknown>,
  directData: DirectCaseData,
  baseline: DirectCaseData,
) {
  const nextData = { ...checkpoint.directData };
  const nextBaseline = { ...checkpoint.baseline };
  const cases = orderedCases(readCodingConfig(current));
  const edits = new Map<number, (typeof cases)[number]>();
  checkpoint.origins.forEach((origin, i) => {
    const row = cases[i];
    if (!origin || !row) return;
    edits.set(origin, row);
    const path = `cases/${origin}.in`;
    if (directData[row.input]) nextData[path] = directData[row.input];
    else delete nextData[path];
    if (baseline[row.input]) nextBaseline[path] = baseline[row.input];
    else delete nextBaseline[path];
  });

  const restoreRows = (rows: unknown[]) => rows.map((value) => {
    const row = value as Record<string, unknown>;
    const changed = edits.get(Number(row.id));
    return changed ? { ...row, points: changed.points ?? row.points, visibility: changed.visibility } : row;
  });
  const config = { ...current };
  delete config.subtasks;
  delete config.cases;
  if (Array.isArray(checkpoint.config.cases)) config.cases = restoreRows(checkpoint.config.cases);
  if (Array.isArray(checkpoint.config.subtasks)) {
    const currentGroups = Array.isArray(current.subtasks) ? current.subtasks : [];
    config.subtasks = checkpoint.config.subtasks.map((group) => {
      const existing = currentGroups.find((candidate) => candidate?.id === group.id);
      return { ...group, ...existing, cases: restoreRows(group.cases) };
    });
  }
  return { config, directData: nextData, baseline: nextBaseline };
}
