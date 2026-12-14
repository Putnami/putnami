import { readFileSync } from 'node:fs';

/**
 * Bun's runtime gives an imported CSS Module no class names. In tests that
 * render a component without the generated server (which adopts the names the
 * client build wrote), a CSS Module exports each class it declares under its
 * own name, so rendered markup carries stable, readable class names; a plain
 * stylesheet exports nothing. The classes are those of every selector, a
 * `:global(...)` one included, in order of first appearance: the keys of the
 * module Bun's bundler builds (`css-modules.test.ts` holds them to it).
 */
export function classNames(css: string): string[] {
  const names = new Set<string>();
  const source = css.replace(/\/\*[\s\S]*?\*\//g, '');
  // Each prelude is the text between the previous `{`, `}` or `;` and the next `{`.
  for (const [, prelude = ''] of source.matchAll(/([^{};]*)\{/g)) {
    if (prelude.trim().startsWith('@')) continue;
    for (const [, name = ''] of prelude.matchAll(/\.(-?[_a-zA-Z][\w-]*)/g)) names.add(name);
  }
  return [...names];
}

Bun.plugin({
  name: 'putnami-dev-test-css',
  setup(build) {
    build.onLoad({ filter: /\.css$/ }, ({ path }) => ({
      exports: path.endsWith('.module.css')
        ? { default: Object.fromEntries(classNames(readFileSync(path, 'utf8')).map((name) => [name, name])) }
        : {},
      loader: 'object',
    }));
  },
});
