import { afterEach, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  declaredFilePatterns,
  outsidePagesError,
  outsidePagesFolders,
  patternCoversFolder,
  undeclaredOutsideFolders,
  webResolutionError,
} from '../../src/ssr/outside-pages';

describe('pages folders outside the project', () => {
  const dirs: string[] = [];
  afterEach(() => {
    for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
  });

  function workspace(): string {
    const dir = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-outside-pages-')));
    dirs.push(dir);
    return dir;
  }

  it('lists only the folders outside the project, in the ../ form', () => {
    const folders = outsidePagesFolders('/ws/apps/web', ['/ws/apps/web/src/app', '/ws/src/app', '/ws/apps/web']);
    expect(folders).toEqual([{ path: '/ws/src/app', relativePath: '../../src/app' }]);
  });

  it('reads filePatterns from the extension layer alone, by its name or its path reference', () => {
    const config = {
      extensions: ['/typescript/extension', '@putnami/web'],
      options: {
        '@putnami/typescript': { filePatterns: ['../../a/**'] },
        '/typescript/extension': { filePatterns: ['../../b/**'] },
        '@putnami/typescript:build': { filePatterns: ['../../c/**'] },
        build: { filePatterns: ['../../d/**'] },
      },
    };
    expect(declaredFilePatterns(config)).toEqual(['../../a/**', '../../b/**']);
    expect(declaredFilePatterns(undefined)).toEqual([]);
  });

  it('counts a pattern that names the folder itself, whole', () => {
    expect(patternCoversFolder('../../src/app/**', '../../src/app')).toBe(true);
    expect(patternCoversFolder('git:../../src/app/**', '../../src/app')).toBe(true);
    expect(patternCoversFolder('../../src/app/**/*', '../../src/app')).toBe(true);
    // A folder above stops at a nested project root, which may hold the pages.
    expect(patternCoversFolder('../../src/**', '../../src/app')).toBe(false);
    expect(patternCoversFolder('../../src/app/*.tsx', '../../src/app')).toBe(false);
    expect(patternCoversFolder('!../../src/app/**', '../../src/app')).toBe(false);
    expect(patternCoversFolder('../../src/app2/**', '../../src/app')).toBe(false);
  });

  it('refuses an undeclared outside folder with the line that declares it', () => {
    const ws = workspace();
    const pages = join(ws, 'src', 'app');
    mkdirSync(pages, { recursive: true });
    const project = join(ws, 'apps', 'web');
    const folders = [{ path: pages, relativePath: '../../src/app' }];
    const commandLayer = { options: { build: { filePatterns: ['../../src/app/**'] } } };
    expect(undeclaredOutsideFolders(folders, commandLayer)).toEqual(folders);
    expect(outsidePagesError(ws, project, folders, commandLayer)).toContain(
      '"options": { "@putnami/typescript": { "filePatterns": ["../../src/app/**"] } }',
    );
    const declared = { options: { '@putnami/typescript': { filePatterns: ['../../src/app/**'] } } };
    expect(outsidePagesError(ws, project, folders, declared)).toBeUndefined();
  });

  it('refuses a folder outside the workspace, declared or not', () => {
    const ws = workspace();
    const elsewhere = workspace();
    const folders = [{ path: elsewhere, relativePath: '../../../elsewhere' }];
    const declared = { options: { '@putnami/typescript': { filePatterns: ['../../../elsewhere/**'] } } };
    expect(outsidePagesError(ws, join(ws, 'apps', 'web'), folders, declared)).toContain('lies outside the workspace');
  });

  it('names the page whose @putnami/web import resolves to another copy, or to none', () => {
    const ws = workspace();
    const project = join(ws, 'apps', 'web');
    const pages = join(ws, 'src', 'app');
    mkdirSync(join(pages, 'blog'), { recursive: true });
    writeFileSync(
      join(pages, 'blog', 'page.tsx'),
      "import { Link } from '@putnami/web';\nexport default () => null;\n",
    );
    const copy = (root: string) => {
      const dir = join(root, 'node_modules', '@putnami', 'web');
      mkdirSync(dir, { recursive: true });
      writeFileSync(join(dir, 'package.json'), JSON.stringify({ name: '@putnami/web' }));
      writeFileSync(join(dir, 'index.ts'), '');
      return join(dir, 'index.ts');
    };
    const projectEntry = copy(project);
    const folders = [{ path: pages, relativePath: '../../src/app' }];

    const none = webResolutionError(project, folders, (_, dir) => (dir === project ? projectEntry : undefined));
    expect(none).toContain(
      '../../src/app/blog/page.tsx imports @putnami/web, which does not resolve from ../../src/app',
    );

    const rootEntry = copy(ws);
    const other = webResolutionError(project, folders, (_, dir) => (dir === project ? projectEntry : rootEntry));
    expect(other).toContain(`resolves from ../../src/app to ${join(ws, 'node_modules', '@putnami', 'web')}`);

    expect(webResolutionError(project, folders, () => projectEntry)).toBeUndefined();
  });

  it('asks nothing of a folder whose pages do not import @putnami/web', () => {
    const ws = workspace();
    const pages = join(ws, 'src', 'app');
    mkdirSync(pages, { recursive: true });
    writeFileSync(join(pages, 'page.tsx'), 'export default () => null;\n');
    expect(
      webResolutionError(join(ws, 'apps', 'web'), [{ path: pages, relativePath: '../../src/app' }], () => undefined),
    ).toBeUndefined();
  });
});
