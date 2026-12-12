export interface SamplePair {
  id: string;
  input: string;
  output: string;
  explanation?: string;
}

export interface StructuredStatement {
  background: string;
  description: string;
  inputFormat: string;
  outputFormat: string;
  samples: SamplePair[];
  constraintsAndHints: string;
}

const fields = {
  background: ['题目背景', 'Background'],
  description: ['题目描述', 'Problem Description'],
  inputFormat: ['输入格式', 'Input Format'],
  outputFormat: ['输出格式', 'Output Format'],
  constraintsAndHints: ['数据范围与提示', 'Constraints and Hints'],
} as const;

type Field = keyof typeof fields;
type Section = Field | 'sample' | 'input' | 'output' | 'explanation';

function fencedText(text: string): string {
  let length = 3;
  for (const [run] of text.matchAll(/`{3,}/g)) length = Math.max(length, run.length + 1);
  const fence = '`'.repeat(length);
  return `${fence}text\n${text}\n${fence}`;
}

export function composeStructuredStatement(
  statement: StructuredStatement,
  locale: 'zh-CN' | 'en-US' = 'zh-CN',
): string {
  const zh = locale === 'zh-CN';
  const parts: string[] = [];
  // Persist the field boundaries in Markdown. Use a marker namespace absent from
  // the contents so pasted Markdown (including other statements) stays literal.
  let marker = 'simulsys-statement';
  const fieldsText = [statement.background, statement.description, statement.inputFormat,
    statement.outputFormat, statement.constraintsAndHints];
  const hasMarker = (text?: string) => text?.includes(`<!-- ${marker}:`);
  while (fieldsText.some(hasMarker) || statement.samples.some(({ input, output, explanation }) =>
    hasMarker(input) || hasMarker(output) || hasMarker(explanation))) {
    marker += 'x';
  }

  const heading = (level: '##' | '###', label: string, section: Section) =>
    `${level} ${label} <!-- ${marker}:${section} -->`;
  const addField = (key: Field) => {
    if (statement[key]) parts.push(`${heading('##', fields[key][zh ? 0 : 1], key)}\n\n${statement[key]}`);
  };

  addField('background');
  addField('description');
  addField('inputFormat');
  addField('outputFormat');
  statement.samples.forEach((sample, idx) => {
    const num = idx + 1;
    parts.push(
      heading('##', zh ? `样例 #${num}` : `Sample #${num}`, 'sample'),
      `${heading('###', zh ? `样例输入 #${num}` : `Sample Input #${num}`, 'input')}\n\n${fencedText(sample.input)}`,
      `${heading('###', zh ? `样例输出 #${num}` : `Sample Output #${num}`, 'output')}\n\n${fencedText(sample.output)}`,
    );
    if (sample.explanation) {
      parts.push(`${heading('###', zh ? `样例解释 #${num}` : `Explanation #${num}`, 'explanation')}\n\n${sample.explanation}`);
    }
  });
  addField('constraintsAndHints');
  return parts.join('\n\n');
}

type Heading = { kind: 'heading'; level: number; name: string; start: number; end: number };
type CodeBlock = { kind: 'code'; start: number; end: number; eol: string };

function* markdownBlocks(markdown: string): Generator<Heading | CodeBlock> {
  let fence: { marker: string; start: number; eol: string } | undefined;
  for (const match of markdown.matchAll(/^ {0,3}(?:(#{2,3})[ \t]+([^\r\n]*)|(`{3,}|~{3,})([^\r\n]*))(\r?\n|$)/gm)) {
    const [line, hashes, name, marker, tail, eol] = match;
    if (fence) {
      if (marker && marker[0] === fence.marker[0] && marker.length >= fence.marker.length && !tail.trim()) {
        yield { kind: 'code', start: fence.start, end: match.index, eol: fence.eol };
        fence = undefined;
      }
    } else if (marker) {
      if (marker[0] !== '`' || !tail.includes('`')) {
        fence = { marker, start: match.index + line.length, eol };
      }
    } else {
      yield {
        kind: 'heading', level: hashes.length, name: name.replace(/[ \t]+#+[ \t]*$/, '').trim(),
        start: match.index, end: match.index + line.length,
      };
    }
  }
}

function sectionText(markdown: string, start: number, end?: number, eol?: string): string {
  let body = markdown.slice(start, end).replace(/^\r?\n/, '');
  if (end !== undefined) {
    const separator = eol && eol + eol;
    body = separator && body.endsWith(separator)
      ? body.slice(0, -separator.length)
      : body.replace(/(?:\r?\n){1,2}$/, '');
  }
  return body;
}

function pushSample(statement: StructuredStatement): SamplePair {
  const sample = { id: `sample-${statement.samples.length + 1}`, input: '', output: '', explanation: '' };
  statement.samples.push(sample);
  return sample;
}

function codeText(markdown: string, { start, end, eol }: CodeBlock): string {
  const body = markdown.slice(start, end);
  return eol && body.endsWith(eol) ? body.slice(0, -eol.length) : body;
}

function appendField(statement: StructuredStatement, field: Field, text: string) {
  if (text) statement[field] = statement[field] ? `${statement[field]}\n\n${text}` : text;
}

function parseMarkedStatement(markdown: string, statement: StructuredStatement): boolean {
  const headings = markdown.matchAll(/^#{2,3}[ \t]+[^\r\n]* <!-- (simulsys-statementx*):(background|description|inputFormat|outputFormat|constraintsAndHints|sample|input|output|explanation) -->[ \t]*(\r?\n|$)/gm);
  let previous = headings.next().value;
  if (!previous) return false;
  // The first marker must be a real heading, not a serialized statement quoted
  // in a legacy code block. Subsequent markers delimit even unfinished Markdown.
  if (previous.index > 0) {
    let outsideFence = false;
    for (const block of markdownBlocks(markdown)) {
      if (block.start > previous.index) break;
      if (block.kind === 'heading' && block.start === previous.index) {
        outsideFence = true;
        break;
      }
    }
    if (!outsideFence) return false;
  }
  const marker = previous[1];
  let sample: SamplePair | undefined;
  statement.description = markdown.slice(0, previous.index).replace(/(?:\r?\n){1,2}$/, '');

  const readSection = (heading: RegExpExecArray, next?: number) => {
    const section = heading[2] as Section;
    const body = sectionText(markdown, heading.index + heading[0].length, next, heading[3]);
    if (section === 'sample') {
      sample = pushSample(statement);
    } else if (section === 'explanation') {
      if (sample) sample.explanation = body;
    } else if (section === 'input' || section === 'output') {
      if (!sample) return;
      for (const block of markdownBlocks(body)) {
        if (block.kind === 'code') {
          sample[section] = codeText(body, block);
          return;
        }
      }
      sample[section] = body;
    } else {
      appendField(statement, section, body);
    }
  };

  for (const heading of headings) {
    if (heading[1] !== marker) continue;
    readSection(previous, heading.index);
    previous = heading;
  }
  readSection(previous);
  return true;
}

function legacySection(name: string): Field | 'sample' | undefined {
  const lower = name.toLowerCase();
  if (name.includes('背景') || lower.includes('background')) return 'background';
  if (name.includes('描述') || lower.includes('description')) return 'description';
  if (name.includes('输入格式') || lower.startsWith('input')) return 'inputFormat';
  if (name.includes('输出格式') || lower.startsWith('output')) return 'outputFormat';
  if (name.includes('样例') || lower.startsWith('sample')) return 'sample';
  if (name.includes('数据范围') || name.includes('提示') || lower.includes('constraint') || lower.includes('hint')) {
    return 'constraintsAndHints';
  }
}

function parseLegacySample(body: string, sample: SamplePair) {
  let blocks = 0;
  for (const block of markdownBlocks(body)) {
    if (block.kind === 'code') {
      if (blocks < 2) sample[blocks++ === 0 ? 'input' : 'output'] = codeText(body, block);
    } else if (block.level === 3 && /^(样例解释|Explanation)/i.test(block.name)) {
      sample.explanation = sectionText(body, block.end);
      break;
    }
  }
}

export function parseStructuredStatement(markdown: string): StructuredStatement {
  const statement: StructuredStatement = {
    background: '', description: '', inputFormat: '', outputFormat: '', samples: [], constraintsAndHints: '',
  };
  if (parseMarkedStatement(markdown, statement)) return statement;

  let previous: { section: Field | 'sample'; end: number } | undefined;
  const readSection = (next?: number) => {
    if (!previous) {
      statement.description = markdown.slice(0, next);
      if (next !== undefined) statement.description = statement.description.replace(/(?:\r?\n){1,2}$/, '');
      return;
    }
    const body = sectionText(markdown, previous.end, next);
    if (previous.section === 'sample') parseLegacySample(body, pushSample(statement));
    else appendField(statement, previous.section, body);
  };
  for (const block of markdownBlocks(markdown)) {
    if (block.kind !== 'heading' || block.level !== 2) continue;
    const section = legacySection(block.name);
    if (!section) continue;
    readSection(block.start);
    previous = { section, end: block.end };
  }
  readSection();
  return statement;
}
