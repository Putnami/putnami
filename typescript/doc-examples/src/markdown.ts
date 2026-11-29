/**
 * The info-string word that opts a fenced block out of the check: "```ts
 * nocheck" marks a fragment that is not meant to compile, such as pseudo-code
 * or a block with elisions.
 */
export const NO_CHECK = 'nocheck';

/** One fenced code block of a markdown document. */
export interface Block {
  /** The first word of the info string, lowercased. */
  lang: string;
  /** The other words of the info string. */
  attributes: string[];
  /** The 1-based line of the opening fence. */
  line: number;
  /** The block's content, with the fence's indentation removed. */
  code: string;
}

/** Whether the block carries no opt-out marker. */
export function isChecked(block: Block): boolean {
  return !block.attributes.includes(NO_CHECK);
}

const OPENING = /^([ \t]*)(`{3,}|~{3,})(.*)$/;

/**
 * Returns the fenced code blocks of a markdown document, in order. A fence is
 * three or more backticks or tildes; the block ends at a fence of the same
 * character at least as long, or at the end of the document.
 */
export function blocks(markdown: string): Block[] {
  const lines = markdown.split('\n');
  const found: Block[] = [];
  for (let i = 0; i < lines.length; i++) {
    const match = OPENING.exec(lines[i] ?? '');
    if (!match) continue;
    const indent = match[1]?.length ?? 0;
    const fence = match[2] ?? '';
    const info = (match[3] ?? '').trim();
    if (fence.startsWith('`') && info.includes('`')) continue;
    const words = info.split(/\s+/).filter(Boolean);
    const body: string[] = [];
    let j = i + 1;
    for (; j < lines.length; j++) {
      const line = lines[j] ?? '';
      if (isClosing(line, fence)) break;
      body.push(dedent(line, indent));
    }
    found.push({
      lang: (words[0] ?? '').toLowerCase(),
      attributes: words.slice(1),
      line: i + 1,
      code: body.join('\n'),
    });
    i = j;
  }
  return found;
}

function isClosing(line: string, fence: string): boolean {
  const trimmed = line.trim();
  if (trimmed.length < fence.length || trimmed[0] !== fence[0]) return false;
  return trimmed.split('').every((char) => char === fence[0]);
}

function dedent(line: string, indent: number): string {
  let n = 0;
  while (n < indent && n < line.length && (line[n] === ' ' || line[n] === '\t')) n++;
  return line.slice(n);
}

/**
 * The builders whose handler signature a document may state in an inline code
 * span, such as `endpoint().handle((ctx) => ...)`.
 */
export const BUILDERS = ['endpoint', 'loader', 'action', 'page', 'handler'] as const;

/** An inline code span that states a handler signature. */
export interface Signature {
  /** The 1-based line of the span. */
  line: number;
  /** The span's text. */
  text: string;
  /** Whether the span opens with a call of one of the BUILDERS. */
  checked: boolean;
}

const SPAN = /(?<!`)`([^`\n]+)`(?!`)/g;
/** A function argument: an arrow function or a function expression. */
const FUNCTION_ARGUMENT = String.raw`\(\s*(async\s+)?(function\b|\([^()]*\)\s*=>|[A-Za-z_$][\w$]*\s*=>)`;
/** A handler given to `.handle(...)` or `.render(...)`. */
const HANDLER = new RegExp(String.raw`\b(handle|render)` + FUNCTION_ARGUMENT);
/** A handler given to the builder itself, such as `loader((ctx) => ...)`. */
const DIRECT_HANDLER = new RegExp(`^(${BUILDERS.join('|')})${FUNCTION_ARGUMENT}`);
/** A page's component, such as `page().render(About)`; `page().render()` names the method only. */
const PAGE_RENDER = /^page\(.*\.render\(\s*[^)\s]/;
const BUILDER_CALL = new RegExp(`^(${BUILDERS.join('|')})\\(`);

/**
 * Returns the inline code spans outside fenced blocks that state a handler
 * signature: a `handle(` or `render(` call, or a builder call, whose argument
 * is an arrow function or a function expression, and a page's
 * `page().render(...)`. A span that opens with a builder call is checked; any
 * other names no builder, so no check can tell which signature it states.
 */
export function signatures(markdown: string): Signature[] {
  const fenced = new Set<number>();
  const lines = markdown.split('\n');
  for (const block of blocks(markdown)) {
    const length = block.code === '' ? 0 : block.code.split('\n').length;
    for (let line = block.line; line <= block.line + length + 1; line++) fenced.add(line);
  }
  const found: Signature[] = [];
  lines.forEach((content, index) => {
    const line = index + 1;
    if (fenced.has(line)) return;
    for (const match of content.matchAll(SPAN)) {
      const text = (match[1] ?? '').trim();
      if (!HANDLER.test(text) && !DIRECT_HANDLER.test(text) && !PAGE_RENDER.test(text)) continue;
      found.push({ line, text, checked: BUILDER_CALL.test(text) });
    }
  });
  return found;
}

/** The parameter names that stand for a request context in a signature. */
const CONTEXT_NAMES = new Set(['ctx', 'context']);

/**
 * The body an elided handler body stands for: it reads `params` from each
 * parameter named as a context, so a signature that puts the context where
 * the code passes the deps fails, although TypeScript accepts a callback
 * with fewer parameters than the one it is given. Its value has any type the
 * handler may return.
 */
function elidedBody(params: string): string {
  const uses = params
    .split(',')
    .map((param) =>
      param
        .trim()
        .replace(/[:=?].*$/, '')
        .trim(),
    )
    .filter((name) => CONTEXT_NAMES.has(name))
    .map((name) => `void ${name}.params; `)
    .join('');
  return `{ ${uses}return undefined as never; }`;
}

/**
 * Turns a checked signature into a block the check compiles: an elided arrow
 * body, `=> ...`, or function body, `{ ... }`, becomes elidedBody of the
 * handler's parameters.
 */
export function signatureBlock(signature: Signature): Block {
  const code = signature.text
    .replace(
      /(\(([^()]*)\)|([A-Za-z_$][\w$]*))\s*=>\s*\.\.\.(?=\s*\))/g,
      (_all, head: string, list: string | undefined, single: string | undefined) =>
        `${head} => ${elidedBody(list ?? single ?? '')}`,
    )
    .replace(
      /(function\s*[\w$]*\s*\(([^()]*)\)\s*)\{\s*\.\.\.\s*\}/g,
      (_all, head: string, list: string) => `${head}${elidedBody(list)}`,
    );
  return {
    lang: 'ts',
    attributes: [],
    // The check reports a block's code one line below its fence.
    line: signature.line - 1,
    code: `${code};`,
  };
}
