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
type CodeBlock = { kind: 'code'; open: number; start: number; end: number; after: number; eol: string };

// The editor emits markers, but an author can also write ordinary Markdown.
function sampleHeading(name: string, grouped = false) {
  const label = name.replace(/<!-- simulsys-statementx*:(?:sample|input|output) -->\s*$/, '').trim();
  const match = /^(输入输出样例|样例输入输出|样例输入|输入样例|样例输出|输出样例|样例|sample input|sample output|sample|输入|输出|input|output)(?:\s*(?:#\s*)?(\d+))?[:：]?$/i.exec(label);
  if (!match || (!grouped && !/样例|sample/i.test(match[1]))) return;
  const kind = /^(输入输出样例|样例输入输出|样例|sample)$/i.test(match[1]) ? 'sample'
    : /输入|input/i.test(match[1]) ? 'input' : 'output';
  return { kind, number: match[2] };
}

// Match the same complete pair in the source editor and in Markdown tokens.
// Never fill a missing output from an unrelated block on the next edit.
export function readSamplePair(next: () => { heading: string } | { code: string } | undefined) {
  function heading(grouped: boolean) {
    const block = next();
    if (block && 'heading' in block) return sampleHeading(block.heading, grouped);
  }
  const first = heading(false);
  if (!first || first.kind === 'output') return;
  const grouped = first.kind === 'sample';
  const inputLabel = grouped ? heading(true) : first;
  if (inputLabel?.kind !== 'input') return;
  const input = next();
  if (!input || !('code' in input)) return;
  const outputLabel = heading(grouped);
  if (outputLabel?.kind !== 'output') return;
  const number = first.number || inputLabel.number || outputLabel.number;
  if ((inputLabel.number && inputLabel.number !== number) || (outputLabel.number && outputLabel.number !== number)) return;
  const output = next();
  if (output && 'code' in output) return { number, input: input.code, output: output.code };
}

function* markdownBlocks(markdown: string): Generator<Heading | CodeBlock> {
  let fence: { marker: string; open: number; start: number; eol: string } | undefined;
  for (const match of markdown.matchAll(/^ {0,3}(?:(#{2,3})[ \t]+([^\r\n]*)|(`{3,}|~{3,})([^\r\n]*))(\r?\n|$)/gm)) {
    const [line, hashes, name, marker, tail, eol] = match;
    if (fence) {
      if (marker && marker[0] === fence.marker[0] && marker.length >= fence.marker.length && !tail.trim()) {
        yield { kind: 'code', open: fence.open, start: fence.start, end: match.index, after: match.index + line.length, eol: fence.eol };
        fence = undefined;
      }
    } else if (marker) {
      if (marker[0] !== '`' || !tail.includes('`')) {
        fence = { marker, open: match.index, start: match.index + line.length, eol };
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

// Marked's display text can include a terminal newline that belongs to the
// closing fence. Copy exactly what the structured editor would load instead.
export function sampleCode(raw: string): string | undefined {
  for (const block of markdownBlocks(raw)) {
    if (block.kind === 'code') return codeText(raw, block);
  }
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

function legacySection(name: string): Field | undefined {
  const lower = name.toLowerCase();
  if (name.includes('背景') || lower.includes('background')) return 'background';
  if (name.includes('描述') || lower.includes('description')) return 'description';
  if (name.includes('输入格式') || lower.startsWith('input')) return 'inputFormat';
  if (name.includes('输出格式') || lower.startsWith('output')) return 'outputFormat';
  if (name.includes('数据范围') || name.includes('提示') || lower.includes('constraint') || lower.includes('hint')) {
    return 'constraintsAndHints';
  }
}

function parseLegacySample(body: string, statement: StructuredStatement) {
  const blocks = markdownBlocks(body);
  let offset = 0;
  const pair = readSamplePair(() => {
    const block: Heading | CodeBlock | undefined = blocks.next().value;
    if (!block || body.slice(offset, block.kind === 'heading' ? block.start : block.open).trim()) return;
    offset = block.kind === 'heading' ? block.end : block.after;
    return block.kind === 'heading' ? { heading: block.name } : { code: codeText(body, block) };
  });
  if (!pair) return false;
  const sample = pushSample(statement);
  sample.input = pair.input;
  sample.output = pair.output;
  sample.explanation = sectionText(body, offset)
    .replace(/^#{2,3}[ \t]+(?:样例解释|Explanation)(?:[ \t]*#?\d+)?[ \t]*\r?\n(?:\r?\n)?/i, '');
  return true;
}

export function parseStructuredStatement(markdown: string): StructuredStatement {
  const statement: StructuredStatement = {
    background: '', description: '', inputFormat: '', outputFormat: '', samples: [], constraintsAndHints: '',
  };
  if (parseMarkedStatement(markdown, statement)) return statement;

  let previous: { section: Field | 'sample'; start: number; end: number } | undefined;
  const readSection = (next?: number) => {
    if (!previous) {
      statement.description = markdown.slice(0, next);
      if (next !== undefined) statement.description = statement.description.replace(/(?:\r?\n){1,2}$/, '');
      return;
    }
    if (previous.section !== 'sample') {
      appendField(statement, previous.section, sectionText(markdown, previous.end, next));
    } else {
      const body = sectionText(markdown, previous.start, next);
      if (!parseLegacySample(body, statement)) appendField(statement, 'description', body);
    }
  };
  for (const block of markdownBlocks(markdown)) {
    if (block.kind !== 'heading') continue;
    const heading = sampleHeading(block.name);
    // A wrapper and its input heading start the same pair. Output is part of
    // that section, even when both labels are level-two headings.
    if (heading?.kind === 'output' || (heading?.kind === 'input' && previous?.section === 'sample'
      && !markdown.slice(previous.end, block.start).trim())) continue;
    const section = heading ? 'sample' : block.level === 2 ? legacySection(block.name) : undefined;
    if (!section) continue;
    readSection(block.start);
    previous = { section, start: block.start, end: block.end };
  }
  readSection();
  return statement;
}
