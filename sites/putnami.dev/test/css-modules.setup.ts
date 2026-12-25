import { readFileSync } from 'node:fs';

/**
 * Bun's runtime gives an imported CSS Module no class names. In tests that
 * render a component without the generated server (which adopts the names the
 * client build wrote), a CSS Module exports each class it owns and each
 * keyframes name under its own name, so rendered markup carries stable,
 * readable class names; a plain stylesheet exports nothing. These are the keys
 * of the module Bun's bundler builds (`css-modules.test.ts` holds them to it).
 */
export function moduleKeys(css: string): string[] {
  return [...new Set([...classNames(css), ...keyframeNames(css)])];
}

/**
 * The classes a CSS Module owns: those of every selector less the ones a
 * `:global(...)` names, in order of first appearance.
 */
export function classNames(css: string): string[] {
  const names = new Set<string>();
  const source = withoutGlobals(css.replace(/\/\*[\s\S]*?\*\//g, ''));
  // Each prelude is the text between the previous `{`, `}` or `;` and the next `{`.
  for (const [, prelude = ''] of source.matchAll(/([^{};]*)\{/g)) {
    if (prelude.trim().startsWith('@')) continue;
    for (const [, name = ''] of prelude.matchAll(/\.(-?[_a-zA-Z][\w-]*)/g)) names.add(name);
  }
  return [...names];
}

/** The names of the `@keyframes` a CSS Module declares, vendor-prefixed or not, nested in an at-rule or not, in order of first appearance. */
function keyframeNames(css: string): string[] {
  const names = new Set<string>();
  const source = css.replace(/\/\*[\s\S]*?\*\//g, '');
  for (const [, name = ''] of source.matchAll(/@(?:-[a-z]+-)?keyframes\s+(-?[_a-zA-Z][\w-]*)/g)) names.add(name);
  return [...names];
}

/** `css` without its `:global(...)` selectors, their nested parentheses included. */
function withoutGlobals(css: string): string {
  let local = '';
  let index = 0;
  for (const match of css.matchAll(/:global\(/g)) {
    if (match.index < index) continue;
    local += css.slice(index, match.index);
    let depth = 1;
    let cursor = match.index + match[0].length;
    while (cursor < css.length && depth > 0) {
      if (css[cursor] === '(') depth++;
      if (css[cursor] === ')') depth--;
      cursor++;
    }
    index = cursor;
  }
  return local + css.slice(index);
}

Bun.plugin({
  name: 'putnami-dev-test-css',
  setup(build) {
    build.onLoad({ filter: /\.css$/ }, ({ path }) => ({
      exports: path.endsWith('.module.css')
        ? { default: Object.fromEntries(moduleKeys(readFileSync(path, 'utf8')).map((name) => [name, name])) }
        : {},
      loader: 'object',
    }));
  },
});
