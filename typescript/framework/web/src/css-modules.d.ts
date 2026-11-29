/**
 * The types of CSS imports. A CSS Module's default export holds its class names: the client
 * build compiles the module and the server adopts the same names (see `adoptCssModule`). It is
 * typed loosely so `styles.title` compiles under `noPropertyAccessFromIndexSignature`, which a
 * Putnami workspace sets. A plain `.css` import exports nothing. The CSS Module declaration
 * comes first: TypeScript applies the first pattern a specifier matches.
 */
declare module '*.module.css' {
  // biome-ignore lint/suspicious/noExplicitAny: a CSS Module's class names are known only to the bundler.
  const classNames: any;
  export default classNames;
}

declare module '*.css' {}
