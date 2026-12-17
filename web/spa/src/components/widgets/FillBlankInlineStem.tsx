import { useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { useLocale } from '../../contexts/LocaleContext';
import type { ObjectiveBlank, ObjectivePublicConfig } from '../../types/api';
import { extractBlankIdsFromMarkdown } from '../../utils/objectiveAuthoring';
import { isObjectivePublicConfig } from '../../utils/objectiveDraftStorage';
import { renderSafeMarkdown } from '../../utils/safeMarkdown';

/**
 * Returns true when an objective fill_blank problem has a statement containing at least one
 * `{{blank_id}}` placeholder matching a configured blank, so the statement and inline blank
 * inputs can be rendered seamlessly as one unified card.
 */
export function hasInlineFillBlanks(
  publicConfig: Record<string, unknown> | undefined,
  statementMd: string | undefined,
): boolean {
  if (!statementMd?.trim() || !isObjectivePublicConfig(publicConfig)) return false;
  if (publicConfig.kind !== 'fill_blank' || !Array.isArray(publicConfig.blanks)) return false;
  if (publicConfig.blanks.length === 0) return false;
  const blankIdSet = new Set(publicConfig.blanks.map((b) => b.blank_id));
  const detected = extractBlankIdsFromMarkdown(statementMd);
  return detected.some((id) => blankIdSet.has(id));
}

interface SlotHost {
  node: HTMLElement;
  blankId: string;
  occ: number;
}

export interface FillBlankInlineStemProps {
  statementMd: string;
  blanks: ObjectiveBlank[];
  blankAnswers: Record<string, string>;
  readOnly?: boolean;
  onChangeBlank: (blankId: string, nextValue: string) => void;
}

export function FillBlankInlineStem({
  statementMd,
  blanks,
  blankAnswers,
  readOnly = false,
  onChangeBlank,
}: FillBlankInlineStemProps) {
  const { t } = useLocale();
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [hosts, setHosts] = useState<SlotHost[]>([]);

  const blankById = useMemo(() => {
    const map = new Map<string, { blank: ObjectiveBlank; index: number }>();
    blanks.forEach((blank, index) => {
      map.set(blank.blank_id, { blank, index });
    });
    return map;
  }, [blanks]);

  const blankIdSet = useMemo(() => new Set(blanks.map((b) => b.blank_id)), [blanks]);

  const html = useMemo(
    () => renderSafeMarkdown(statementMd, { blankIds: blankIdSet }),
    [statementMd, blankIdSet],
  );

  useLayoutEffect(() => {
    const el = containerRef.current;
    if (!el) {
      setHosts([]);
      return;
    }
    const found: SlotHost[] = [];
    const nodes = el.querySelectorAll<HTMLElement>('.fb-inline-slot[data-blank-id]');
    nodes.forEach((node) => {
      const blankId = node.getAttribute('data-blank-id') ?? '';
      const occ = Number(node.getAttribute('data-blank-occ') ?? '0');
      if (blankId && blankById.has(blankId)) {
        found.push({ node, blankId, occ });
      }
    });
    setHosts(found);
  }, [html, blankById]);

  return (
    <>
      <div
        ref={containerRef}
        className="md-prose fb-inline-stem"
        data-testid="fill-blank-inline-stem"
        dangerouslySetInnerHTML={{ __html: html }}
      />
      {hosts.map(({ node, blankId, occ }) => {
        const entry = blankById.get(blankId);
        if (!entry) return null;
        const { blank, index } = entry;
        const blankVal = typeof blankAnswers[blankId] === 'string' ? blankAnswers[blankId] : '';
        const labelText = blank.label?.trim() || `${t('widgets.blankLabelPrefix')} ${index + 1}`;
        const placeholderText = blank.label?.trim() || t('widgets.fillBlankPlaceholder');
        const isFirst = occ === 0;
        const widthCh = Math.min(28, Math.max(8, blankVal.length + 3));

        return createPortal(
          <span
            id={isFirst ? `objective-blank-${blankId}` : undefined}
            data-testid={isFirst ? `objective-blank-${blankId}` : undefined}
            className={`fb-inline-wrap${blankVal.trim() ? ' is-filled' : ''}`}
            title={blank.case_insensitive ? t('widgets.caseInsensitiveHint') : undefined}
          >
            <span className="fb-inline-num" aria-hidden="true">
              {index + 1}
            </span>
            <input
              id={isFirst ? `input-blank-${blankId}` : undefined}
              type="text"
              className="fb-inline-input"
              aria-label={labelText}
              placeholder={placeholderText}
              value={blankVal}
              disabled={readOnly}
              style={{ width: `${widthCh}ch` }}
              onChange={(e) => onChangeBlank(blankId, e.target.value)}
            />
          </span>,
          node,
          `${blankId}-${occ}`,
        );
      })}
    </>
  );
}

export interface FillBlankStaticStemProps {
  statementMd: string;
  blanks: readonly { blank_id: string }[];
}

export function FillBlankStaticStem({ statementMd, blanks }: FillBlankStaticStemProps) {
  const blankOrder = useMemo(() => blanks.map((b) => b.blank_id), [blanks]);
  const html = useMemo(
    () => renderSafeMarkdown(statementMd, { staticBlankOrder: blankOrder }),
    [statementMd, blankOrder],
  );
  return <div className="md-prose fb-inline-stem" dangerouslySetInnerHTML={{ __html: html }} />;
}

export function getUnreferencedBlanks(
  config: ObjectivePublicConfig,
  statementMd: string | undefined,
): ObjectiveBlank[] {
  if (!Array.isArray(config.blanks) || config.blanks.length === 0) return [];
  if (!statementMd?.trim()) return config.blanks;
  const detected = new Set(extractBlankIdsFromMarkdown(statementMd));
  return config.blanks.filter((b) => !detected.has(b.blank_id));
}
