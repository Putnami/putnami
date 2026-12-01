import { afterEach, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { canonicalPath, canonicalRelativePath } from '../../src/ssr/generator/canonical-path';

const roots: string[] = [];

/** A directory reached through a symbolic link: `link` names `real`. */
function linkedDirectory(): { real: string; link: string } {
  const root = realpathSync.native(mkdtempSync(join(tmpdir(), 'putnami-canonical-path-')));
  roots.push(root);
  const real = join(root, 'real');
  mkdirSync(join(real, 'src'), { recursive: true });
  writeFileSync(join(real, 'src', 'page.tsx'), '');
  const link = join(root, 'link');
  symlinkSync(real, link, 'junction');
  return { real, link };
}

afterEach(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

describe('canonicalPath', () => {
  it('resolves the symbolic links of an existing path', () => {
    const { real, link } = linkedDirectory();
    expect(canonicalPath(join(link, 'src', 'page.tsx'))).toBe(join(real, 'src', 'page.tsx'));
  });

  it('resolves the existing part of a path and appends the part that does not exist yet', () => {
    const { real, link } = linkedDirectory();
    expect(canonicalPath(join(link, '.gen', 'src', 'app'))).toBe(join(real, '.gen', 'src', 'app'));
  });
});

describe('canonicalRelativePath', () => {
  it('computes the same path from either form of a linked root', () => {
    const { real, link } = linkedDirectory();
    expect(canonicalRelativePath(link, join(real, 'src', 'page.tsx'))).toBe(join('src', 'page.tsx'));
    expect(canonicalRelativePath(real, join(link, 'src', 'page.tsx'))).toBe(join('src', 'page.tsx'));
    expect(canonicalRelativePath(join(link, '.gen', 'src'), join(real, 'src', 'page.tsx'))).toBe(
      join('..', '..', 'src', 'page.tsx'),
    );
  });
});

describe('canonicalPath edge cases', () => {
  it('resolves a relative path from the working directory', () => {
    expect(canonicalPath('.')).toBe(realpathSync.native(process.cwd()));
  });

  it('keeps a path whose only existing part is the root', () => {
    const path = join('/', 'putnami-canonical-path-missing', 'a', 'b');
    expect(canonicalPath(path)).toBe(join(realpathSync.native('/'), 'putnami-canonical-path-missing', 'a', 'b'));
  });

  it('keeps a dangling symbolic link as written under its resolved parent', () => {
    const { real, link } = linkedDirectory();
    symlinkSync(join(real, 'nowhere'), join(real, 'dangling'));
    expect(canonicalPath(join(link, 'dangling'))).toBe(join(real, 'dangling'));
  });
});
