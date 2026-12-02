/**
 * The types of CSS imports. A CSS Module's default export holds its class names: the client
 * build compiles the module and the server adopts the same names (see `adoptCssModule`). It is
 * typed loosely so `styles.title` compiles under `noPropertyAccessFromIndexSignature`, which a
 * Putnami workspace sets. A plain `.css` import exports nothing. The CSS Module declaration
 * comes first: TypeScript applies the first pattern a specifier matches.
 *
 * This file is a script, not a module: it imports and exports nothing, so its declarations are
 * global. Declaration emit writes it as `css-imports.d.ts`, and each entry references it with
 * `preserve="true"`, so the published entry declarations keep the reference and a project that
 * imports the package sees the declarations.
 */
declare module '*.module.css' {
  // biome-ignore lint/suspicious/noExplicitAny: a CSS Module's class names are known only to the bundler.
  const classNames: any;
  export default classNames;
}

declare module '*.css' {}
