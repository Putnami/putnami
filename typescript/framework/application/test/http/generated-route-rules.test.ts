/**
 * The rules for the request path, held on the code the build emits for the
 * reference application (the golden files, in bare, matched and with the
 * async context off): a request-path line builds no function and no literal,
 * and uses no spread, map, filter, Object.entries, async, try/finally,
 * optional chaining or iterator loop, unless the statement it belongs to is
 * preceded by a comment that starts with `exception:` and names the reason.
 */

import { describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { buildRoutes } from './generated-routes/build-routes';
import { CONFIGS, type ReferenceConfig } from './generated-routes/reference-app';

const GOLDEN = join(import.meta.dir, 'generated-routes');
const GOLDENS = ['bare', 'matched', 'off'] as const;

/**
 * A token that breaks a rule for the request path, and the rule it breaks. An
 * `exception:` comment names why a statement builds a function or a literal
 * per request; the other rules take no exception.
 */
const RULES: readonly { readonly rule: string; readonly token: RegExp; readonly exemptible: boolean }[] = [
  { rule: 'no function built per request', token: /=>|\bfunction\b|\.bind\(/, exemptible: true },
  {
    rule: 'no literal built per request',
    // An object or array literal where a value goes, an empty one anywhere, a template, or an object built with `new`.
    token: /(?:[=(,:?]|\breturn)\s*[{[]|\{\s*\}|\[\s*\]|`|\bnew\s|Object\.create\(/,
    exemptible: true,
  },
  { rule: 'no rest or spread arguments', token: /\.\.\./, exemptible: false },
  {
    rule: 'no Object.entries, map or filter',
    token: /Object\.entries\(|\.map\(|\.filter\(|\.forEach\(/,
    exemptible: false,
  },
  { rule: 'no async function', token: /\basync\b|\bawait\b/, exemptible: false },
  { rule: 'no try/finally', token: /\bfinally\b/, exemptible: false },
  { rule: 'no optional chaining', token: /\?\.(?!\d)/, exemptible: false },
  { rule: 'indexed loops', token: /\bfor\s*\(\s*(?:const|let|var)\s+[\w$]+\s+(?:of|in)\b/, exemptible: false },
];

/** The code of `text`, its trailing comment and string literals set aside. */
function codeOf(text: string): string {
  return text.replace(/"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'/g, '""').replace(/\s\/\/ .*$/, '');
}

/** Whether `text` is a comment line that names an exception. */
const namesException = (text: string): boolean => /^\s*\/\/ exception: \S/.test(text);

/**
 * The request-path lines of a generated module, by index: the bodies of the
 * route functions the factory declares, and of the input checks they call.
 * The factory's own lines, and the lines of a check's `create`, run once, at start.
 */
function requestPathLines(lines: readonly string[]): number[] {
  const found: number[] = [];
  let inFunction = false;
  let checkEnd: string | undefined;
  for (let i = 0; i < lines.length; i++) {
    const text = lines[i];
    if (checkEnd !== undefined) {
      if (text === checkEnd) checkEnd = undefined;
      else found.push(i);
      continue;
    }
    const check = /^(\s*)return function acceptedInput\(/.exec(text);
    if (check !== null) {
      checkEnd = `${check[1]}};`;
      continue;
    }
    if (inFunction) {
      if (text === '  }') inFunction = false;
      else found.push(i);
      continue;
    }
    if (/^ {2}function [\w$]+\(/.test(text)) {
      // A signature written over several lines ends with its `{`.
      while (!lines[i].endsWith('{')) i++;
      inFunction = true;
    }
  }
  return found;
}

/**
 * Whether the statement holding line `i` names its exception: the line itself
 * carries an `exception:` comment, or the comment line before the statement's
 * first line does (a statement goes on over the lines that end with `(` or `,`).
 */
function exempt(lines: readonly string[], i: number): boolean {
  if (/\/\/ exception: \S/.test(lines[i])) return true;
  let start = i;
  while (start > 0 && /[(,]$/.test(lines[start - 1].trimEnd())) start--;
  return start > 0 && namesException(lines[start - 1]);
}

/** Each request-path line of `code` that breaks a rule without naming its exception. */
function breaches(code: string): string[] {
  const lines = code.split('\n');
  const out: string[] = [];
  for (const i of requestPathLines(lines)) {
    const code = codeOf(lines[i]);
    for (const { rule, token, exemptible } of RULES) {
      if (token.test(code) && !(exemptible && exempt(lines, i))) out.push(`${i + 1}: ${rule}: ${lines[i].trim()}`);
    }
  }
  return out;
}

describe('the rules for the request path', () => {
  specTest(
    'the emitted route code breaks a rule for the request path only where it names its exception',
    {
      feature: 'typescript/generated-routes-default',
      requirement: 'path-rules',
      check: 'the-emitted-code-follows-the-rules-for-the-path',
    },
    async () => {
      for (const config of GOLDENS) {
        const code = readFileSync(join(GOLDEN, `${config}.routes.gen.ts`), 'utf8');
        expect({ config, breaches: breaches(code) }).toEqual({ config, breaches: [] });
        // The rules read the route functions and the checks: a module with none would pass them all.
        expect(requestPathLines(code.split('\n')).length).toBeGreaterThan(1000);
      }
      // Every reference configuration, beyond the golden files: each emits its own branches.
      for (const config of Object.keys(CONFIGS) as ReferenceConfig[]) {
        const { code } = await buildRoutes(config);
        expect({ config, breaches: breaches(code) }).toEqual({ config, breaches: [] });
      }
    },
  );

  specTest(
    'a request-path line that breaks a rule fails the check, and one that names its exception does not',
    {
      feature: 'typescript/generated-routes-default',
      requirement: 'path-rules',
      check: 'the-emitted-code-follows-the-rules-for-the-path',
    },
    () => {
      const route = (body: string[]) =>
        [
          'export function createRoutes(rt) {',
          '  const R0 = rt.route();',
          '  function GET_x(req) {',
          ...body,
          '  }',
        ].join('\n');
      expect(breaches(route(['    return value.then((settled) => settled);']))).toHaveLength(1);
      expect(breaches(route(['    const copy = { ...value };']))).toHaveLength(2);
      expect(breaches(route(['    for (const item of items) {', '    }']))).toHaveLength(1);
      expect(breaches(route(['    return req.headers?.get("Accept");']))).toHaveLength(1);
      // A literal where a value goes, multi-line or not, a template and a bound function are built per request.
      expect(breaches(route(['    return rt.answer(ctx, R0, { ok: true });']))).toHaveLength(1);
      expect(breaches(route(['    return {', '      ok: true,', '    };']))).toHaveLength(1);
      expect(breaches(route(['    const pair = [a, b];']))).toHaveLength(1);
      expect(breaches(route(['    const text = `${a}`;']))).toHaveLength(1);
      expect(breaches(route(['    return value.then(rt.answer.bind(rt));']))).toHaveLength(1);
      // Blocks, index reads and calls are not literals.
      expect(
        breaches(
          route([
            '    if (p0) {',
            '    }',
            '    try {',
            '      o0["id"] = values[0];',
            '    } catch (error) {',
            '    }',
          ]),
        ),
      ).toEqual([]);
      // An exception names why a statement builds a function, never a spread or optional chaining in it.
      expect(
        breaches(
          route([
            '    // exception: the reason',
            '    return value.then(',
            '      (settled) => f(...settled),',
            '    );',
          ]),
        ),
      ).toHaveLength(1);
      expect(
        breaches(
          route([
            '    // exception: the reason',
            '    return value.then(',
            '      (settled) => settled,',
            '      (error) => error,',
            '    );',
          ]),
        ),
      ).toEqual([]);
      expect(breaches(route(['    const o0 = {}; // exception: the checked value']))).toEqual([]);
      // The factory's own lines run once, at start.
      expect(breaches(['export function createRoutes(rt) {', '  const A = [];', '}'].join('\n'))).toEqual([]);
      // A string or a trailing comment is not code.
      expect(breaches(route(['    return rt.answer(ctx, "=> {}"); // a comment => {}']))).toEqual([]);
    },
  );
});
