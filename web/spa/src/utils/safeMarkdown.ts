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

/**
 * Extracts fenced/inline code spans first so math delimiters inside code blocks
 * are not misinterpreted as LaTeX, renders $$...$$ and $...$ via offline KaTeX,
 * parses Markdown with `marked`, and sanitizes the output via DOMPurify.
 */
export function renderSafeMarkdown(source: string): string {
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

  // Restore code spans before Markdown parsing.
  for (const ph of codePlaceholders) {
    text = text.replaceAll(ph.token, ph.raw);
  }

  const rawHtml = marked.parse(text, { async: false }) as string;

  // Restore KaTeX HTML before DOMPurify pass so everything passes through DOMPurify.
  let combinedHtml = rawHtml;
  for (const ph of mathPlaceholders) {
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
