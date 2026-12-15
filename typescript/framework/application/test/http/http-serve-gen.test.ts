import { mkdtemp, mkdir, readFile, realpath, rm, symlink, writeFile } from 'node:fs/promises';
import { realpathSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { generateServeFiles } from '../../src/http/http-serve-gen';

describe('generateServeFiles', () => {
  let projectRoot: string;
  let previousRoot: string | undefined;

  beforeEach(async () => {
    projectRoot = await mkdtemp(join(tmpdir(), 'serve-gen-'));
    previousRoot = process.env.PUTNAMI_PROJECT_ROOT;
    process.env.PUTNAMI_PROJECT_ROOT = projectRoot;
  });

  afterEach(async () => {
    if (previousRoot === undefined) {
      delete process.env.PUTNAMI_PROJECT_ROOT;
    } else {
      process.env.PUTNAMI_PROJECT_ROOT = previousRoot;
    }
    await rm(projectRoot, { recursive: true, force: true });
  });

  it('generates a serve entrypoint that routes through bootstrapServe', async () => {
    await mkdir(join(projectRoot, 'src'), { recursive: true });
    await writeFile(join(projectRoot, 'src', 'main.ts'), 'export const app = () => ({});');
    // No ./serve export and no checked-in src/serve.ts → generation path.
    await writeFile(join(projectRoot, 'package.json'), JSON.stringify({ name: 'demo', main: 'src/main.ts' }));

    const result = generateServeFiles();

    const servePath = result.exports?.['./serve'];
    expect(servePath).toBeDefined();
    const contents = await readFile(servePath as string, 'utf-8');

    expect(contents).toContain("import { bootstrapServe } from '@putnami/application';");
    expect(contents).toContain('await bootstrapServe(app);');
    // The bare start() escape hatch must be gone so failures can't reach Bun's
    // default multi-line printer.
    expect(contents).not.toContain('app().start()');
  });
});

describe('the ./serve export keeps the package root', () => {
  const keepsRoot = {
    feature: 'typescript/serve-export',
    requirement: 'serve-export-keeps-package-root',
  } as const;
  const onlyApplications = {
    feature: 'typescript/serve-export',
    requirement: 'serve-export-only-for-applications',
  } as const;
  let workspace: string;
  let previousRoot: string | undefined;

  beforeEach(async () => {
    // The resolver answers with real paths: on macOS the temp dir is behind a symlink.
    workspace = await realpath(await mkdtemp(join(tmpdir(), 'serve-gen-root-')));
    previousRoot = process.env.PUTNAMI_PROJECT_ROOT;
  });

  afterEach(async () => {
    if (previousRoot === undefined) {
      delete process.env.PUTNAMI_PROJECT_ROOT;
    } else {
      process.env.PUTNAMI_PROJECT_ROOT = previousRoot;
    }
    await rm(workspace, { recursive: true, force: true });
  });

  /** A project at <workspace>/<dir>, linked as `name` into a consumer's node_modules; returns the consumer. */
  async function linkedProject(dir: string, name: string, packageJson: object, files: Record<string, string>) {
    const projectRoot = join(workspace, dir);
    for (const [path, contents] of Object.entries(files)) {
      await mkdir(join(projectRoot, path, '..'), { recursive: true });
      await writeFile(join(projectRoot, path), contents);
    }
    await writeFile(join(projectRoot, 'package.json'), JSON.stringify({ name, ...packageJson }));
    const consumer = join(workspace, 'consumer');
    const link = join(consumer, 'node_modules', ...name.split('/'));
    await mkdir(join(link, '..'), { recursive: true });
    await symlink(projectRoot, link, 'dir');
    process.env.PUTNAMI_PROJECT_ROOT = projectRoot;
    return { projectRoot, consumer };
  }

  specTest(
    'an application keeps its package root beside the ./serve export it gets',
    { ...keepsRoot, check: 'an-application-keeps-its-package-root-beside-its-serve-export' },
    async () => {
      const { projectRoot, consumer } = await linkedProject(
        'apps/demo',
        '@conduit/demo',
        { main: 'src/main.ts' },
        { 'src/main.ts': 'export const app = () => ({});\n' },
      );

      const result = generateServeFiles();

      expect(result.exports?.['./serve']).toBe(join(projectRoot, '.gen', 'src', 'serve.ts'));
      const written = JSON.parse(await readFile(join(projectRoot, 'package.json'), 'utf-8'));
      expect(written.exports).toEqual({ '.': './src/main.ts', './serve': { default: './.gen/src/serve.ts' } });
      // The resolver may answer through the consumer's link: compare real paths.
      expect(realpathSync(Bun.resolveSync('@conduit/demo', consumer))).toBe(join(projectRoot, 'src', 'main.ts'));
    },
  );

  specTest(
    'a main without its extension, or naming a directory, keeps the file it resolved to',
    { ...keepsRoot, check: 'a-main-without-extension-or-naming-a-directory-keeps-its-file' },
    async () => {
      const bare = await linkedProject(
        'apps/bare',
        '@conduit/bare',
        { main: 'src/main' },
        { 'src/main.ts': 'export const app = () => ({});\n' },
      );
      generateServeFiles();
      const bareExports = JSON.parse(await readFile(join(bare.projectRoot, 'package.json'), 'utf-8')).exports;
      expect(bareExports['.']).toBe('./src/main.ts');
      expect(realpathSync(Bun.resolveSync('@conduit/bare', bare.consumer))).toBe(
        join(bare.projectRoot, 'src', 'main.ts'),
      );

      const directory = await linkedProject(
        'apps/directory',
        '@conduit/directory',
        { main: 'src' },
        { 'src/index.ts': 'export const app = () => ({});\n' },
      );
      generateServeFiles();
      const directoryExports = JSON.parse(await readFile(join(directory.projectRoot, 'package.json'), 'utf-8')).exports;
      expect(directoryExports['.']).toBe('./src/index.ts');
      expect(realpathSync(Bun.resolveSync('@conduit/directory', directory.consumer))).toBe(
        join(directory.projectRoot, 'src', 'index.ts'),
      );
    },
  );

  specTest(
    'a package.json whose putnami section is null is an application',
    { ...onlyApplications, check: 'a-null-putnami-section-is-an-application' },
    async () => {
      const { projectRoot } = await linkedProject(
        'apps/null-section',
        '@conduit/null-section',
        { main: 'src/main.ts', putnami: null },
        { 'src/main.ts': 'export const app = () => ({});\n' },
      );

      expect(generateServeFiles().exports?.['./serve']).toBe(join(projectRoot, '.gen', 'src', 'serve.ts'));
    },
  );

  specTest(
    'a conditions exports map becomes the root entry beside ./serve',
    { ...keepsRoot, check: 'a-conditions-exports-map-becomes-the-root-entry' },
    async () => {
      const { projectRoot, consumer } = await linkedProject(
        'apps/conditions',
        '@conduit/conditions',
        { exports: { default: './src/main.ts' } },
        { 'src/main.ts': 'export const app = () => ({});\n' },
      );

      generateServeFiles();

      const written = JSON.parse(await readFile(join(projectRoot, 'package.json'), 'utf-8'));
      expect(written.exports).toEqual({
        '.': { default: './src/main.ts' },
        './serve': { default: './.gen/src/serve.ts' },
      });
      expect(realpathSync(Bun.resolveSync('@conduit/conditions', consumer))).toBe(join(projectRoot, 'src', 'main.ts'));
    },
  );

  specTest(
    'a library declared in the putnami section of package.json gets no ./serve export',
    { ...onlyApplications, check: 'a-library-declared-in-package-json-gets-no-serve-export' },
    async () => {
      const packageJson = { main: 'src/index.ts', putnami: { type: 'library' } };
      const { projectRoot, consumer } = await linkedProject('libs/legacy', '@conduit/legacy', packageJson, {
        'src/index.ts': 'export const app = () => ({});\n',
      });

      expect(generateServeFiles()).toEqual({});

      const written = JSON.parse(await readFile(join(projectRoot, 'package.json'), 'utf-8'));
      expect(written).toEqual({ name: '@conduit/legacy', ...packageJson });
      expect(await Bun.file(join(projectRoot, '.gen', 'src', 'serve.ts')).exists()).toBe(false);
      expect(realpathSync(Bun.resolveSync('@conduit/legacy', consumer))).toBe(join(projectRoot, 'src', 'index.ts'));
    },
  );

  specTest(
    'a library gets no serve entrypoint and no ./serve export',
    { ...onlyApplications, check: 'a-library-gets-no-serve-export' },
    async () => {
      const packageJson = { main: 'src/index.ts' };
      const { projectRoot, consumer } = await linkedProject('libs/api', '@conduit/api', packageJson, {
        'src/index.ts': 'export const app = () => ({});\n',
        'putnami.json': JSON.stringify({ name: 'api', type: 'library', main: 'src/index.ts' }),
      });

      expect(generateServeFiles()).toEqual({});

      const written = JSON.parse(await readFile(join(projectRoot, 'package.json'), 'utf-8'));
      expect(written).toEqual({ name: '@conduit/api', ...packageJson });
      expect(await Bun.file(join(projectRoot, '.gen', 'src', 'serve.ts')).exists()).toBe(false);
      expect(realpathSync(Bun.resolveSync('@conduit/api', consumer))).toBe(join(projectRoot, 'src', 'index.ts'));
    },
  );
});
