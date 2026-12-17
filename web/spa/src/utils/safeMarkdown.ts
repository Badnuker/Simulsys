import DOMPurify from 'dompurify';
import katex from 'katex';
import { marked } from 'marked';

marked.setOptions({
  gfm: true,
  breaks: true,
});

interface MathPlaceholder {
  token: string;
  html: string;
}

export interface RenderSafeMarkdownOptions {
  /**
   * When provided, occurrences of `{{blank_id}}` outside code and math spans whose
   * `blank_id` is in this set are rendered as `<span class="fb-inline-slot" data-blank-id="..."></span>`.
   */
  blankIds?: ReadonlySet<string>;
  /**
   * When provided, occurrences of `{{blank_id}}` outside code and math spans are rendered
   * as static styled numbered pills (e.g. for graded review / read-only display).
   */
  staticBlankOrder?: readonly string[];
}

/**
 * Extracts fenced/inline code spans first so math delimiters inside code blocks
 * are not misinterpreted as LaTeX, renders $$...$$ and $...$ via offline KaTeX,
 * parses Markdown with `marked`, and sanitizes the output via DOMPurify.
 */
export function renderSafeMarkdown(source: string, options?: RenderSafeMarkdownOptions): string {
  if (!source) {
    return '';
  }

  const codePlaceholders: Array<{ token: string; raw: string }> = [];
  let text = source.replace(/(```[\s\S]*?```|`[^`\n]+`)/g, (match) => {
    const token = `SIMULSYS_CODE_PH_${codePlaceholders.length}_END`;
    codePlaceholders.push({ token, raw: match });
    return token;
  });

  const mathPlaceholders: MathPlaceholder[] = [];
  const renderMath = (expr: string, displayMode: boolean): string => {
    const token = `SIMULSYS_MATH_PH_${mathPlaceholders.length}_END`;
    const rendered = katex.renderToString(expr.trim(), {
      displayMode,
      throwOnError: false,
      strict: 'ignore',
      trust: false,
    });
    mathPlaceholders.push({
      token,
      html: displayMode ? `<div class="katex-block-wrap">${rendered}</div>` : rendered,
    });
    return token;
  };

  // Display math: $$...$$
  text = text.replace(/\$\$([\s\S]+?)\$\$/g, (_m, expr: string) => renderMath(expr, true));
  // Inline math: $...$ (avoid escaped \$ and pure currency like "$ 5")
  text = text.replace(/(?<!\\)\$(?!\s)([^$\n]+?)(?<!\s)\$/g, (_m, expr: string) =>
    renderMath(expr, false),
  );

  // Extract {{blank_id}} placeholders outside code & math spans.
  const blankPlaceholders: Array<{ token: string; html: string }> = [];
  if (options?.blankIds && options.blankIds.size > 0) {
    const occCounts = new Map<string, number>();
    text = text.replace(/\{\{([a-zA-Z0-9_-]+)\}\}/g, (match, id: string) => {
      if (!options.blankIds?.has(id)) return match;
      const occ = occCounts.get(id) ?? 0;
      occCounts.set(id, occ + 1);
      const token = `SIMULSYS_BLANK_PH_${blankPlaceholders.length}_END`;
      blankPlaceholders.push({
        token,
        html: `<span class="fb-inline-slot" data-blank-id="${id}" data-blank-occ="${occ}"></span>`,
      });
      return token;
    });
  } else if (options?.staticBlankOrder && options.staticBlankOrder.length > 0) {
    const indexById = new Map<string, number>();
    options.staticBlankOrder.forEach((id, i) => indexById.set(id, i + 1));
    text = text.replace(/\{\{([a-zA-Z0-9_-]+)\}\}/g, (match, id: string) => {
      const num = indexById.get(id);
      if (num === undefined) return match;
      const token = `SIMULSYS_BLANK_PH_${blankPlaceholders.length}_END`;
      blankPlaceholders.push({
        token,
        html: `<span class="fb-static-slot" data-blank-id="${id}"><span class="fb-static-num">${num}</span><span class="fb-static-line"></span></span>`,
      });
      return token;
    });
  }

  // Restore code spans before Markdown parsing.
  for (const ph of codePlaceholders) {
    text = text.replaceAll(ph.token, ph.raw);
  }

  const rawHtml = marked.parse(text, { async: false }) as string;

  // Restore KaTeX & blank slot HTML before DOMPurify pass so everything passes through DOMPurify.
  let combinedHtml = rawHtml;
  for (const ph of mathPlaceholders) {
    combinedHtml = combinedHtml.replaceAll(ph.token, ph.html);
  }
  for (const ph of blankPlaceholders) {
    combinedHtml = combinedHtml.replaceAll(ph.token, ph.html);
  }

  return DOMPurify.sanitize(combinedHtml, {
    USE_PROFILES: { html: true, mathMl: true, svg: true },
    FORBID_TAGS: ['script', 'iframe', 'object', 'embed', 'form', 'input', 'textarea', 'button'],
    FORBID_ATTR: ['onerror', 'onload', 'onclick', 'onmouseover', 'onfocus', 'onblur'],
  });
}

export function countWords(text: string): number {
  const trimmed = text.trim();
  if (!trimmed) {
    return 0;
  }
  return trimmed.split(/\s+/).filter(Boolean).length;
}
