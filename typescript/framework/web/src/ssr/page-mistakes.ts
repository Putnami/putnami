import {
  exportedNames,
  findMisnamedRouteFiles,
  type MisnamedRouteFile,
  misnamedRouteFileMistake,
} from '@putnami/application';
import { type FrameworkMistake, FrameworkMistakeException, frameworkDocs } from '@putnami/runtime';
import { readdirSync } from 'node:fs';
import { getBaseName, getDirectoryName, getProjectRoot, joinPath } from '@putnami/utils';

/**
 * The React route files a misnamed file is read against. `error.tsx` is left
 * out: an `error.ts` helper next to a page is common and is no route file.
 */
const REACT_ROUTE_FILES = ['page.tsx', 'layout.tsx', 'not-found.tsx', 'loader.ts', 'action.ts'] as const;

/** The route files that live only beside a page: the router reads them from a page's folder. */
const PAGE_COMPANIONS = new Set(['loader.ts', 'action.ts']);

/** The exports that make a module a React route file. */
const ROUTE_EXPORTS: ReadonlySet<string> = new Set(['default', 'page', 'layout', 'notFound', 'loader', 'action']);

/**
 * The misnamed React route files of the scanned roots, as one mistake a
 * generation warns once, or `undefined` when there is none. A candidate is a
 * route file the router skips that exports `default`, `page`, `layout`,
 * `notFound`, `loader` or `action`: a page, layout or not-found file with
 * another extension (`page.ts`) in a folder without that route file, a loader
 * or action file with another extension (`loader.tsx`) beside a `page.tsx`,
 * and a path parameter written as a file (`[id].tsx`). A name in another case
 * is left alone (`Page.tsx` can be a component), and so is a module exporting
 * none of those names. Exports are parsed, never run. A hint, never a failure.
 */
export function misnamedReactRouteFiles(scanPaths: readonly string[]): FrameworkMistake | undefined {
  const root = getProjectRoot();
  const misnamed = scanPaths.flatMap((scanPath) =>
    findMisnamedRouteFiles(scanPath, REACT_ROUTE_FILES, 'page.tsx', { caseSensitive: true }).filter((candidate) => {
      const expected = joinPath(root, candidate.expected);
      if (listsExactly(expected)) return false;
      if (
        PAGE_COMPANIONS.has(getBaseName(expected)) &&
        !listsExactly(joinPath(getDirectoryName(expected), 'page.tsx'))
      ) {
        return false;
      }
      return (exportedNames(joinPath(root, candidate.file)) ?? []).some((name) => ROUTE_EXPORTS.has(name));
    }),
  );
  return misnamed.length > 0 ? misnamedRouteFileMistake('react', misnamed as [MisnamedRouteFile]) : undefined;
}

/** Whether a file exists under exactly this name: on a case-insensitive file system `Page.tsx` makes `page.tsx` exist. */
function listsExactly(absolutePath: string): boolean {
  try {
    return readdirSync(getDirectoryName(absolutePath)).includes(getBaseName(absolutePath));
  } catch {
    return false;
  }
}

/**
 * Raised when a page module exports neither a default nor a `page` component:
 * React would otherwise fail the render with an anonymous "element type is
 * invalid" error.
 */
export class PageWithoutExportError extends FrameworkMistakeException {
  constructor(
    readonly where: string,
    readonly namedExports: readonly string[],
    file?: string,
  ) {
    const candidates = namedExports.filter((name) => /^[A-Z]/.test(name));
    const mistake: FrameworkMistake = {
      code: 'web.page-without-export',
      message: `${where} exports no page component (no default export and no \`page\` export)${
        namedExports.length > 0 ? `; it exports ${namedExports.join(', ')}` : ''
      }`,
      fix:
        candidates.length > 0
          ? `export the component as the default export: \`export default ${candidates[0]};\`, or \`export default page(${candidates[0]})\``
          : 'add `export default page(Component)` or `export default function Page() { … }` to the page module',
      docs: frameworkDocs('react-routing', 'route-files'),
      ...(file ? { file } : {}),
    };
    super(mistake);
    this.name = 'PageWithoutExportError';
  }
}

/** The named exports of a page module that has no page component, or `undefined` when it has one. */
export function missingPageExport(mod: Record<string, unknown>): string[] | undefined {
  if (mod['default'] != null || mod['page'] != null) return undefined;
  return Object.keys(mod).filter((name) => name !== 'default' && name !== '__esModule');
}

/**
 * Fails generation on a page module that exports no component. A module that
 * fails to import is left to the build, which reports its own error.
 */
export async function assertPageExport(absFilePath: string, displayPath: string): Promise<void> {
  let mod: Record<string, unknown>;
  try {
    mod = (await import(absFilePath)) as Record<string, unknown>;
  } catch {
    return;
  }
  const exported = missingPageExport(mod);
  if (exported) throw new PageWithoutExportError(displayPath, exported, displayPath);
}
