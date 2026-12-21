import { afterEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { apiLoaderPathOf, generateApiLoader } from '../../src/api/api-codegen';
import { asRoute } from '../../src/api/api.utils';

const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
const tempDirs: string[] = [];

afterEach(() => {
  if (originalProjectRoot === undefined) {
    delete process.env.PUTNAMI_PROJECT_ROOT;
  } else {
    process.env['PUTNAMI_PROJECT_ROOT'] = originalProjectRoot;
  }
  while (tempDirs.length > 0) {
    rmSync(tempDirs.pop()!, { recursive: true, force: true });
  }
});

describe('apiLoaderPathOf', () => {
  it('gives distinct scan roots distinct loaders, all under the project .gen', () => {
    const workspace = mkdtempSync(join(tmpdir(), 'putnami-api-loader-key-'));
    tempDirs.push(workspace);
    const projectRoot = join(workspace, 'apps', 'app');
    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
    const loader = (...path: string[]) => join(projectRoot, '.gen', ...path, '.api-application.gen.ts');

    // Inside the project the path is kept, a first folder starting with @ taking one more.
    expect(apiLoaderPathOf(join(projectRoot, 'src', 'api'))).toBe(loader('src', 'api'));
    expect(apiLoaderPathOf(join(projectRoot, '@external', '2', 'x'))).toBe(loader('@@external', '2', 'x'));
    // Outside it: the count of levels up, then the rest of the path.
    expect(apiLoaderPathOf(join(workspace, 'x'))).toBe(loader('@external', '2', 'x'));
    expect(apiLoaderPathOf(join(workspace, 'apps', '@up', 'x'))).toBe(loader('@external', '1', '@up', 'x'));

    const roots = [
      join(projectRoot, 'x'),
      join(projectRoot, '@external', '2', 'x'),
      join(projectRoot, '@@external', '2', 'x'),
      join(workspace, 'x'),
      join(workspace, 'apps', 'x'),
      join(workspace, 'apps', '@up', 'x'),
      join(workspace, 'apps', '2', 'x'),
    ];
    const loaders = roots.map(apiLoaderPathOf);
    expect(new Set(loaders).size).toBe(roots.length);
    for (const path of loaders) expect(path.startsWith(join(projectRoot, '.gen') + '/')).toBe(true);
  });
});

describe('generateApiLoader', () => {
  it('resolves configured relative scan paths from the project root', async () => {
    const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-api-relative-scan-'));
    tempDirs.push(projectRoot);
    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;

    const scanPath = join(projectRoot, 'src', 'api');
    mkdirSync(scanPath, { recursive: true });
    writeFileSync(join(scanPath, 'post.ts'), 'export const POST = {};\n');

    const { apiLoaderPath } = await generateApiLoader('src/api', undefined);

    expect(apiLoaderPath).toBe(join(projectRoot, '.gen', 'src', 'api', '.api-application.gen.ts'));
    expect(readFileSync(apiLoaderPath, 'utf8')).toContain("exploring 'src/api'");
  });

  it('preserves csrf opt-in for generated file-based routes', async () => {
    const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-api-codegen-'));
    tempDirs.push(projectRoot);
    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;

    const scanPath = join(projectRoot, 'src', 'api');
    mkdirSync(scanPath, { recursive: true });
    writeFileSync(join(scanPath, 'post.ts'), 'export const POST = {};\n');

    const { apiLoaderPath } = await generateApiLoader(scanPath, '/api', true);
    const source = readFileSync(apiLoaderPath, 'utf8');

    expect(source).toContain('new ApiPlugin({"autoScan":false,"prefix":"/api","csrf":true})');
  });

  it('emits typed parameterized routes from the generated loader registry', async () => {
    const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-api-routes-'));
    tempDirs.push(projectRoot);
    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;

    const scanPath = join(projectRoot, 'src', 'api', 'users', '[id]');
    mkdirSync(scanPath, { recursive: true });
    const routeModule = join(import.meta.dir, '../../src/api/route/index.ts');
    writeFileSync(
      join(scanPath, 'get.ts'),
      `import { endpoint } from ${JSON.stringify(routeModule)};\nexport default endpoint().handle(() => ({ ok: true }));\n`,
    );

    const { result } = await generateApiLoader(join(projectRoot, 'src', 'api'), '/api');
    expect(result.httpRoutes).toEqual([
      expect.objectContaining({
        match: 'template',
        path: '/api/users/{id}',
        methods: ['GET', 'HEAD'],
        provenance: expect.objectContaining({
          sourceKind: 'typed-api',
          evidencePath: 'src/api/users/[id]/get.ts',
        }),
      }),
    ]);
  });

  // A scanned stream is the third producer of one route's inventory entry, beside
  // the registered path in ApiPlugin.generate and the Go emitter. All three must
  // report the same methods: a gateway that default-denies on the inventory
  // refuses a method the server answers whenever one of them under-reports.
  const scanStreamRoutes = async (implicitHead: boolean) => {
    const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-api-stream-routes-'));
    tempDirs.push(projectRoot);
    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;

    const scanPath = join(projectRoot, 'src', 'api');
    const routeModule = join(import.meta.dir, '../../src/api/route/index.ts');
    const streamModule =
      `import { endpoint, Stream } from ${JSON.stringify(routeModule)};\n` +
      `export default endpoint().returns(Stream({ event: String })).handle(async () => {});\n`;
    mkdirSync(join(scanPath, 'chat'), { recursive: true });
    writeFileSync(join(scanPath, 'chat', 'ws.ts'), streamModule);
    mkdirSync(join(scanPath, 'notifications'), { recursive: true });
    writeFileSync(join(scanPath, 'notifications', 'get.ts'), streamModule);

    const { result } = await generateApiLoader(scanPath, undefined, false, false, implicitHead);
    return [...(result.httpRoutes ?? [])]
      .sort((a, b) => a.path.localeCompare(b.path))
      .map((route) => ({ path: route.path, methods: route.methods }));
  };

  it('reports the HEAD companion for a scanned stream route', async () => {
    expect(await scanStreamRoutes(true)).toEqual([
      { path: '/chat', methods: ['GET', 'HEAD'] },
      { path: '/notifications', methods: ['GET', 'HEAD'] },
    ]);
  });

  it('omits the HEAD companion for a scanned stream route when the server serves no implicit HEAD', async () => {
    expect(await scanStreamRoutes(false)).toEqual([
      { path: '/chat', methods: ['GET'] },
      { path: '/notifications', methods: ['GET'] },
    ]);
  });

  it('fails generation when a route module cannot be inspected', async () => {
    const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-api-import-failure-'));
    tempDirs.push(projectRoot);
    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;

    const scanPath = join(projectRoot, 'src', 'api');
    mkdirSync(scanPath, { recursive: true });
    writeFileSync(join(scanPath, 'get.ts'), `throw new Error('runtime config missing');\n`);

    // The message names the module with the host separator.
    await expect(generateApiLoader(scanPath, undefined)).rejects.toThrow(
      `inspect typed API route module ${join('src', 'api', 'get.ts')}: runtime config missing`,
    );
  });

  specTest(
    'names the unset variable a route module read before it threw at import, and the fix',
    {
      feature: 'typescript/api-file-routes',
      requirement: 'route-import-names-its-variables',
      check: 'a-route-module-that-throws-at-import-names-the-unset-variables-it-read',
    },
    async () => {
      const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-api-import-env-'));
      tempDirs.push(projectRoot);
      process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
      delete process.env['PROBE_DATABASE_URL'];

      const scanPath = join(projectRoot, 'src', 'api');
      mkdirSync(scanPath, { recursive: true });
      writeFileSync(
        join(scanPath, 'get.ts'),
        "if (!process.env['PROBE_DATABASE_URL']) throw new Error('PROBE_DATABASE_URL is not set');\nexport default {};\n",
      );

      const failure = generateApiLoader(scanPath, undefined);
      await expect(failure).rejects.toThrow(
        `inspect typed API route module ${join('src', 'api', 'get.ts')}: PROBE_DATABASE_URL is not set (while it loaded, the module read a variable the build does not set: PROBE_DATABASE_URL.`,
      );
      await expect(failure).rejects.toThrow('read a variable when a request runs');
      expect(process.env['PROBE_DATABASE_URL']).toBeUndefined();
    },
  );

  /** A project whose single route module `get.ts` holds `source`, with the files `others` beside it. */
  function routeProject(source: string, others: Record<string, string> = {}): string {
    const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-api-import-env-'));
    tempDirs.push(projectRoot);
    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
    const scanPath = join(projectRoot, 'src', 'api');
    mkdirSync(scanPath, { recursive: true });
    writeFileSync(join(scanPath, 'get.ts'), source);
    for (const [path, content] of Object.entries(others)) {
      mkdirSync(join(projectRoot, path, '..'), { recursive: true });
      writeFileSync(join(projectRoot, path), content);
    }
    return scanPath;
  }

  it('names the variable when the module prints while it loads', async () => {
    delete process.env['PROBE_PRINTED_URL'];
    const scanPath = routeProject(
      "console.log('connecting');\nif (!process.env['PROBE_PRINTED_URL']) throw new Error('no url');\nexport default {};\n",
    );
    await expect(generateApiLoader(scanPath, undefined)).rejects.toThrow(
      'no url (while it loaded, the module read a variable the build does not set: PROBE_PRINTED_URL.',
    );
  });

  it('names the variable when the project root is reached through a link or ends with a separator', async () => {
    delete process.env['PROBE_LINKED_URL'];
    const scanPath = routeProject(
      "if (!process.env['PROBE_LINKED_URL']) throw new Error('no url');\nexport default {};\n",
    );
    const projectRoot = join(scanPath, '..', '..');
    const linked = join(mkdtempSync(join(tmpdir(), 'putnami-api-import-link-')), 'project');
    tempDirs.push(join(linked, '..'));
    symlinkSync(projectRoot, linked);
    for (const root of [linked, `${projectRoot}/`]) {
      process.env['PUTNAMI_PROJECT_ROOT'] = root;
      await expect(generateApiLoader(join(root, 'src', 'api'), undefined)).rejects.toThrow(
        'the module read a variable the build does not set: PROBE_LINKED_URL.',
      );
    }
  });

  it('names no variable when the module loads on its second import', async () => {
    delete process.env['PROBE_ONCE_URL'];
    const scanPath = routeProject(
      "import { existsSync, rmSync } from 'node:fs';\nimport { fileURLToPath } from 'node:url';\n" +
        "const marker = fileURLToPath(new URL('./first', import.meta.url));\n" +
        "const url = process.env['PROBE_ONCE_URL'];\n" +
        "if (existsSync(marker)) { rmSync(marker); throw new Error('first import ' + url); }\n" +
        'export default {};\n',
      { 'src/api/first': '' },
    );
    const failure = generateApiLoader(scanPath, undefined);
    await expect(failure).rejects.toThrow('first import undefined');
    await expect(failure).rejects.not.toThrow('the build does not set');
  });

  it('names no variable a dependency read, nor one for an error that reads none', async () => {
    delete process.env['PROBE_LIBRARY_LEVEL'];
    const dependency = routeProject("import 'probe-lib';\nthrow new Error('boom');\nexport default {};\n", {
      'node_modules/probe-lib/package.json': '{"name":"probe-lib","main":"index.js"}',
      'node_modules/probe-lib/index.js': "globalThis.level = process.env['PROBE_LIBRARY_LEVEL'] ?? 'info';\n",
    });
    const failure = generateApiLoader(dependency, undefined);
    await expect(failure).rejects.toThrow(`inspect typed API route module ${join('src', 'api', 'get.ts')}: boom`);
    await expect(failure).rejects.not.toThrow('the build does not set');

    const unrelated = routeProject("throw new Error('boom');\nexport default {};\n");
    await expect(generateApiLoader(unrelated, undefined)).rejects.not.toThrow('the build does not set');
  });
});

describe('asRoute', () => {
  it('derives the same route key from a Windows-separated scan path', () => {
    // The route scan yields native separators on Windows; the key is a URL path.
    expect(asRoute('users\\[id]\\get.ts')).toBe('users/[id]');
    expect(asRoute('users/[id]/get.ts')).toBe('users/[id]');
    expect(asRoute('get.ts')).toBe('/');
  });
});

const routeGroups = {
  feature: 'typescript/api-file-routes',
  requirement: 'route-groups-add-no-segment',
  check: 'a-route-group-adds-no-url-segment',
};

describe('a route group folder', () => {
  specTest('adds no segment to the route key of the files under it', routeGroups, () => {
    expect(asRoute('(collect)/q/[slug]/route.ts')).toBe('q/[slug]');
    expect(asRoute('(admin)\\(users)\\users\\get.ts')).toBe('users');
    expect(asRoute('(collect)/get.ts')).toBe('/');
    // A folder that only holds parentheses inside its name is a URL segment.
    expect(asRoute('v(2)/get.ts')).toBe('v(2)');
  });

  specTest('adds no segment to the registered route and its inventory entry', routeGroups, async () => {
    const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-api-route-groups-'));
    tempDirs.push(projectRoot);
    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;

    const scanPath = join(projectRoot, 'src', 'api', '(collect)', 'q', '[slug]');
    mkdirSync(scanPath, { recursive: true });
    const routeModule = join(import.meta.dir, '../../src/api/route/index.ts');
    writeFileSync(
      join(scanPath, 'route.ts'),
      `import { endpoint } from ${JSON.stringify(routeModule)};\nexport const GET = endpoint().handle(() => ({ ok: true }));\n`,
    );

    const { apiLoaderPath, result } = await generateApiLoader(join(projectRoot, 'src', 'api'), '/api');
    expect(readFileSync(apiLoaderPath, 'utf8')).toContain(".register('q/[slug]'");
    expect(result.httpRoutes?.map((route) => route.path)).toEqual(['/api/q/{slug}']);
  });
});
