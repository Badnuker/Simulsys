import type { TranslationKey } from '../i18n';
import type { PluginListItem, PluginManifestPayload, ProblemSummary } from '../types/api';
import { isCodingPlugin } from './codingAuthoring';
import { newScoreItem } from './rubric';
import type { SubjectiveDraft } from './subjectiveAuthoring';

export type PluginTone = 'ok' | 'accent' | 'warn' | 'purple';
export type PluginIconKind = 'objective' | 'coding' | 'subjective' | 'extension';

export interface PluginPresentation {
  pluginId: string;
  label: string;
  description: string;
  tone: PluginTone;
  badgeClass: string;
  iconKind: PluginIconKind;
  isThirdParty: boolean;
}

export interface QuickCreatePluginCard extends PluginPresentation {
  key: string;
  version: string;
  createConfig?: () => Record<string, unknown>;
}

export interface PluginFilterTab {
  pluginId: string;
  label: string;
  tone: PluginTone;
  iconKind: PluginIconKind;
  count: number;
}

type TranslateFn = (key: TranslationKey, vars?: Record<string, string | number>) => string;

export function isObjectivePlugin(pluginId: string | undefined): boolean {
  return pluginId === 'builtin.objective';
}

export function isSubjectivePlugin(pluginId: string | undefined): boolean {
  return pluginId === 'builtin.subjective';
}

function pluginSortRank(pluginId: string): number {
  if (isObjectivePlugin(pluginId)) return 0;
  if (isCodingPlugin(pluginId)) return 1;
  if (isSubjectivePlugin(pluginId)) return 2;
  return 10;
}

export function resolvePluginPresentation(
  pluginId: string,
  manifest: PluginManifestPayload | undefined,
  t: TranslateFn,
): PluginPresentation {
  if (isObjectivePlugin(pluginId)) {
    return {
      pluginId,
      label: t('authoring.typeObjective'),
      description: t('authoring.typeObjectiveDesc'),
      tone: 'ok',
      badgeClass: 'badge badge-ok',
      iconKind: 'objective',
      isThirdParty: false,
    };
  }
  if (isCodingPlugin(pluginId)) {
    return {
      pluginId,
      label: t('authoring.typeOiCoding'),
      description: t('authoring.typeOiCodingDesc'),
      tone: 'accent',
      badgeClass: 'badge badge-accent',
      iconKind: 'coding',
      isThirdParty: false,
    };
  }
  if (isSubjectivePlugin(pluginId)) {
    return {
      pluginId,
      label: t('authoring.typeSubjective'),
      description: t('authoring.typeSubjectiveDesc'),
      tone: 'warn',
      badgeClass: 'badge badge-warn',
      iconKind: 'subjective',
      isThirdParty: false,
    };
  }

  const displayName = manifest?.display_name?.trim();
  const description = manifest?.description?.trim();
  return {
    pluginId,
    label: displayName || pluginId || t('authoring.typeBadgeOther'),
    description: description || t('authoring.typeOtherPluginDesc'),
    tone: 'purple',
    badgeClass: 'badge badge-purple',
    iconKind: 'extension',
    isThirdParty: true,
  };
}

function labReport(defaults: SubjectiveDraft | undefined, t: TranslateFn): SubjectiveDraft {
  const rubric = [
    newScoreItem(3, t('authoring.labMethod')),
    newScoreItem(4, t('authoring.labResults')),
    newScoreItem(3, t('authoring.labConclusion')),
  ];
  return {
    ...defaults,
    answer_template_md: rubric.map(item => `## ${item.label}`).join('\n\n') + '\n\n',
    manual_grading: { ...defaults?.manual_grading, mode: 'analytic', rubric },
  };
}

export function buildQuickCreateCards(
  plugins: readonly PluginListItem[],
  t: TranslateFn,
): QuickCreatePluginCard[] {
  const byId = new Map<string, PluginListItem>();
  for (const pl of plugins) {
    if (!pl.enabled) continue;
    const existing = byId.get(pl.plugin_id);
    if (!existing || pl.major_version > existing.major_version) {
      byId.set(pl.plugin_id, pl);
    }
  }

  const cards: QuickCreatePluginCard[] = [];
  for (const pl of byId.values()) {
    const card = {
      ...resolvePluginPresentation(pl.plugin_id, pl.manifest, t),
      key: pl.plugin_id,
      version: pl.version,
    };
    if (!isSubjectivePlugin(pl.plugin_id)) {
      cards.push(card);
      continue;
    }
    const defaults = pl.manifest.default_template;
    cards.push(
      { ...card, label: t('authoring.blankSubjective') },
      {
        ...card, key: `${card.key}-handwritten`,
        label: t('authoring.handwritten'), description: t('authoring.handwrittenDesc'),
        createConfig: () => ({ ...defaults, answer_mode: 'mixed', mixed_requirement: 'either' }),
      },
      {
        ...card, key: `${card.key}-report`,
        label: t('authoring.labReport'), description: t('authoring.labReportDesc'),
        createConfig: () => labReport(defaults, t),
      },
      {
        ...card, key: `${card.key}-file`,
        label: t('authoring.fileSubmission'), description: t('authoring.fileSubmissionDesc'),
        createConfig: () => ({ ...defaults, answer_mode: 'file' }),
      },
    );
  }

  cards.sort((a, b) => {
    if (a.pluginId === b.pluginId) return 0;
    const rankDiff = pluginSortRank(a.pluginId) - pluginSortRank(b.pluginId);
    if (rankDiff !== 0) return rankDiff;
    return a.label.localeCompare(b.label);
  });

  return cards;
}

export function buildPluginFilterTabs(
  plugins: readonly PluginListItem[],
  problems: readonly Pick<ProblemSummary, 'plugin_id'>[],
  t: TranslateFn,
): PluginFilterTab[] {
  const manifestById = new Map<string, PluginManifestPayload>();
  const allIds = new Set<string>();
  const counts = new Map<string, number>();

  for (const pl of plugins) {
    if (!pl.enabled) continue;
    allIds.add(pl.plugin_id);
    if (!manifestById.has(pl.plugin_id)) {
      manifestById.set(pl.plugin_id, pl.manifest);
    }
  }
  for (const p of problems) {
    if (!p.plugin_id) continue;
    allIds.add(p.plugin_id);
    counts.set(p.plugin_id, (counts.get(p.plugin_id) ?? 0) + 1);
  }

  const tabs: PluginFilterTab[] = Array.from(allIds).map((pluginId) => {
    const pres = resolvePluginPresentation(pluginId, manifestById.get(pluginId), t);
    return {
      pluginId,
      label: pres.label,
      tone: pres.tone,
      iconKind: pres.iconKind,
      count: counts.get(pluginId) ?? 0,
    };
  });

  tabs.sort((a, b) => {
    const rankDiff = pluginSortRank(a.pluginId) - pluginSortRank(b.pluginId);
    if (rankDiff !== 0) return rankDiff;
    return a.label.localeCompare(b.label);
  });

  return tabs;
}
