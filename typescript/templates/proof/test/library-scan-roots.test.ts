/**
 * A project rendered from typescript-web-database whose api() routes, pages and
 * events() handlers live in a typescript-library project of the same workspace,
 * the way an application mounts the folders a library exports.
 *
 * The template's tsconfig sets "rootDir": ".", and build~types compiles the
 * generated loaders under .gen/. A loader that imported a library's file by a
 * relative path made tsc take that file as a source of the application, outside
 * its rootDir (TS6059), so `putnami build` failed. The loaders import such a
 * file through the library's package name, which resolves through node_modules
 * as the application's own import of the library does.
 */
import { afterAll, describe, expect } from 'bun:test';
import { readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  discoverTemplates,
  disposeProject,
  findWorkspaceRoot,
  linkDependency,
  linkDirectory,
  prepareProject,
  type RenderedProject,
  renderTemplate,
  runPreBuildHooks,
  type StepResult,
  writeBundledServeEntry,
  testVars,
  TYPESCRIPT_EXTENSION,
  typeCheck,
} from './harness';

const FEATURE = 'typescript/web-database-template';
const REQUIREMENT = 'a-library-scan-root-type-checks';
const LIBRARY = '@acme/shared';
const LIBRARY_PATH = 'libs/shared';
const TIMEOUT_MS = 600_000;

const proofDir = resolve(import.meta.dir, '..');
const root = findWorkspaceRoot(proofDir);
const templates = discoverTemplates(join(root, 'typescript', 'templates'), TYPESCRIPT_EXTENSION);

function template(name: string) {
  const found = templates.find((candidate) => candidate.name === name);
  if (!found) throw new Error(`no ${name} template under typescript/templates`);
  return found;
}

/** The library's entry point: the folders it exports, named the way a library names them. */
const LIBRARY_INDEX = `import { resolve } from 'node:path';

export const apiRoutes = resolve(import.meta.dir, 'api');
export const eventHandlers = resolve(import.meta.dir, 'events');
`;

const LIBRARY_FILES: Record<string, string> = {
  'src/index.ts': LIBRARY_INDEX,
  'src/api/items/get.ts': `import { endpoint } from '@putnami/application';

export default endpoint(() => ({ items: [] as string[] }));
`,
  'src/events/created.on.ts': `import { handler, topic } from '@putnami/events';

export const ItemCreated = topic('shared.item-created', { title: String });

export default handler(ItemCreated).handle(async () => {});
`,
  'src/app/layout.tsx': `import { layout, Outlet } from '@putnami/web';

export default layout().render(function SharedLayout() {
  return (
    <main>
      <Outlet />
    </main>
  );
});
`,
  'src/app/page.tsx': `import { page } from '@putnami/web';

export default page().render(function SharedPage() {
  return <h1>Shared</h1>;
});
`,
};

/** The application mounts the library's route and handler folders; its pages folder is the library's. */
const MAIN = `import { api, application, http, logger } from '@putnami/application';
import { events } from '@putnami/events';
import { react } from '@putnami/web';
import { apiRoutes, eventHandlers } from '${LIBRARY}';

export const app = () =>
  application()
    .use(logger())
    .use(http())
    .use(api({ scanPath: apiRoutes, prefix: '/shared' }))
    .use(events({ scanPath: eventHandlers }))
    .use(react());
`;

interface Proven {
  rendered: RenderedProject;
  hooks: StepResult;
  /** The loaders module of the bundled serve entry, which imports every generated server loader. */
  entry: string;
  types: StepResult;
}

const proven = new Map<string, Promise<Proven>>();

/**
 * Renders the application and the library into one workspace, links the
 * library into the application as a workspace dependency, runs the preBuild
 * hooks, then the type-check build~types runs. Shared by the checks of one
 * library manifest: `exports`, when given, is the library's exports map.
 */
function prove(exports?: Record<string, string>): Promise<Proven> {
  const variant = JSON.stringify(exports ?? null);
  const cached = proven.get(variant);
  if (cached) return cached;
  const run = (async () => {
    const rendered = prepareProject(root, proofDir, template('typescript-web-database'));
    const { workspace, project } = rendered;

    const library = join(workspace, LIBRARY_PATH);
    const libraryTemplate = template('typescript-library');
    renderTemplate(libraryTemplate.dir, library, {
      ...testVars(libraryTemplate),
      projectName: LIBRARY,
      projectPath: LIBRARY_PATH,
      workspaceRelativePath: '../..',
    });
    const libraryDependencies = ['@putnami/application', '@putnami/events', '@putnami/web', 'react', '@types/react'];
    const libraryPackage = JSON.parse(readFileSync(join(library, 'package.json'), 'utf8')) as Record<string, unknown>;
    writeFileSync(
      join(library, 'package.json'),
      `${JSON.stringify(
        {
          ...libraryPackage,
          ...(exports ? { exports } : {}),
          dependencies: Object.fromEntries(libraryDependencies.map((name) => [name, '*'])),
        },
        null,
        2,
      )}\n`,
    );
    for (const name of libraryDependencies) linkDependency(proofDir, library, name);
    for (const [path, content] of Object.entries(LIBRARY_FILES)) {
      await Bun.write(join(library, path), content);
    }

    const projectPackage = JSON.parse(readFileSync(join(project, 'package.json'), 'utf8')) as {
      dependencies?: Record<string, string>;
    };
    projectPackage.dependencies = {
      ...projectPackage.dependencies,
      '@putnami/events': 'workspace:*',
      [LIBRARY]: 'workspace:*',
    };
    writeFileSync(join(project, 'package.json'), `${JSON.stringify(projectPackage, null, 2)}\n`);
    linkDependency(proofDir, project, '@putnami/events');
    linkDirectory(library, join(project, 'node_modules', LIBRARY));
    writeFileSync(join(project, 'src', 'main.ts'), MAIN);
    writeFileSync(
      join(project, 'conf', '.env.yaml'),
      `${readFileSync(join(project, 'conf', '.env.yaml'), 'utf8')}putnami:\n  react:\n    scanPath: ../${LIBRARY_PATH}/src/app\n`,
    );

    // The generate step, the bundled serve entry that imports every server
    // loader, then the type-check: the order of `putnami build`.
    const hooks = await runPreBuildHooks(rendered, 'build');
    if (hooks.exitCode !== 0) return { rendered, hooks, entry: '', types: { exitCode: -1, output: 'not run' } };
    const entryPath = await writeBundledServeEntry(rendered, hooks);
    const entry = readFileSync(join(dirname(entryPath), 'serve.bundled.loaders.ts'), 'utf8');
    const types = await typeCheck(rendered);
    return { rendered, hooks, entry, types };
  })();
  proven.set(variant, run);
  return run;
}

afterAll(async () => {
  for (const run of proven.values()) disposeProject((await run.catch(() => undefined))?.rendered);
});

/** The generated loader of a library folder, under the application's .gen/@external/. */
function loader(project: string, folder: string, file: string): string {
  return readFileSync(join(project, '.gen', '@external', '1', ...LIBRARY_PATH.split('/'), 'src', folder, file), 'utf8');
}

function expectTypeChecks({ hooks, entry, types }: Proven, loaderFile: string): void {
  expect({ exitCode: hooks.exitCode, output: hooks.output.slice(-4000) }).toMatchObject({ exitCode: 0 });
  // The loader enters the type-check through the bundled serve entry.
  expect(entry).toContain(loaderFile.replace(/\.tsx?$/, ''));
  expect({ exitCode: types.exitCode, output: types.output.slice(-4000) }).toMatchObject({ exitCode: 0 });
}

describe('typescript-web-database with scan roots in a workspace library', () => {
  specTest(
    'an api() scan root in a library is imported by package name and type-checks as build~types does',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'an-api-scan-root-in-a-library-type-checks' },
    async () => {
      const result = await prove();
      expectTypeChecks(result, '.api-application.gen.ts');
      expect(loader(result.rendered.project, 'api', '.api-application.gen.ts')).toContain(
        `from '${LIBRARY}/src/api/items/get'`,
      );
    },
    TIMEOUT_MS,
  );

  specTest(
    'a pages folder in a library is imported by package name and type-checks as build~types does',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'a-pages-folder-in-a-library-type-checks' },
    async () => {
      const result = await prove();
      expectTypeChecks(result, '.react-application.gen.tsx');
      const pages = loader(result.rendered.project, 'app', '.react-application.gen.tsx');
      expect(pages).toContain(`'${LIBRARY}/src/app/page'`);
      expect(pages).toContain(`from '${LIBRARY}/src/app/layout'`);
      expect(loader(result.rendered.project, 'app', '.react-client.gen.tsx')).toContain(
        `import('${LIBRARY}/src/app/page')`,
      );
    },
    TIMEOUT_MS,
  );

  specTest(
    'an events() handler folder in a library is imported by package name and type-checks as build~types does',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'a-handler-folder-in-a-library-type-checks' },
    async () => {
      const result = await prove();
      expectTypeChecks(result, '.events-application.gen.ts');
      expect(loader(result.rendered.project, 'events', '.events-application.gen.ts')).toContain(
        `from '${LIBRARY}/src/events/created.on'`,
      );
    },
    TIMEOUT_MS,
  );

  specTest(
    'a library whose exports map hides its scan-root files is named by a warn log event of the generate hooks',
    {
      feature: FEATURE,
      requirement: REQUIREMENT,
      check: 'a-library-that-hides-its-scan-root-files-is-named-by-a-generate-warning',
    },
    async () => {
      // The library exports its entry point alone: its route, page and handler
      // files stay importable by a relative path only, which rootDir refuses.
      const { hooks, types } = await prove({ '.': './src/index.ts' });
      expect({ exitCode: hooks.exitCode, output: hooks.output.slice(-4000) }).toMatchObject({ exitCode: 0 });
      const warnings = hooks.output
        .split('\n')
        .flatMap((line) => {
          try {
            return [JSON.parse(line) as { type?: string; level?: string; message?: string }];
          } catch {
            return [];
          }
        })
        .filter((event) => event.type === 'log' && event.level === 'warn' && event.message?.includes(LIBRARY));
      // The hooks forward a warn log event, never a hook's stderr: one per hidden set of files.
      for (const file of ['./src/api/items/get.ts', './src/events/created.on.ts', './src/app/page.tsx']) {
        expect(warnings.filter((event) => event.message?.includes(file)).length).toBe(1);
      }
      expect(
        warnings.every((event) => event.message?.includes('by a relative path') && event.message.includes('TS6059')),
      ).toBe(true);
      // Which is what build~types then refuses.
      expect(types.exitCode).not.toBe(0);
      expect(types.output).toContain('TS6059');
    },
    TIMEOUT_MS,
  );
});
