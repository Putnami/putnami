/** Drops comments, so a class a comment names is not taken for a selector. */
function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '');
}

/**
 * The class names a CSS Module declares, in order of first appearance: each `.name` in
 * the prelude of a rule, as written, a `:global(...)` one included. A declaration block
 * is skipped, so a number such as `0.5rem` is never read as a class.
 */
export function cssModuleClassNames(css: string): string[] {
  const names = new Set<string>();
  // Each prelude is the text between the previous `{`, `}` or `;` and the next `{`.
  for (const [, prelude = ''] of stripComments(css).matchAll(/([^{};]*)\{/g)) {
    if (prelude.trim().startsWith('@')) continue;
    for (const [, name = ''] of prelude.matchAll(/\.(-?[_a-zA-Z][\w-]*)/g)) names.add(name);
  }
  return [...names];
}

/**
 * The class names a CSS Module owns: those of `cssModuleClassNames` less the ones its
 * `:global(...)` selectors name, which stay as written in the markup that carries them
 * (the HTML a markdown renderer injects). Bun's CSS Modules export each owned class under
 * the name it has in the source, so these are the keys of the module's default export.
 */
export function cssModuleLocalClassNames(css: string): string[] {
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
  return cssModuleClassNames(local + css.slice(index));
}

/**
 * The names of the `@keyframes` a CSS Module declares, vendor-prefixed or not, nested in an
 * at-rule or not, in order of first appearance. Bun's CSS Modules export each one under the name it has in
 * the source, beside the classes the module owns.
 */
export function cssModuleKeyframeNames(css: string): string[] {
  const names = new Set<string>();
  for (const [, name = ''] of stripComments(css).matchAll(/@(?:-[a-z]+-)?keyframes\s+(-?[_a-zA-Z][\w-]*)/g))
    names.add(name);
  return [...names];
}

/**
 * What the test runtime exports for the CSS Module at `path`: each class it owns and each
 * keyframes name mapped to itself. The names of the package carry its `pui-<component>`
 * prefix, so they are unique and markup carries readable, stable names.
 */
export function cssModuleExports(path: string, css: string): Record<string, string> {
  if (/\bcomposes\s*:/.test(stripComments(css))) {
    throw new Error(
      `${path}: the test runtime does not resolve \`composes\`; add the classes in the component instead`,
    );
  }
  const names = [...cssModuleLocalClassNames(css), ...cssModuleKeyframeNames(css)];
  return Object.fromEntries(names.map((name) => [name, name]));
}
