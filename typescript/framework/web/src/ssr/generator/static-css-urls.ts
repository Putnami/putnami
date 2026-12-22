import type { BunPlugin } from 'bun';

/**
 * Leaves an absolute `url()` of a stylesheet, such as
 * `url(/fonts/inter.woff2)`, as it is: it names a file the static folder
 * serves at that path, never a file of the bundle. Bun resolves it as a path
 * on disk otherwise, and the client build fails with `Could not resolve`. A
 * relative `url()` is still bundled, and an `@import` is still resolved.
 */
export function staticCssUrlsPlugin(): BunPlugin {
  return {
    name: 'putnami-static-css-urls',
    setup(build) {
      build.onResolve({ filter: /^\// }, (args) =>
        args.importer.endsWith('.css') && args.kind !== 'import-rule' ? { path: args.path, external: true } : undefined,
      );
    },
  };
}
