import { existsSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';

const PACKAGE_NAME = '@putnami/web';

/** The bin of this package that runs the client build in a Bun process of its own. */
export const CLIENT_BUILD_BIN = 'putnami-web-client-build';

/** The `@putnami/web` package a module belongs to. */
export interface WebPackage {
  /** The package directory: `typescript/framework/web` in this repository, `node_modules/@putnami/web` once installed. */
  root: string;
  /** The client build program the package ships: its `putnami-web-client-build` bin, `.ts` in the source, `.js` once published. */
  clientBuildWorker: string;
}

/**
 * The `@putnami/web` package that holds `from`: the nearest directory at or
 * above it whose package.json is named `@putnami/web`. It holds both the source
 * module and the bundle the npm package job emits, wherever that bundle puts the
 * module (a bin or a chunk at the package root).
 */
export function findWebPackage(from: string): WebPackage {
  let dir = resolve(from);
  for (;;) {
    const manifestPath = join(dir, 'package.json');
    if (existsSync(manifestPath)) {
      const manifest = JSON.parse(readFileSync(manifestPath, 'utf8')) as {
        name?: string;
        bin?: Record<string, string> | string;
      };
      if (manifest.name === PACKAGE_NAME) {
        const bin = typeof manifest.bin === 'object' ? manifest.bin[CLIENT_BUILD_BIN] : undefined;
        if (!bin) {
          throw new Error(`${manifestPath} declares no ${CLIENT_BUILD_BIN} bin: the client build cannot run`);
        }
        return { root: dir, clientBuildWorker: join(dir, bin) };
      }
    }
    const parent = dirname(dir);
    if (parent === dir) {
      throw new Error(`no package.json of ${PACKAGE_NAME} holds ${from}`);
    }
    dir = parent;
  }
}
