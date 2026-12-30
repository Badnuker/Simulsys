import DOMPurify from 'dompurify';
import katex from 'katex';
import { Marked, type Token } from 'marked';
import { imageURL } from '../contexts/ProblemImages';
import { readSamplePair, sampleCode } from './codingStatement';

const blankPattern = /\{\{([\w-]+)\}\}/g;
const blankStart = new RegExp(`^${blankPattern.source}`);

function renderMath(expression: string, displayMode: boolean): string {
  const html = katex.renderToString(expression.trim(), {
    displayMode,
    throwOnError: false,
    strict: 'ignore',
    trust: false,
  });
  return displayMode ? `<div class="katex-block-wrap">${html}</div>` : html;
}

// Let the Markdown lexer own code spans and blocks. Math is also an opaque
// token, so authoring and both slot renderers see exactly the same blanks.
const markdown = new Marked({
  gfm: true,
  breaks: true,
  extensions: [
    {
      name: 'displayMath',
      level: 'block',
      tokenizer(src) {
        const match = /^ {0,3}\$\$([\s\S]+?)\$\$/.exec(src);
        if (match && /^[ \t]*(?:\n|$)/.test(src.slice(match[0].length))) {
          return { type: 'displayMath', raw: match[0], text: match[1] };
        }
      },
      renderer: (token) => renderMath(token.text, true),
    },
    {
      name: 'math',
      level: 'inline',
      start: (src) => src.indexOf('$'),
      tokenizer(src) {
        if (src[0] !== '$' || this.lexer.state.inRawBlock) return;
        const display = src.startsWith('$$');
        const match = display ? /^\$\$([\s\S]+?)\$\$/.exec(src) : /^\$(?!\s)([^$\n]+?)(?<!\s)\$/.exec(src);
        if (match) return { type: 'math', raw: match[0], text: match[1], display };
      },
      renderer: (token) => renderMath(token.text, token.display),
    },
    {
      name: 'blank',
      level: 'inline',
      start: (src) => src.indexOf('{{'),
      tokenizer(src) {
        if (this.lexer.state.inRawBlock) return;
        const match = blankStart.exec(src);
        if (match) return { type: 'blank', raw: match[0], id: match[1] };
      },
      renderer: (token) => token.slot ?? token.raw,
    },
  ],
});

// Read the same tokens that render in the preview. Math, images and link
// destinations are never title text, even when they fill an entire paragraph.
export function firstMarkdownTitle(source: string): string {
  function text(tokens: Token[]): string {
    return tokens.map((token): string => {
      switch (token.type) {
        case 'image': case 'math': case 'displayMath': return '';
        case 'link':
          return token.href === token.text || token.href === `mailto:${token.text}` ? '' : text(token.tokens ?? []);
        case 'list': return text(token.items);
        case 'br': return ' ';
        case 'text': case 'escape': case 'codespan':
          if ('tokens' in token && token.tokens) return text(token.tokens);
          return token.text;
        default: return 'tokens' in token && token.tokens ? text(token.tokens) : '';
      }
    }).join('');
  }
  for (const block of markdown.lexer(source)) {
    const title = text([block])
      .replace(/(?:https?:\/\/|www\.)\S+|(?:^|\s)(?:\.{0,2}\/|data:|blob:)\S+/gi, ' ')
      .replace(/\s+/g, ' ').trim();
    if (!/[\p{L}\p{N}]/u.test(title)) continue;
    const chars = Array.from(title);
    return chars.length <= 36 ? title : `${chars.slice(0, 36).join('').trimEnd()}…`;
  }
  return '';
}

export function markdownBlankIds(source: string): ReadonlySet<string> {
  const ids = new Set<string>();
  if (source.includes('{{')) {
    markdown.walkTokens(markdown.lexer(source), (token) => {
      if (token.type === 'blank') ids.add(token.id);
    });
  }
  return ids;
}

export function replaceMarkdownBlanks(source: string, replacement: string, onlyId?: string): string {
  if (!source.includes('{{')) return source;
  // Marked doesn't expose source locations. Tag candidates by offset so even
  // identical occurrences in code and prose can be edited losslessly.
  const indexed = source.replace(blankPattern, (_, _id, offset) => `{{${offset}}}`);
  const offsets = markdownBlankIds(indexed);
  return source.replace(blankPattern, (raw, id, offset) =>
    (onlyId === undefined || id === onlyId) && offsets.has(String(offset)) ? replacement : raw,
  );
}

export interface RenderSafeMarkdownOptions {
  problemImages?: string;
  answer?: {
    urls: Record<string, string>;
    local?: ReadonlyMap<string, File>;
    template: ReadonlyMap<string, string>;
    blocked: string;
  };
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

function renderBlankSlots({ blankIds, staticBlankOrder }: RenderSafeMarkdownOptions) {
  const numbers = new Map<string, number>();
  if (!blankIds?.size) staticBlankOrder?.forEach((id, i) => numbers.set(id, i + 1));
  return (token: Token) => {
    if (token.type !== 'blank') return;
    const id: string = token.id;
    if (blankIds?.size) {
      if (!blankIds.has(id)) return;
      const occ = numbers.get(id) ?? 0;
      numbers.set(id, occ + 1);
      token.slot = `<span class="fb-inline-slot" data-blank-id="${id}" data-blank-occ="${occ}"></span>`;
    } else {
      const num = numbers.get(id);
      if (num === undefined) return;
      token.slot = `<span class="fb-static-slot" data-blank-id="${id}"><span class="fb-static-num">${num}</span><span class="fb-static-line"></span></span>`;
    }
  };
}

const problemImage = /^problem-image:([0-9a-f]{64})$/;

export function problemPictures(source: string) {
  const pictures = new Map<string, string>();
  if (source.includes('problem-image:')) {
    markdown.walkTokens(markdown.lexer(source), token => {
      if (token.type !== 'image') return;
      const match = problemImage.exec(token.href);
      if (match) pictures.set(match[1], token.text);
    });
  }
  return pictures;
}

const inlineImage = /^answer-image:([a-f0-9-]{36})$/;

// Only rendered images count. Links, code and deleted references do not
// retain either uploaded receipts or files from a local trial.
function visitAnswerImages(source: string, visit: (id: string) => void) {
  if (!source.includes('answer-image:')) return;
  markdown.walkTokens(markdown.lexer(source), token => {
    if (token.type !== 'image') return;
    const id = inlineImage.exec(token.href)?.[1];
    if (id) visit(id);
  });
}

export function activeTrialImages(source: string, images?: ReadonlyMap<string, File>) {
  if (!images?.size) return;
  const active = new Map<string, File>();
  visitAnswerImages(source, id => {
    const file = images.get(id);
    if (file) active.set(id, file);
  });
  return active.size === images.size ? images : active.size ? active : undefined;
}

export function activeAnswerImages(source: string, receipts: unknown): Record<string, string> | undefined {
  if (!receipts || typeof receipts !== 'object') return;
  let active: Record<string, string> | undefined;
  visitAnswerImages(source, id => {
    const sha = (receipts as Record<string, unknown>)[id];
    if (typeof sha === 'string' && /^[a-f0-9]{64}$/.test(sha)) (active ??= {})[id] = sha;
  });
  return active;
}

function prepareMarkdown(source: string, options?: RenderSafeMarkdownOptions) {
  const blanks = options && source.includes('{{') ? renderBlankSlots(options) : undefined;
  const images = source.includes('problem-image:') && options?.problemImages;
  const answer = options?.answer;
  const tokens = markdown.lexer(source);
  if (images || answer || blanks) markdown.walkTokens(tokens, token => {
    blanks?.(token);
    // Strip raw HTML before parsing into DOM. This includes srcset, SVG,
    // style URLs and other ways to embed a remote resource without Markdown.
    if (answer && token.type === 'html') {
      token.text = /<(img|picture|svg|image)\b/i.test(token.text) ? answer.blocked : '';
    }
    if (token.type !== 'image') return;
    const match = problemImage.exec(token.href);
    if (images && match && (!answer || answer.template.has(match[1]))) {
      token.href = imageURL(images, match[1]);
    } else if (answer) {
      const id = inlineImage.exec(token.href)?.[1];
      if (id && answer.local?.has(id)) {
        // Only a validated reference ID enters HTML. SafeMarkdown binds
        // the file after sanitization; Markdown never supplies a blob URL.
        Object.assign(token, { type: 'html', text: `<img data-trial-image="${id}">` });
      } else if (id && answer.urls[id]) token.href = answer.urls[id];
      else Object.assign(token, { type: 'text', text: answer.blocked, tokens: undefined });
    }
  });
  return tokens;
}

function renderTokens(tokens: Token[]): string {
  return DOMPurify.sanitize(markdown.parser(tokens), {
    USE_PROFILES: { html: true, mathMl: true, svg: true },
    FORBID_TAGS: ['script', 'iframe', 'object', 'embed', 'form', 'input', 'textarea', 'button'],
    FORBID_ATTR: ['onerror', 'onload', 'onclick', 'onmouseover', 'onfocus', 'onblur'],
  });
}

export function renderSafeMarkdown(source: string, options?: RenderSafeMarkdownOptions): string {
  return source ? renderTokens(prepareMarkdown(source, options)) : '';
}

type StatementPart = string | { number: string | number; input: string; output: string };

// Match only top-level headings followed by closed fenced blocks. Lex the whole
// document once so links, images, math and code surrounding a pair stay intact.
export function renderStatementMarkdown(source: string, problemImages?: string): string | StatementPart[] {
  const tokens = prepareMarkdown(source, { problemImages });
  const parts: StatementPart[] = [];
  let start = 0;
  let count = 0;
  for (let i = 0; i < tokens.length; i++) {
    if (tokens[i].type !== 'heading') continue;
    let cursor = i;
    const pair = readSamplePair(() => {
      const token = tokens[cursor++];
      while (tokens[cursor]?.type === 'space') cursor++;
      if (token?.type === 'heading' && (token.depth === 2 || token.depth === 3)) return { heading: token.text };
      if (token?.type === 'code' && token.codeBlockStyle !== 'indented') {
        const code = sampleCode(token.raw);
        if (code !== undefined) return { code };
      }
    });
    if (!pair) continue;
    if (i > start) parts.push(renderTokens(tokens.slice(start, i)));
    count++;
    parts.push({ number: pair.number || count, input: pair.input, output: pair.output });
    start = cursor;
    i = cursor - 1;
  }
  if (!parts.length) return renderTokens(tokens);
  if (start < tokens.length) parts.push(renderTokens(tokens.slice(start)));
  return parts;
}
