/**
 * Whether a route handler answers a literal value and reads nothing else:
 * its source, as the engine prints it, is a function of plain parameters
 * whose body is one JSON-like literal (strings, numbers, `true`, `false`,
 * `null`, and arrays and objects of them), such as `() => ({ status: 'ok' })`.
 * `true` and `false` are also read as a transpiler may print them, `!0` and
 * `!1`, so the answer does not depend on which printer ran.
 *
 * Such a handler reads no parameter, no variable, no async context and calls
 * nothing, so a route can run it outside the request's async context with no
 * difference anyone can observe. Any other source answers false: a call, an
 * identifier read, a spread, a computed or shorthand key, a template, a
 * comment, an `async` function or a default parameter.
 */
export function answersLiteral(handler: unknown): boolean {
  if (typeof handler !== 'function') return false;
  let source: string;
  try {
    source = Function.prototype.toString.call(handler);
  } catch {
    return false;
  }
  const tokens = tokenize(source);
  if (tokens === undefined) return false;
  const reader = new Reader(tokens);
  if (!readFunction(reader)) return false;
  return reader.done();
}

/** The JSON value each handler marked by {@link answeringConstantJson} answers. */
const CONSTANT_JSON = new WeakMap<object, object>();

/**
 * Marks `handler` as one that answers `HttpResponse.json(value)` on every
 * call, with status 200 and no header but its `Content-Type`, and reads
 * nothing: a route serves it as it serves a handler that answers a literal
 * (see {@link answersLiteral}), from a `Response` built at start, whenever
 * the forms acting on the route add headers known at start. `value` must not
 * change after it is marked. Internal: the framework's own constant routes,
 * such as `platform()`'s `/livez`, mark their handler.
 */
export function answeringConstantJson<H extends (...args: never[]) => unknown>(handler: H, value: object): H {
  CONSTANT_JSON.set(handler, value);
  return handler;
}

/** The JSON value a handler marked by {@link answeringConstantJson} answers, or `undefined`. */
export function constantJsonOf(handler: unknown): object | undefined {
  return typeof handler === 'function' ? CONSTANT_JSON.get(handler) : undefined;
}

/** One token: punctuation as itself, a string or number literal, or a word. */
interface Token {
  readonly kind: 'punct' | 'string' | 'number' | 'word';
  readonly text: string;
  /** Whether a line break comes before the token, which ends a `return` statement. */
  readonly newlineBefore: boolean;
}

const PUNCTUATION = new Set(['(', ')', '{', '}', '[', ']', ',', ':', ';', '-', '!']);
const NUMBER = /(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?/y;
const WORD = /[A-Za-z_$][A-Za-z0-9_$]*/y;
/** What may not follow a number: `1n`, `0x1`, `1_000` and the like are not JSON numbers. */
const AFTER_NUMBER = /[A-Za-z0-9_$.]/;

/** The match of the sticky `pattern` at `at` in `source`, or `undefined`. */
function matchAt(pattern: RegExp, source: string, at: number): string | undefined {
  pattern.lastIndex = at;
  return pattern.exec(source)?.[0];
}

/** The tokens of `source`, or `undefined` at any character outside the subset a literal handler uses. */
function tokenize(source: string): Token[] | undefined {
  const tokens: Token[] = [];
  let newlineBefore = false;
  let i = 0;
  const push = (kind: Token['kind'], text: string) => {
    tokens.push({ kind, text, newlineBefore });
    newlineBefore = false;
    i += text.length;
  };
  while (i < source.length) {
    const c = source[i] as string;
    if (c === '\n' || c === '\r') {
      newlineBefore = true;
      i++;
      continue;
    }
    if (c === ' ' || c === '\t') {
      i++;
      continue;
    }
    if (c === '=' && source[i + 1] === '>') {
      push('punct', '=>');
      continue;
    }
    if (PUNCTUATION.has(c)) {
      push('punct', c);
      continue;
    }
    if (c === "'" || c === '"') {
      let j = i + 1;
      while (j < source.length && source[j] !== c) {
        if (source[j] === '\\') j++;
        else if (source[j] === '\n') return undefined;
        j++;
      }
      if (j >= source.length) return undefined;
      push('string', source.slice(i, j + 1));
      continue;
    }
    const number = matchAt(NUMBER, source, i);
    if (number !== undefined) {
      const next = source[i + number.length];
      if (next !== undefined && AFTER_NUMBER.test(next)) return undefined;
      push('number', number);
      continue;
    }
    const word = matchAt(WORD, source, i);
    if (word !== undefined) {
      push('word', word);
      continue;
    }
    // A comment, a template, an operator, a regular expression: not a literal handler.
    return undefined;
  }
  return tokens;
}

class Reader {
  private at = 0;
  constructor(private readonly tokens: readonly Token[]) {}

  peek(offset = 0): Token | undefined {
    return this.tokens[this.at + offset];
  }

  /** Takes the next token when it is the punctuation or word `text`. */
  take(text: string): boolean {
    const token = this.tokens[this.at];
    if (token === undefined || token.text !== text || (token.kind !== 'punct' && token.kind !== 'word')) return false;
    this.at++;
    return true;
  }

  next(): Token | undefined {
    return this.tokens[this.at++];
  }

  done(): boolean {
    return this.at === this.tokens.length;
  }
}

/** Words that are not a plain parameter name. */
const RESERVED = new Set(['async', 'await', 'function', 'yield', 'this', 'arguments', 'new', 'class', 'get', 'set']);

/** `(a, b)` or `a`: plain parameter names, no default, no destructuring, no rest. */
function readParameters(reader: Reader): boolean {
  const first = reader.peek();
  if (first?.kind === 'word') {
    if (RESERVED.has(first.text)) return false;
    reader.next();
    return true;
  }
  if (!reader.take('(')) return false;
  if (reader.take(')')) return true;
  for (;;) {
    const name = reader.next();
    if (name?.kind !== 'word' || RESERVED.has(name.text)) return false;
    if (reader.take(')')) return true;
    if (!reader.take(',')) return false;
    if (reader.take(')')) return true;
  }
}

/** `function [name](params) { return literal; }`, `(params) => literal` or `(params) => { return literal; }`. */
function readFunction(reader: Reader): boolean {
  if (reader.take('function')) {
    const name = reader.peek();
    if (name?.kind === 'word') {
      if (RESERVED.has(name.text)) return false;
      reader.next();
    }
    if (reader.peek()?.text !== '(') return false;
    return readParameters(reader) && readReturnBlock(reader);
  }
  if (!readParameters(reader) || !reader.take('=>')) return false;
  if (reader.peek()?.text === '{' && reader.peek()?.kind === 'punct') return readReturnBlock(reader);
  return readValue(reader);
}

/** `{ return literal; }`, the semicolon optional; a line break after `return` ends the statement. */
function readReturnBlock(reader: Reader): boolean {
  if (!reader.take('{') || !reader.take('return')) return false;
  if (reader.peek()?.newlineBefore !== false || !readValue(reader)) return false;
  reader.take(';');
  return reader.take('}');
}

/** A JSON-like literal, possibly in parentheses. */
function readValue(reader: Reader): boolean {
  const token = reader.next();
  if (token === undefined) return false;
  if (token.kind === 'string' || token.kind === 'number') return true;
  if (token.kind === 'word') return token.text === 'true' || token.text === 'false' || token.text === 'null';
  switch (token.text) {
    case '(':
      return readValue(reader) && reader.take(')');
    case '-':
      return reader.next()?.kind === 'number';
    case '!': {
      // `!0` and `!1`: how a transpiler may print `true` and `false`.
      const operand = reader.next();
      return operand?.kind === 'number' && (operand.text === '0' || operand.text === '1');
    }
    case '[':
      if (reader.take(']')) return true;
      for (;;) {
        if (!readValue(reader)) return false;
        if (reader.take(']')) return true;
        if (!reader.take(',')) return false;
        if (reader.take(']')) return true;
      }
    case '{':
      if (reader.take('}')) return true;
      for (;;) {
        const key = reader.next();
        if (key === undefined || (key.kind !== 'word' && key.kind !== 'string' && key.kind !== 'number')) return false;
        if (!reader.take(':') || !readValue(reader)) return false;
        if (reader.take('}')) return true;
        if (!reader.take(',')) return false;
        if (reader.take('}')) return true;
      }
    default:
      return false;
  }
}
