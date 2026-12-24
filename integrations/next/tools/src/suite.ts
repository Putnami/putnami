// The end-to-end suite at the root of the workspace: the adoption pointed its
// imports at the app, which goes at the end of the migration, so once the code
// has a copy in the project they name that copy.
import { existsSync, readFileSync } from 'node:fs';
import { join, posix } from 'node:path';
import { insideApp, isSource, walkFiles } from './core/files';
import { rewriteImports } from './migrate';

/** The files of the root that import the app's code, with their new text, and
 * the paths into the app left to edit by hand. A package of the workspace, a
 * folder with its own package.json, is no part of the suite. */
export function followSuite(
  root: string,
  app: string,
  project: string,
  resolve: (from: string, specifier: string) => string | null,
  placeOf: (path: string) => string,
  methodsOf: (path: string) => string[],
): { files: Map<string, string>; notes: string[] } {
  const files = new Map<string, string>();
  const notes: string[] = [];
  if (app === '.') return { files, notes };
  const packaged = new Map<string, boolean>();
  const ofPackage = (dir: string): boolean => {
    if (dir === '.') return false;
    const known = packaged.get(dir);
    if (known !== undefined) return known;
    const found = existsSync(join(root, dir, 'package.json')) || ofPackage(posix.dirname(dir));
    packaged.set(dir, found);
    return found;
  };
  for (const path of walkFiles(root, '.')) {
    if (!isSource(path) || insideApp(app, path) || insideApp(project, path) || ofPackage(posix.dirname(path))) continue;
    const text = readFileSync(join(root, path), 'utf8');
    if (!text.includes(app)) continue;
    const after = rewriteImports(
      path,
      path,
      text,
      (from, specifier) => {
        const found = specifier.startsWith('.') ? resolve(from, specifier) : null;
        return found && insideApp(app, found) ? found : null;
      },
      placeOf,
      () => null,
      (n) => notes.push(n),
      methodsOf,
    );
    if (after !== text) files.set(path, after);
    const lines = after.split('\n').flatMap((line, i) => (line.includes(`${app}/`) ? [i + 1] : []));
    if (lines.length)
      notes.push(
        `${path}: names the Next.js app at line${lines.length > 1 ? 's' : ''} ${lines.join(', ')}: point ${lines.length > 1 ? 'them' : 'it'} at ${project} before ${app} goes`,
      );
  }
  return { files, notes };
}
