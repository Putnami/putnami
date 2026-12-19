import { GeneratorHelper, joinPath, relativePath, getProjectRoot, toPosixPath } from '@putnami/utils';
import { type IslandStrategy, isIslandComponent } from '../../client/island/island-types';
import { buildEntrypoint, type CompilationResult } from './build';
import type { ReactVendor } from './client-build.worker';
import { type PublicSettings, publicSettingsDefine } from './public-settings';

/**
 * Load a `*.island.tsx` module at build time and return its hydration strategy.
 * Defaults to `load` when the module can't be introspected.
 */
export async function detectIslandStrategy(absFilePath: string): Promise<IslandStrategy> {
  try {
    const mod = (await import(absFilePath)) as Record<string, unknown>;
    const def = mod['default'];
    if (isIslandComponent(def)) {
      return def.__island.strategy;
    }
  } catch {
    // Unresolvable / throwing module → assume the default strategy.
  }
  return 'load';
}

interface IslandEntry {
  file: string;
  id: string;
  relativeGenDir: string;
}

/**
 * Generates the client-side islands entry: a single module that scans the page
 * for island markers and lazily hydrates each present island. Each island is a
 * dynamic import, so unused islands never reach the browser.
 */
export class IslandClientGenerator {
  private islands: IslandEntry[] = [];
  /** Whether the application serves locales; left unknown, the islands bundle keeps the locale code. */
  localized?: boolean;
  /** The React file the islands bundle imports React from; absent, the bundle holds React itself. */
  reactVendor?: ReactVendor;
  /** The application's public settings, which the bundle inlines (see `public-settings.ts`). */
  publicSettings: PublicSettings = {};

  constructor(
    private islandsEntryPath: string,
    private relativeGenDir = 'src/app',
  ) {}

  add(file: string, id: string, relativeGenDir?: string): void {
    this.islands.push({ file, id, relativeGenDir: relativeGenDir ?? this.relativeGenDir });
  }

  get count(): number {
    return this.islands.length;
  }

  write(): void {
    const generator = new GeneratorHelper(this.islandsEntryPath);
    generator
      .appendHead(
        `// generated islands entry exploring '${toPosixPath(relativePath(getProjectRoot(), this.relativeGenDir))}'`,
      )
      .appendHead(`import { runIslands } from '@putnami/web';`);

    generator.append('runIslands({');
    for (const island of this.islands) {
      const lazyImport = generator.getLazyImport(joinPath(island.relativeGenDir, island.file));
      generator.append(`  ${JSON.stringify(island.id)}: ${lazyImport},`);
    }
    generator.append('});');

    generator.write();
  }

  build(): Promise<CompilationResult[]> {
    return buildEntrypoint(
      this.islandsEntryPath,
      'islands.js',
      'react-islands',
      this.localized,
      this.reactVendor,
      publicSettingsDefine(this.publicSettings),
    );
  }
}
