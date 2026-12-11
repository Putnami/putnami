import { describe, expect, it } from 'bun:test';
import { answersLiteral } from '../../src/http/literal-handler';

/** The function `source` prints, written as text so that no transpiler rewrites it first. */
const fromSource = (source: string): unknown => new Function(`return ${source}`)();

describe('answersLiteral', () => {
  it('accepts a handler whose body is one JSON-like literal', () => {
    const accepted = [
      "() => ({ status: 'ok' })",
      "(ctx) => ({ ok: true, off: false, n: -1.5e3, list: [1, 'two', null], nested: {} })",
      '() => []',
      '() => 42',
      "() => 'text'",
      `() => ({ 'quoted key': "it's", 2: 'two' })`,
      "() => { return { status: 'ok' }; }",
      "function health() { return { status: 'ok' } }",
      "function (a, b) { return 'ok'; }",
      '() =>\n  ({ multi: "line" })',
    ];
    for (const source of accepted) expect([source, answersLiteral(fromSource(source))]).toEqual([source, true]);
    // A handler of this file, as the runtime prints it.
    expect(answersLiteral(() => ({ status: 'ok', ready: true }))).toBe(true);
  });

  it('reads true and false however a printer wrote them', () => {
    for (const source of ['() => ({ ok: true, off: false })', '() => ({ ok: !0, off: !1 })', '()=>({ok:!0})']) {
      expect([source, answersLiteral(fromSource(source))]).toEqual([source, true]);
    }
    expect(answersLiteral(fromSource('() => ({ ok: !2 })'))).toBe(false);
    expect(answersLiteral(fromSource("() => ({ ok: !'' })"))).toBe(false);
  });

  it('accepts the source a minifier prints', () => {
    expect(answersLiteral(fromSource('()=>({status:"ok"})'))).toBe(true);
    expect(answersLiteral(fromSource('a=>({a:1})'))).toBe(true);
  });

  it('refuses a handler that reads, calls or computes anything', () => {
    const refused = [
      '(ctx) => ({ id: ctx.params.id })',
      '() => ({ status })',
      '() => ({ status: status })',
      '() => ({ at: Date.now() })',
      '() => ({ ...{ a: 1 } })',
      "() => ({ ['key']: 1 })",
      '() => `text`',
      '() => ({ value: undefined })',
      '() => ({ value: void 0 })',
      '() => 1n',
      '() => 0x10',
      '() => 1_000',
      '() => ({ a: 1 + 1 })',
      "async () => ({ status: 'ok' })",
      '(a = 1) => ({ a: 1 })',
      '({ a }) => ({ b: 1 })',
      '(...rest) => 1',
      "() => { const value = { status: 'ok' }; return value; }",
      "() => new Response('ok')",
      '() => /ok/',
    ];
    for (const source of refused) expect([source, answersLiteral(fromSource(source))]).toEqual([source, false]);
    const notSources: unknown[] = [
      function* generator() {
        yield 1;
      },
      Math.max,
      (() => ({ ok: true })).bind(null),
      { status: 'ok' },
      undefined,
    ];
    for (const handler of notSources) expect(answersLiteral(handler)).toBe(false);
  });

  it('refuses an object key a getter or a method declares', () => {
    expect(answersLiteral(fromSource('() => ({ get status() { return "ok"; } })'))).toBe(false);
    expect(answersLiteral(fromSource('() => ({ status() { return "ok"; } })'))).toBe(false);
  });

  it('refuses a source with a comment, a label, a statement besides the return, or a return its line ends', () => {
    expect(answersLiteral(fromSource('() => /* note */ ({ status: "ok" })'))).toBe(false);
    expect(answersLiteral(fromSource('() => { status: "ok" }'))).toBe(false);
    expect(answersLiteral(fromSource('() => { foo(); return 1; }'))).toBe(false);
    // `return` then a line break returns undefined.
    expect(answersLiteral(fromSource('function f() { return\n { a: 1 } }'))).toBe(false);
    expect(answersLiteral(fromSource('function f() { return\n1 }'))).toBe(false);
  });
});
