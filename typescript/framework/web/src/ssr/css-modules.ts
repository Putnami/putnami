/**
 * Server-side CSS Modules.
 *
 * Bun derives a CSS Module's class names from the module's path relative to
 * the directory the bundler runs from, and the Bun runtime gives an imported
 * CSS Module no class names at all. The server of an application therefore
 * cannot rely on its own import of a CSS Module: depending on how it was
 * started or bundled, the names differ from the browser's, and hydration does
 * not match. The generated server module imports every CSS Module the client
 * bundle holds before any route module and gives it the class names the
 * client build wrote, in place: each route module that imports it then reads
 * the browser's names, whatever bundles or runs the server. It runs once, when
 * the application loads; a request does no styling work.
 */
export function adoptCssModule(module: unknown, classNames: Readonly<Record<string, string>>): void {
  if (module === null || typeof module !== 'object') return;
  const target = module as Record<string, string>;
  for (const key of Object.keys(target)) {
    if (!(key in classNames)) delete target[key];
  }
  Object.assign(target, classNames);
}
