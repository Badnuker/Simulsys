import { useEffect, useState } from 'react';
import { apiClient } from '../api/client';
import type { SubjectivePublicConfig } from '../types/api';

export interface AttachmentLimits {
  count: number;
  file_bytes: number;
  total_bytes: number;
}

const MB = 1024 * 1024;
export const extensionPattern = /^\.[a-z0-9][a-z0-9_+-]*(\.[a-z0-9][a-z0-9_+-]*)*$/i;
export const requirementLabels = {
  either: 'answerFiles.either',
  online: 'answerFiles.requireOnline',
  file: 'answerFiles.requireFile',
  both: 'answerFiles.requireBoth',
} as const;

type Config = Partial<SubjectivePublicConfig>;

export function allowsFiles(config: Config) {
  return config.answer_mode === 'file' || config.answer_mode === 'mixed';
}

export function requirementIssue(config: Config, online: boolean, files: boolean) {
  if (config.answer_mode === 'file') return files ? null : 'answerFiles.missing';
  if (config.answer_mode !== 'mixed') return null;
  if (!files && !online) return 'answerFiles.empty';
  if (!files && (config.mixed_requirement === 'file' || config.mixed_requirement === 'both')) return 'answerFiles.missing';
  if (!online && (config.mixed_requirement === 'online' || config.mixed_requirement === 'both')) return 'answerFiles.missingOnline';
  return null;
}

export function effectiveLimits(config: Config, platform: AttachmentLimits): AttachmentLimits {
  const total = Math.min(platform.total_bytes, (config.max_total_mb ?? Infinity) * MB);
  return {
    count: Math.min(platform.count, config.max_attachments ?? Infinity),
    file_bytes: Math.min(platform.file_bytes, total, (config.max_attachment_mb ?? Infinity) * MB),
    total_bytes: total,
  };
}

export const fileFields = [
  ['max_attachments', 'answerFiles.max_attachments', 'count', 1],
  ['max_attachment_mb', 'answerFiles.max_attachment_mb', 'file_bytes', MB],
  ['max_total_mb', 'answerFiles.max_total_mb', 'total_bytes', MB],
] as const;

// Fetch on entry, not from the frozen revision: a deployment can tighten quotas.
export function useFileLimits(enabled: boolean) {
  const [limits, setLimits] = useState<AttachmentLimits | null>();
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    setLimits(undefined);
    void apiClient.get<AttachmentLimits>('/data/v1/uploads/attachment-limits', { signal: controller.signal })
      .then(value => { if (!controller.signal.aborted) setLimits(value); })
      .catch(() => { if (!controller.signal.aborted) setLimits(null); });
    return () => controller.abort();
  }, [enabled]);
  return limits;
}
