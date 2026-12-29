import type { PluginUIDescriptor } from '../types/api';
import { isCodingPlugin } from './codingAuthoring';
import { isObjectivePublicConfig } from './objectiveProgress';
import { isObjectivePlugin, isSubjectivePlugin } from './pluginPresentation';
import { markdownBlankIds } from './safeMarkdown';

type AnswerIssue = 'missingConfig' | 'missingKind' | 'invalidOptions' | 'invalidBlanks';

export function objectiveIssue(config: Record<string, unknown> | undefined, statement: string): AnswerIssue | null {
  if (!isObjectivePublicConfig(config)) return 'missingKind';
  switch (config.kind) {
    case 'true_false':
      return null;
    case 'single_choice':
    case 'multi_choice': {
      if (!Array.isArray(config.options) || config.options.length < 2) return 'invalidOptions';
      const ids = new Set<string>();
      for (const option of config.options) {
        const id = typeof option?.option_id === 'string' ? option.option_id.trim() : '';
        if (!id || ids.has(id) || typeof option.content_md !== 'string' || !option.content_md.trim()) {
          return 'invalidOptions';
        }
        ids.add(id);
      }
      return null;
    }
    case 'fill_blank': {
      if (!Array.isArray(config.blanks) || !config.blanks.length) return 'invalidBlanks';
      const ids = new Set<string>();
      for (const blank of config.blanks) {
        const id = typeof blank?.blank_id === 'string' ? blank.blank_id.trim() : '';
        if (!id || ids.has(id)) return 'invalidBlanks';
        ids.add(id);
      }
      // Older revisions can have standalone inputs, but every real slot must be answerable.
      for (const id of markdownBlankIds(statement)) {
        if (!ids.has(id)) return 'invalidBlanks';
      }
      return null;
    }
  }
}

// A missing statement is a broken projection. An empty string is valid for older revisions.
export function answerReadinessIssue(
  pluginId: string,
  descriptor: PluginUIDescriptor | null | undefined,
  config: Record<string, unknown> | undefined,
  statementMd: string | undefined,
): AnswerIssue | null {
  if (!descriptor || descriptor.plugin_id !== pluginId || typeof statementMd !== 'string') return 'missingConfig';
  const input = descriptor.ui_schema?.answer_input;
  if (isSubjectivePlugin(pluginId)) {
    return input?.widget === 'markdown_editor' && (config?.answer_mode === 'online' || config?.answer_mode === 'mixed' || config?.answer_mode === 'file')
      ? null : 'missingConfig';
  }
  if (isCodingPlugin(pluginId)) {
    return input?.widget === 'code_editor' && Array.isArray(config?.allowed_languages) &&
      config.allowed_languages.some((lang) => typeof lang === 'string' && lang.trim()) ? null : 'missingConfig';
  }
  // A third-party slot may still fall back to its declared answer schema.
  if (!isObjectivePlugin(pluginId)) return null;
  if (input?.widget !== 'form' || (input.layout !== 'objective_item' && input.layout !== 'item_cards')) {
    return 'missingConfig';
  }
  return objectiveIssue(config, statementMd);
}

export function isAnswerReady(
  pluginId: string,
  descriptor: PluginUIDescriptor | null | undefined,
  config: Record<string, unknown> | undefined,
  statementMd: string | undefined,
): boolean {
  return answerReadinessIssue(pluginId, descriptor, config, statementMd) === null;
}
