import { realpathSync } from 'node:fs';
import { basename, dirname, join, relative, resolve } from 'node:path';

/**
 * The canonical form of `path`: absolute, with every symbolic link of its
 * existing part resolved, and the part that does not exist yet appended as
 * written. The project root keeps the path the user typed, while Bun reports
 * module paths in their resolved form: on macOS `/var` is a link to
 * `/private/var`, so the two forms of one file differ.
 */
export function canonicalPath(path: string): string {
  const absolute = resolve(path);
  const missing: string[] = [];
  let existing = absolute;
  for (;;) {
    try {
      return join(realpathSync.native(existing), ...missing.reverse());
    } catch {
      const parent = dirname(existing);
      if (parent === existing) return absolute;
      missing.push(basename(existing));
      existing = parent;
    }
  }
}

/** The path from `from` to `to`, computed between their canonical forms. */
export function canonicalRelativePath(from: string, to: string): string {
  return relative(canonicalPath(from), canonicalPath(to));
}
