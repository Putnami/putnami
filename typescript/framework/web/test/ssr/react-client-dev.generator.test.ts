/**
 * The development entry the client generator writes under putnami-dev, and
 * the production entry it writes otherwise, on a real project tree.
 */
import { afterAll, afterEach, beforeEach, describe, expect, setDefaultTimeout } from 'bun:test';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join, relative } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { ReactClientGenerator, resolvesRefreshRuntime } from '../../src/ssr/generator/react-client.generator';

setDefaultTimeout(60_000);

const SPEC = { feature: 'typescript/web-application-delivery', requirement: 'dev-hot-update' } as const;
const roots: string[] = [];
let savedRoot: string | undefined;

beforeEach(() => {
  savedRoot = process.env['PUTNAMI_PROJECT_ROOT'];
});

afterEach(() => {
  if (savedRoot === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
  else process.env['PUTNAMI_PROJECT_ROOT'] = savedRoot;
});

afterAll(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

/** A project with a layout, a page, an error page and, when asked, a resolvable react-refresh. */
function makeProject(withRefresh: boolean): string {
  const project = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-web-dev-entry-')));
  roots.push(project);
  const app = join(project, 'src', 'app');
  mkdirSync(join(app, 'about'), { recursive: true });
  writeFileSync(join(app, 'layout.tsx'), 'export default function Layout() { return null; }\n');
  writeFileSync(join(app, 'page.tsx'), 'export default function Home() { return null; }\n');
  writeFileSync(join(app, 'about', 'page.tsx'), 'export default function About() { return null; }\n');
  writeFileSync(join(app, 'error.tsx'), 'export default function Failed() { return null; }\n');
  if (withRefresh) {
    const refresh = join(project, 'node_modules', 'react-refresh');
    mkdirSync(refresh, { recursive: true });
    writeFileSync(join(refresh, 'package.json'), JSON.stringify({ name: 'react-refresh', version: '0.18.0' }));
    writeFileSync(join(refresh, 'runtime.js'), 'module.exports = {};\n');
  }
  process.env['PUTNAMI_PROJECT_ROOT'] = project;
  return project;
}

function generate(project: string, dev: boolean): { entry: string; generator: ReactClientGenerator } {
  const app = join(project, 'src', 'app');
  const entryPath = join(project, '.gen', 'src', 'app', '.react-client.gen.tsx');
  const generator = new ReactClientGenerator(entryPath, 'src/app', app, dev);
  generator.addLayout('layout.tsx', { relativeGenDir: '../../../src/app', scannedDir: app });
  generator.addPage('page.tsx', { relativeGenDir: '../../../src/app', scannedDir: app });
  generator.addPage('about/page.tsx', { relativeGenDir: '../../../src/app', scannedDir: app });
  generator.addError('error.tsx', { relativeGenDir: '../../../src/app', scannedDir: app });
  generator.write();
  return { entry: readFileSync(entryPath, 'utf8'), generator };
}

describe('the development entry', () => {
  specTest(
    'accepts the hot updates of each route module and registers its component',
    { ...SPEC, check: 'a-dev-generation-writes-a-hot-entry-and-builds-no-client' },
    () => {
      const project = makeProject(true);
      const { entry, generator } = generate(project, true);
      expect(generator.refreshRuntime).toBe(true);
      expect(entry).toContain(`import * as __putnamiRefresh from 'react-refresh/runtime';`);
      expect(entry).toContain('const __putnamiHot = createHotRuntime(__putnamiRefresh);');
      expect(entry).toContain(
        `if (import.meta.hot.data.hydrated) location.reload(); else { import.meta.hot.data.hydrated = true; hydratePage('root', __putnamiHot.routes(routes)); }`,
      );
      for (const specifier of [
        '../../../src/app/layout',
        '../../../src/app/page',
        '../../../src/app/about/page',
        '../../../src/app/error',
      ]) {
        const literal = JSON.stringify(specifier);
        expect(entry).toContain(`import.meta.hot.accept(${literal}, (m) => __putnamiHot.update(${literal}, m));`);
      }
      expect(entry).toContain(
        `import('../../../src/app/page').then((m) => { __putnamiHot.register('../../../src/app/page', m);`,
      );
      expect(entry).toContain(`__putnamiHot.register('../../../src/app/error', `);

      // What putnami-dev serves the entry from, and what it replaces in each page.
      const dir = join(project, '.gen', 'putnami-dev');
      expect(JSON.parse(readFileSync(join(dir, 'client.json'), 'utf8'))).toEqual({
        html: 'client.html',
        replaces: '/hydrate.main.js',
      });
      expect(readFileSync(join(dir, 'client.html'), 'utf8')).toContain(
        '<script type="module" src="../src/app/.react-client.gen.tsx"></script>',
      );
    },
  );

  specTest(
    'reloads an edited page instead of refreshing it when react-refresh does not resolve from the project',
    { ...SPEC, check: 'a-dev-generation-writes-a-hot-entry-and-builds-no-client' },
    () => {
      const project = makeProject(false);
      expect(resolvesRefreshRuntime(project)).toBe(false);
      const { entry } = generate(project, true);
      expect(entry).not.toContain('react-refresh');
      expect(entry).toContain('const __putnamiHot = createHotRuntime(undefined);');
    },
  );
});

describe('the development entry of a pages folder in a workspace library', () => {
  specTest(
    "keys the hot updates of a library's pages on the package specifier the entry imports them by",
    { ...SPEC, check: 'a-library-page-is-hot-registered-under-its-package-specifier' },
    () => {
      // The application and a library beside it, linked into the application's
      // node_modules under its name, as a workspace install does.
      const project = makeProject(true);
      const library = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-web-dev-library-')));
      roots.push(library);
      const app = join(library, 'src', 'app');
      mkdirSync(join(app, 'about'), { recursive: true });
      writeFileSync(join(library, 'package.json'), JSON.stringify({ name: '@acme/shared' }));
      writeFileSync(join(app, 'layout.tsx'), 'export default function Layout() { return null; }\n');
      writeFileSync(join(app, 'page.tsx'), 'export default function Home() { return null; }\n');
      writeFileSync(join(app, 'about', 'page.tsx'), 'export default function About() { return null; }\n');
      writeFileSync(join(app, 'error.tsx'), 'export default function Failed() { return null; }\n');
      mkdirSync(join(project, 'node_modules', '@acme'), { recursive: true });
      symlinkSync(library, join(project, 'node_modules', '@acme', 'shared'), 'junction');

      const genDir = join(project, '.gen', '@external', 'library', 'src', 'app');
      const entryPath = join(genDir, '.react-client.gen.tsx');
      const relativeGenDir = relative(genDir, app);
      const generator = new ReactClientGenerator(entryPath, relativeGenDir, app, true);
      generator.addLayout('layout.tsx', { relativeGenDir, scannedDir: app });
      generator.addPage('page.tsx', { relativeGenDir, scannedDir: app });
      generator.addPage('about/page.tsx', { relativeGenDir, scannedDir: app });
      generator.addError('error.tsx', { relativeGenDir, scannedDir: app });
      generator.write();
      const entry = readFileSync(entryPath, 'utf8');

      for (const specifier of [
        '@acme/shared/src/app/layout',
        '@acme/shared/src/app/page',
        '@acme/shared/src/app/about/page',
        '@acme/shared/src/app/error',
      ]) {
        const literal = JSON.stringify(specifier);
        // The key a hot update arrives under is the specifier the module was imported by.
        expect(entry).toContain(`import.meta.hot.accept(${literal}, (m) => __putnamiHot.update(${literal}, m));`);
      }
      expect(entry).toContain(
        `import('@acme/shared/src/app/page').then((m) => { __putnamiHot.register('@acme/shared/src/app/page', m);`,
      );
      expect(entry).toContain(`from '@acme/shared/src/app/error';`);
      expect(entry).toContain(`__putnamiHot.register('@acme/shared/src/app/error', `);
      // No route module of the library is imported by a relative path.
      expect(entry).not.toMatch(/from '\.\.\/|import\('\.\.\/|accept\("\.\.\//);
    },
  );
});

describe('the production entry', () => {
  specTest(
    'carries no hot update code, and generation removes the development client',
    { ...SPEC, check: 'the-production-entry-carries-no-hot-update-code' },
    () => {
      const project = makeProject(true);
      generate(project, true);
      expect(existsSync(join(project, '.gen', 'putnami-dev'))).toBe(true);
      const { entry } = generate(project, false);
      expect(entry).not.toMatch(/__putnamiHot|import\.meta\.hot|react-refresh|@putnami\/web\/dev/);
      expect(entry).toContain(`hydratePage('root', routes);`);
      expect(entry).toContain(
        `lazy: () => import('../../../src/app/page').then((m) => { const d = m.default; return { element: createPageElement(d?.component ?? d)`,
      );
      expect(existsSync(join(project, '.gen', 'putnami-dev'))).toBe(false);
    },
  );
});
