import type { TranslationKey } from '../i18n';
import type { PluginListItem, PluginManifestPayload, ProblemSummary } from '../types/api';
import { isCodingPlugin } from './codingAuthoring';

export type PluginTone = 'ok' | 'accent' | 'warn' | 'purple';
export type PluginIconKind = 'objective' | 'coding' | 'short_answer' | 'extension';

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
  version: string;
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

export function isShortAnswerPlugin(pluginId: string | undefined): boolean {
  return pluginId === 'builtin.short_answer';
}

function pluginSortRank(pluginId: string): number {
  if (isObjectivePlugin(pluginId)) return 0;
  if (isCodingPlugin(pluginId)) return 1;
  if (isShortAnswerPlugin(pluginId)) return 2;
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
  if (isShortAnswerPlugin(pluginId)) {
    return {
      pluginId,
      label: t('authoring.typeShortAnswer'),
      description: t('authoring.typeShortAnswerDesc'),
      tone: 'warn',
      badgeClass: 'badge badge-warn',
      iconKind: 'short_answer',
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

  const cards: QuickCreatePluginCard[] = Array.from(byId.values()).map((pl) => {
    const pres = resolvePluginPresentation(pl.plugin_id, pl.manifest, t);
    return {
      ...pres,
      version: pl.version,
    };
  });

  cards.sort((a, b) => {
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
