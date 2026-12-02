import { afterEach, describe, expect, it, mock, spyOn } from 'bun:test';
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { formatMistake, mistakeOf } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { generateApiLoader, servesRouteFile } from '../../src/api/api-codegen';
import { API_ROUTE_FILES, holdsRouteFile } from '../../src/bundled/missing-routes';
import {
  exportedNames,
  findMisnamedRouteFiles,
  misnamedRouteFileMistake,
  warnMistakes,
} from '../../src/api/route-file-mistakes';
import { ArrayOf, endpoint, InvalidSchemaFieldError, Optional, Uuid } from '../../src/api/route';

const check = (name: string) => ({
  feature: 'typescript/api-contracts',
  requirement: 'dev-mistakes-name-their-fix',
  check: name,
});
const SCHEMA_DOCS = 'https://putnami.dev/docs/frameworks/typescript/schema#primitives';
const ROUTE_DOCS = 'https://putnami.dev/docs/frameworks/typescript/api#route-file-conventions';

const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
const originalNodeEnv = process.env['NODE_ENV'];
const originalService = process.env['K_SERVICE'];
const ROUTE_MODULE = join(import.meta.dir, '../../src/api/route/index.ts');
const ENDPOINT = `import { endpoint } from ${JSON.stringify(ROUTE_MODULE)};\nexport default endpoint(() => ({}));\n`;
const tempDirs: string[] = [];

afterEach(() => {
  mock.restore();
  if (originalProjectRoot === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
  else process.env['PUTNAMI_PROJECT_ROOT'] = originalProjectRoot;
  if (originalNodeEnv === undefined) delete process.env['NODE_ENV'];
  else process.env['NODE_ENV'] = originalNodeEnv;
  if (originalService === undefined) delete process.env['K_SERVICE'];
  else process.env['K_SERVICE'] = originalService;
  while (tempDirs.length > 0) rmSync(tempDirs.pop()!, { recursive: true, force: true });
});

function thrown(run: () => unknown): unknown {
  try {
    run();
  } catch (error) {
    return error;
  }
  return undefined;
}

// biome-ignore lint/suspicious/noExplicitAny: the mistakes under test do not type-check
const loose = (schema: unknown): any => schema;

describe('an invalid native schema field', () => {
  specTest(
    'a string where a type belongs names the constructor to write and the schema page',
    check('an-invalid-schema-field-names-its-fix-and-page'),
    () => {
      const error = thrown(() =>
        endpoint()
          .body(loose({ name: 'string', tags: ArrayOf(String) }))
          .handle(() => ({})),
      );
      expect(error).toBeInstanceOf(InvalidSchemaFieldError);
      const message = (error as Error).message;
      expect(message).toContain("endpoint schema field body.name is the string 'string'");
      expect(message).toContain("Fix: write the constructor String instead of the string 'string'");
      expect(message).toContain(`Docs: ${SCHEMA_DOCS}`);
      const mistake = mistakeOf(error);
      expect(mistake?.code).toBe('application.invalid-schema-field');
    },
  );

  it.each([
    ['as its path', false],
    ['through a symbolic link', true],
  ])('names the file and line that declared the endpoint of a project reached %s', async (_reached, linked) => {
    const base = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-schema-site-')));
    tempDirs.push(base);
    const real = join(base, 'real');
    mkdirSync(real);
    // Bun names the imported file by its real path while the root keeps the
    // link, as on macOS, where the temporary directory lies under `/var`, a
    // link to `/private/var`.
    const root = linked ? join(base, 'link') : real;
    if (linked) symlinkSync(real, root, 'dir');
    process.env['PUTNAMI_PROJECT_ROOT'] = root;
    const routeModule = join(import.meta.dir, '../../src/api/route/index.ts');
    mkdirSync(join(root, 'src', 'api', 'users'), { recursive: true });
    writeFileSync(
      join(root, 'src', 'api', 'users', 'post.ts'),
      `import { endpoint } from ${JSON.stringify(routeModule)};\n\nexport default endpoint()\n  .body({ name: 'string' } as never)\n  .handle(() => ({}));\n`,
    );
    const error = await import(join(root, 'src', 'api', 'users', 'post.ts')).then(
      () => undefined,
      (e: unknown) => e,
    );
    expect(mistakeOf(error)).toMatchObject({ file: 'src/api/users/post.ts', line: 3 });
    expect((error as Error).message).toContain('File: src/api/users/post.ts:3');
  });

  it('names DateIso for Date, ArrayOf for an array literal and the import for undefined, nested fields included', () => {
    const fixOf = (schema: unknown) =>
      mistakeOf(
        thrown(() =>
          endpoint()
            .query(loose(schema))
            .handle(() => ({})),
        ),
      )?.fix ?? '';
    expect(fixOf({ at: Date })).toContain('DateIso');
    expect(fixOf({ ids: [Uuid] })).toContain('ArrayOf(<item type>) instead of an array literal');
    expect(fixOf({ kind: ['a', 'b'] })).toContain('OneOf(...values)');
    expect(fixOf({ owner: { id: undefined } })).toContain('resolved to undefined');
    expect(fixOf({ tags: ArrayOf(loose('number')) })).toContain('Number');
    expect(fixOf({ n: 3 })).toContain('String, Number, Boolean');
    expect(
      mistakeOf(
        thrown(() =>
          endpoint()
            .returns(loose({ when: Date }))
            .handle(() => ({})),
        ),
      )?.message,
    ).toContain('returns.when is the class Date');
  });

  it('accepts every valid native schema', () => {
    expect(() =>
      endpoint()
        .params({ id: Uuid })
        .query({ page: Optional(Number) })
        .headers({ 'x-tenant': Optional(String) })
        .body({ name: String, owner: { id: Uuid, admin: Boolean }, tags: ArrayOf({ label: String }) })
        .returns({ ok: Boolean })
        .handle(() => ({ ok: true })),
    ).not.toThrow();
  });

  specTest(
    'a production process declares the same endpoint without the check',
    check('a-production-process-skips-the-schema-field-check'),
    () => {
      process.env['NODE_ENV'] = 'production';
      expect(() =>
        endpoint()
          .body(loose({ name: 'string' }))
          .handle(() => ({})),
      ).not.toThrow();
      delete process.env['NODE_ENV'];
      process.env['K_SERVICE'] = 'orders';
      expect(() =>
        endpoint()
          .body(loose({ name: 'string' }))
          .handle(() => ({})),
      ).not.toThrow();
    },
  );
});

describe('a misnamed route file', () => {
  function project(files: Record<string, string>): string {
    const root = mkdtempSync(join(tmpdir(), 'putnami-misnamed-route-'));
    tempDirs.push(root);
    process.env['PUTNAMI_PROJECT_ROOT'] = root;
    for (const [file, content] of Object.entries(files)) {
      mkdirSync(join(root, file, '..'), { recursive: true });
      writeFileSync(join(root, file), content);
    }
    return root;
  }

  specTest(
    'generation warns once on route files with another case, naming each file, its name and the page',
    check('a-misnamed-route-file-names-its-fix-and-page'),
    async () => {
      project({
        'src/api/users/GET.ts': ENDPOINT,
        'src/api/items/Post.ts': ENDPOINT,
        'src/api/health/get.ts': ENDPOINT,
      });
      const warned = spyOn(process.stderr, 'write').mockImplementation(() => true);
      const { result } = await generateApiLoader('src/api', undefined);
      expect(result.httpRoutes?.map((route) => route.path)).toEqual(['/health']);
      expect(warned).toHaveBeenCalledTimes(1);
      const message = String(warned.mock.calls[0]?.[0]);
      expect(message).toContain('src/api/items/Post.ts is not a route file name, so no route serves it');
      expect(message).toContain('Fix: rename it to src/api/items/post.ts');
      expect(message).toContain('Also: src/api/users/GET.ts: rename it to src/api/users/get.ts');
      expect(message).toContain(`Docs: ${ROUTE_DOCS}`);
      expect(result.mistakes?.[0]).toMatchObject({
        code: 'application.misnamed-route-file',
        file: 'src/api/items/Post.ts',
        also: [{ file: 'src/api/users/GET.ts', fix: 'rename it to src/api/users/get.ts' }],
      });
    },
  );

  specTest(
    'generation warns on a route file name after a dot, naming the folder it belongs in',
    check('a-dotted-route-file-names-its-fix-and-page'),
    async () => {
      project({ 'src/api/search/users.get.ts': ENDPOINT });
      const _warned = spyOn(process.stderr, 'write').mockImplementation(() => true);
      const { result } = await generateApiLoader('src/api', undefined);
      expect(result.mistakes?.[0]).toMatchObject({
        file: 'src/api/search/users.get.ts',
        fix: 'rename it to src/api/search/users/get.ts',
        docs: ROUTE_DOCS,
      });
    },
  );

  specTest(
    'a helper with a route-like name that exports no endpoint is left alone',
    check('a-helper-module-with-a-route-like-name-is-left-alone'),
    async () => {
      project({
        'src/api/cache/soft.delete.ts':
          '// DELETE endpoint (soft delete): call endpoint(path) elsewhere\nexport const softDelete = () => 1;\n',
        'src/api/users/user.routes.ts': 'export const paths = ["/users"];\n',
        'src/api/[id].ts': `/** Built with endpoint() by its callers. */\nimport { endpoint } from ${JSON.stringify(ROUTE_MODULE)};\nexport const byId = () => endpoint().params({ id: String });\n`,
        'src/api/users/get.ts': ENDPOINT,
      });
      const { result } = await generateApiLoader('src/api', undefined);
      expect(result.httpRoutes?.map((route) => route.path)).toEqual(['/users']);
      expect(result.mistakes).toBeUndefined();
    },
  );

  it('serves routes.ts, the multi-method name the check accepts', async () => {
    const multi = `import { endpoint } from ${JSON.stringify(ROUTE_MODULE)};\nexport const GET = endpoint(() => ({}));\n`;
    project({ 'src/api/orders/routes.ts': multi });
    const { result } = await generateApiLoader('src/api', undefined);
    expect(result.httpRoutes?.map((route) => route.path)).toEqual(['/orders']);
  });

  it('leaves a routes.ts helper out of the loader, unimported', async () => {
    project({
      'src/api/orders/routes.ts': 'throw new Error("a helper must not run");\n',
      'src/api/orders/get.ts': ENDPOINT,
    });
    const { apiLoaderPath, result } = await generateApiLoader('src/api', undefined);
    expect(result.httpRoutes?.map((route) => route.path)).toEqual(['/orders']);
    expect(readFileSync(apiLoaderPath, 'utf8')).not.toContain('routes');
  });

  it('reads a misnamed file from its parsed exports, without running it', async () => {
    project({ 'src/api/purge.delete.ts': 'throw new Error("a module must not run");\nexport default 1;\n' });
    const _warned = spyOn(process.stderr, 'write').mockImplementation(() => true);
    const { result } = await generateApiLoader('src/api', undefined);
    expect(result.mistakes?.[0]?.file).toBe('src/api/purge.delete.ts');
  });

  it('leaves a routes.ts helper out of the OpenAPI scan and the start guard as well', () => {
    const root = project({
      'src/api/orders/routes.ts': 'export const paths = [];\n',
      'src/api/items/routes.ts': 'export { GET } from "./handlers";\n',
      'src/api/stock/routes.ts': 'export * from "./handlers";\n',
    });
    expect(servesRouteFile(join(root, 'src/api/orders/routes.ts'))).toBe(false);
    expect(servesRouteFile(join(root, 'src/api/items/routes.ts'))).toBe(true);
    expect(servesRouteFile(join(root, 'src/api/stock/routes.ts'))).toBe(true);
    expect(servesRouteFile(join(root, 'src/api/items/get.ts'))).toBe(true);
    expect(holdsRouteFile(join(root, 'src/api/orders'), API_ROUTE_FILES, servesRouteFile)).toBe(false);
    expect(holdsRouteFile(join(root, 'src/api/items'), API_ROUTE_FILES, servesRouteFile)).toBe(true);
  });

  it('warns each mistake as a hook log whose message carries the fix, the page and the other files', () => {
    const written = spyOn(process.stdout, 'write').mockImplementation(() => true);
    const mistake = misnamedRouteFileMistake('api', [
      { file: 'src/api/users/GET.ts', expected: 'src/api/users/get.ts' },
      { file: 'src/api/Post.ts', expected: 'src/api/post.ts' },
    ]);
    warnMistakes([mistake]);
    const event = JSON.parse(String(written.mock.calls[0]?.[0])) as {
      type: string;
      level: string;
      message: string;
      data: { mistake: unknown };
    };
    expect(event).toMatchObject({ type: 'log', level: 'warn', data: { mistake } });
    expect(event.message).toContain('Fix: rename it to src/api/users/get.ts');
    expect(event.message).toContain(`Docs: ${ROUTE_DOCS}`);
    expect(event.message).toContain('Also: src/api/Post.ts: rename it to src/api/post.ts');
  });

  specTest(
    'route generation checks schema fields whatever the host says about production',
    check('route-generation-checks-schema-fields-whatever-the-host'),
    async () => {
      process.env['NODE_ENV'] = 'production';
      process.env['K_SERVICE'] = 'orders';
      project({
        'src/api/accounts/post.ts': `import { endpoint } from ${JSON.stringify(ROUTE_MODULE)};\nexport default endpoint().body({ name: 'string' } as never).handle(() => ({}));\n`,
      });
      const error = await generateApiLoader('src/api', undefined).then(
        () => undefined,
        (e: unknown) => e,
      );
      expect(mistakeOf(error)?.code).toBe('application.invalid-schema-field');
    },
  );

  it('keeps the mistake of a route module that fails to import, with its cause', async () => {
    project({
      'src/api/users/post.ts': `import { endpoint } from ${JSON.stringify(ROUTE_MODULE)};\nexport default endpoint().body({ name: 'string' } as never).handle(() => ({}));\n`,
    });
    const error = (await generateApiLoader('src/api', undefined).then(
      () => undefined,
      (e: unknown) => e,
    )) as Error;
    expect(error.message).toContain('inspect typed API route module src/api/users/post.ts');
    expect(error.cause).toBeInstanceOf(InvalidSchemaFieldError);
    expect(mistakeOf(error)?.code).toBe('application.invalid-schema-field');
  });

  it('reads another extension and a parameter written as a file, and leaves other files alone', () => {
    const root = project({
      'src/api/items/post.tsx': '',
      'src/api/items/[id].ts': '',
      'src/api/[...path].ts': '',
      'src/api/items/get.test.ts': '',
      'src/api/items/schema.ts': '',
      'src/api/items/route.ts': '',
      'src/api/items/get.d.ts': '',
      'src/api/users.get.ts': '',
    });
    const scan = join(root, 'src/api');
    expect(findMisnamedRouteFiles(scan, ['get.ts', 'post.ts', 'route.ts'], 'get.ts', { dotted: true })).toEqual([
      { file: 'src/api/[...path].ts', expected: 'src/api/[...path]/get.ts' },
      { file: 'src/api/items/[id].ts', expected: 'src/api/items/[id]/get.ts' },
      { file: 'src/api/items/post.tsx', expected: 'src/api/items/post.ts' },
      { file: 'src/api/users.get.ts', expected: 'src/api/users/get.ts' },
    ]);
    expect(findMisnamedRouteFiles(scan, ['get.ts'], 'get.ts').map((f) => f.file)).not.toContain('src/api/users.get.ts');
  });

  it('lists every misnamed file after the first', () => {
    const mistake = misnamedRouteFileMistake('api', [
      { file: 'a/GET.ts', expected: 'a/get.ts' },
      { file: 'b/Post.ts', expected: 'b/post.ts' },
    ]);
    expect(formatMistake(mistake)).toContain('\n  Also: b/Post.ts: rename it to b/post.ts');
    expect(mistake.also?.map((m) => m.file)).toEqual(['b/Post.ts']);
  });

  it('parses exports, ignoring comments and strings, and JSX in a .ts file', () => {
    const root = project({
      'a.ts': '// export default x\nconst s = "export const GET = 1";\nexport const helper = 1;\n',
      'b.ts': 'export default function Page() {\n  return <main />;\n}\n',
    });
    expect(exportedNames(join(root, 'a.ts'))).toEqual(['helper']);
    expect(exportedNames(join(root, 'b.ts'))).toEqual(['default']);
    expect(exportedNames(join(root, 'missing.ts'))).toBeUndefined();
  });
});
