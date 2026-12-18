import { afterEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const packageRoot = join(import.meta.dir, '..');
const workspaceRoot = join(packageRoot, '..', '..', '..');
const hookPath = join(packageRoot, 'bin', 'generate.ts');
const projectName = '@example/web-hook-host';

/** The version 1 route evaluation a successful web hook reports, as the summary line carries it. */
const COMPLETE_EVALUATION_WIRE = '"httpRoutes":{"v":1,"state":"complete"}';

const tempRoots: string[] = [];

interface HookSummary {
  type: string;
  data?: {
    assets?: Record<string, string>;
    exports?: Record<string, string>;
    httpRoutes?: unknown;
  };
}

interface HookRun {
  /** The raw summary line the hook wrote to stdout. */
  line: string;
  summary: HookSummary;
}

interface FragmentRoute {
  match: string;
  path: string;
  methods: string[];
  provenance: { project: string; package: string; sourceKind: string; evidencePath?: string };
}

/**
 * A consumer project outside the workspace, with the hook context the CLI runner writes. With
 * `throughLink`, its root path goes through a symbolic link, as `/var` does to `/private/var` on
 * macOS.
 */
function createProject(options: { throughLink?: boolean } = {}): { projectRoot: string; contextPath: string } {
  let projectRoot = mkdtempSync(join(tmpdir(), 'putnami-web-hook-'));
  tempRoots.push(projectRoot);
  if (options.throughLink) {
    mkdirSync(join(projectRoot, 'real'));
    symlinkSync(join(projectRoot, 'real'), join(projectRoot, 'link'), 'junction');
    projectRoot = join(projectRoot, 'link', 'project');
    mkdirSync(projectRoot);
  }
  writeFileSync(join(projectRoot, 'package.json'), `${JSON.stringify({ name: 'web-hook-host' })}\n`);
  writeFileSync(join(projectRoot, 'putnami.json'), `${JSON.stringify({ name: projectName, tags: ['ts'] }, null, 2)}\n`);
  const contextPath = join(projectRoot, 'context.json');
  writeFileSync(
    contextPath,
    `${JSON.stringify({
      workspaceRoot,
      projectRoot,
      extensionRoot: packageRoot,
      outputRoot: join(projectRoot, '.gen'),
      cacheRoot: join(projectRoot, '.cache'),
      debug: false,
      hook: 'preBuild',
      extension: '@putnami/web',
      projectName,
      mode: 'build',
    })}\n`,
  );
  return { projectRoot, contextPath };
}

/**
 * Links the packages a consumer's generated client entry and pages import, as
 * an installed consumer resolves them from its own `node_modules`.
 */
function linkConsumerDependencies(projectRoot: string): void {
  const modules = join(projectRoot, 'node_modules');
  mkdirSync(join(modules, '@putnami'), { recursive: true });
  symlinkSync(packageRoot, join(modules, '@putnami', 'web'), 'junction');
  symlinkSync(join(packageRoot, 'node_modules', 'react'), join(modules, 'react'), 'junction');
}

/** Merges `patch` into the hook context at `contextPath`. */
function withContext(contextPath: string, patch: Record<string, unknown>): void {
  const context = JSON.parse(readFileSync(contextPath, 'utf8')) as Record<string, unknown>;
  writeFileSync(contextPath, `${JSON.stringify({ ...context, ...patch })}\n`);
}

/**
 * Runs the web preBuild hook the way the manifest declares it, in the
 * project's root, as the CLI runner does, and returns its summary.
 */
async function runHook(projectRoot: string, contextPath: string): Promise<HookRun> {
  const proc = Bun.spawn([process.execPath, 'run', hookPath, '--putnami-context', contextPath], {
    cwd: projectRoot,
    env: { ...process.env, PUTNAMI_PROJECT_ROOT: projectRoot, PWD: projectRoot },
    stdout: 'pipe',
    stderr: 'pipe',
  });
  const [stdout, stderr] = await Promise.all([new Response(proc.stdout).text(), new Response(proc.stderr).text()]);
  await proc.exited;
  expect(proc.exitCode, `stderr: ${stderr}\nstdout: ${stdout}`).toBe(0);

  const summaries = stdout
    .split('\n')
    .filter((line) => line.trim().length > 0)
    .map((line) => ({ line, summary: JSON.parse(line) as HookSummary }))
    .filter((event) => event.summary.type === 'summary');
  expect(summaries).toHaveLength(1);
  return summaries[0] as HookRun;
}

/** Asserts the exact version 1 complete evaluation, with no other member. */
function expectCompleteEvaluation({ line, summary }: HookRun): void {
  expect(summary.data?.httpRoutes).toEqual({ v: 1, state: 'complete' });
  expect(line).toContain(COMPLETE_EVALUATION_WIRE);
}

afterEach(() => {
  for (const root of tempRoots.splice(0)) {
    rmSync(root, { recursive: true, force: true });
  }
});

describe('bin/generate.ts route evaluation', () => {
  it('reports a complete evaluation and writes no fragment without a React app directory', async () => {
    const { projectRoot, contextPath } = createProject();

    expectCompleteEvaluation(await runHook(projectRoot, contextPath));
    expect(existsSync(join(projectRoot, '.gen', 'http-routes.d', 'web.json'))).toBe(false);
  }, 60_000);

  it('reports a complete evaluation and writes no fragment for an app directory without route files', async () => {
    const { projectRoot, contextPath } = createProject();
    mkdirSync(join(projectRoot, 'src', 'app'), { recursive: true });

    expectCompleteEvaluation(await runHook(projectRoot, contextPath));
    expect(existsSync(join(projectRoot, '.gen', 'http-routes.d', 'web.json'))).toBe(false);
  }, 60_000);

  it('writes the page fragment and reports a complete evaluation for a real page', async () => {
    const { projectRoot, contextPath } = createProject();
    linkConsumerDependencies(projectRoot);
    mkdirSync(join(projectRoot, 'src', 'app'), { recursive: true });
    writeFileSync(
      join(projectRoot, 'src', 'app', 'page.tsx'),
      `export default function HomePage() {
  return <h1>Home</h1>;
}
`,
    );

    const result = await runHook(projectRoot, contextPath);
    expectCompleteEvaluation(result);

    const assetNames = Object.keys(result.summary.data?.assets ?? {});
    expect(assetNames.length).toBeGreaterThan(0);
    // The bundle, and the React file it imports.
    expect(assetNames.every((name) => /^public\/react(-vendor)?\//.test(name))).toBe(true);
    expect(assetNames.filter((name) => name.startsWith('public/react-vendor/'))).toHaveLength(1);

    const fragment = JSON.parse(readFileSync(join(projectRoot, '.gen', 'http-routes.d', 'web.json'), 'utf8')) as {
      routes: FragmentRoute[];
    };
    expect(fragment.routes.map((route) => [route.match, route.path, route.provenance.sourceKind])).toEqual([
      ['exact', '/', 'file-route'],
      ['prefix', '/react-vendor/', 'static-mount'],
      ['prefix', '/react/', 'static-mount'],
    ]);
    expect(fragment.routes[0]?.methods).toEqual(['GET', 'HEAD']);
    expect(fragment.routes[0]?.provenance.evidencePath).toBe('src/app/page.tsx');
    expect(fragment.routes.every((route) => route.provenance.project === projectName)).toBe(true);
    expect(fragment.routes.every((route) => route.provenance.package === '@putnami/web')).toBe(true);
  }, 120_000);
  specTest(
    'registers a root optional catch-all page as the root index on the server and the client',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'route-graph',
      check: 'a-root-optional-catch-all-page-renders-at-the-root',
    },
    async () => {
      const { projectRoot, contextPath } = createProject();
      linkConsumerDependencies(projectRoot);
      mkdirSync(join(projectRoot, 'src', 'app', '[[...slug]]'), { recursive: true });
      writeFileSync(
        join(projectRoot, 'src', 'app', '[[...slug]]', 'page.tsx'),
        `export default function Docs() {
  return <h1>Docs</h1>;
}
`,
      );

      await runHook(projectRoot, contextPath);

      const application = readFileSync(join(projectRoot, '.gen', 'src', 'app', '.react-application.gen.tsx'), 'utf8');
      expect(application).toMatch(/\.reactPage\('\/\*', \{ page: [^\n]*\[\[\.\.\.slug\]\]\/page/);
      expect(application).toMatch(/\.reactPage\('\/', \{ page: [^\n]*\[\[\.\.\.slug\]\]\/page/);
      const client = readFileSync(join(projectRoot, '.gen', 'src', 'app', '.react-client.gen.tsx'), 'utf8');
      expect(client).toContain(`id: 'root-page'`);
      expect(client).toContain(`id: 'root-*-page'`);
      const fragment = JSON.parse(readFileSync(join(projectRoot, '.gen', 'http-routes.d', 'web.json'), 'utf8')) as {
        routes: FragmentRoute[];
      };
      expect(
        fragment.routes.filter((route) => route.provenance.sourceKind === 'file-route').map((r) => r.path),
      ).toContain('/');
    },
    120_000,
  );

  specTest(
    'under putnami-dev, writes the development client, registers no production script and lists the stylesheets',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'dev-hot-update',
      check: 'a-dev-generation-writes-a-hot-entry-and-builds-no-client',
    },
    async () => {
      const { projectRoot, contextPath } = createProject();
      linkConsumerDependencies(projectRoot);
      mkdirSync(join(projectRoot, 'src', 'app'), { recursive: true });
      writeFileSync(
        join(projectRoot, 'src', 'app', 'page.tsx'),
        "import './page.css';\nexport default function HomePage() {\n  return <h1>Home</h1>;\n}\n",
      );
      writeFileSync(join(projectRoot, 'src', 'app', 'page.css'), 'h1 { color: teal; }\n');

      withContext(contextPath, { mode: 'serve', devClient: true });
      const result = await runHook(projectRoot, contextPath);
      expectCompleteEvaluation(result);
      // Bun's dev server serves the scripts: only the stylesheets are served from the build.
      const assets = Object.keys(result.summary.data?.assets ?? {});
      expect(assets.some((name) => name.endsWith('.js'))).toBe(false);
      expect(assets.some((name) => name.endsWith('.css.gz'))).toBe(true);
      const sheets = JSON.parse(readFileSync(join(projectRoot, '.gen', 'putnami-dev', 'stylesheets.json'), 'utf8'));
      expect(Object.keys(sheets)).toEqual(['src/app/page.tsx#0']);
      expect(sheets['src/app/page.tsx#0']).toMatch(/^\/react\/.+\.css$/);
      expect(JSON.parse(readFileSync(join(projectRoot, '.gen', 'putnami-dev', 'client.json'), 'utf8'))).toEqual({
        html: 'client.html',
        replaces: '/hydrate.main.js',
      });
      expect(readFileSync(join(projectRoot, '.gen', 'src', 'app', '.react-client.gen.tsx'), 'utf8')).toContain(
        'import.meta.hot.accept(',
      );
    },
    120_000,
  );
  it.each([
    ['in the repository workspace', false],
    ['that is its own workspace', true],
  ])(
    'keys the stylesheets and imports the CSS Modules from the root of a linked project %s',
    async (_, ownWorkspace) => {
      const { projectRoot, contextPath } = createProject({ throughLink: true });
      // A project built without the CLI is its own workspace: the client build then runs under the link.
      if (ownWorkspace) withContext(contextPath, { workspaceRoot: projectRoot });
      linkConsumerDependencies(projectRoot);
      mkdirSync(join(projectRoot, 'src', 'app'), { recursive: true });
      writeFileSync(
        join(projectRoot, 'src', 'app', 'page.tsx'),
        "import styles from './page.module.css';\nexport default function HomePage() {\n  return <h1 className={styles.title}>Home</h1>;\n}\n",
      );
      writeFileSync(join(projectRoot, 'src', 'app', 'page.module.css'), '.title { color: teal; }\n');
      // The entry imports the not-found page eagerly: its stylesheet is the entry's own.
      writeFileSync(
        join(projectRoot, 'src', 'app', 'not-found.tsx'),
        'import \'./not-found.css\';\nexport default function Missing() {\n  return <h1 className="nf">Missing</h1>;\n}\n',
      );
      writeFileSync(join(projectRoot, 'src', 'app', 'not-found.css'), '.nf { color: gray; }\n');

      withContext(contextPath, { mode: 'serve', devClient: true });
      expectCompleteEvaluation(await runHook(projectRoot, contextPath));
      const sheets = JSON.parse(readFileSync(join(projectRoot, '.gen', 'putnami-dev', 'stylesheets.json'), 'utf8'));
      expect(Object.keys(sheets)).toEqual(['entry#0', 'src/app/page.tsx#0']);
      const styles = readFileSync(join(projectRoot, '.gen', 'src', 'app', '.react-styles.gen.ts'), 'utf8');
      expect(styles).toContain('import cssModule0 from "../../../src/app/page.module.css";');
      // The page's route loads the stylesheet of the page's module, and every page the entry's own.
      const application = readFileSync(join(projectRoot, '.gen', 'src', 'app', '.react-application.gen.tsx'), 'utf8');
      expect(application).toMatch(
        /\.reactStylesheets\(\{"[^"]+":\["\/react\/[^"]+\.css"\]\}, \["\/react\/eager\.[^"]+\.css"\]\)/,
      );
    },
    120_000,
  );
  specTest(
    'a build ships the production client even when it is asked for a development client',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'dev-hot-update',
      check: 'the-production-entry-carries-no-hot-update-code',
    },
    async () => {
      const { projectRoot, contextPath } = createProject();
      linkConsumerDependencies(projectRoot);
      mkdirSync(join(projectRoot, 'src', 'app'), { recursive: true });
      writeFileSync(
        join(projectRoot, 'src', 'app', 'page.tsx'),
        'export default function HomePage() {\n  return <h1>Home</h1>;\n}\n',
      );
      withContext(contextPath, { mode: 'build', devClient: true });
      const result = await runHook(projectRoot, contextPath);
      expect(Object.keys(result.summary.data?.assets ?? {}).length).toBeGreaterThan(0);
      expect(existsSync(join(projectRoot, '.gen', 'putnami-dev'))).toBe(false);
      expect(readFileSync(join(projectRoot, '.gen', 'src', 'app', '.react-client.gen.tsx'), 'utf8')).not.toContain(
        'import.meta.hot',
      );
    },
    120_000,
  );
  specTest(
    'registers the layouts of every scan root before the pages, errors and not-found pages of any',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'route-graph',
      check: 'the-route-graph-does-not-depend-on-the-registration-order',
    },
    async () => {
      const { projectRoot, contextPath } = createProject();
      linkConsumerDependencies(projectRoot);
      // The scan root with the pages, the error and the not-found page comes
      // before the one with their layout.
      mkdirSync(join(projectRoot, 'conf'));
      writeFileSync(
        join(projectRoot, 'conf', '.env.yaml'),
        'putnami:\n  react:\n    scanRoots:\n      - path: src/pages\n      - path: src/layouts\n',
      );
      const files: Record<string, string> = {
        'src/pages/w/[workspace]/page.tsx': 'export default function Page() {\n  return <h1>Workspace</h1>;\n}\n',
        'src/pages/w/[workspace]/error.tsx': 'export default function Failed() {\n  return <h1>Failed</h1>;\n}\n',
        'src/pages/w/[workspace]/not-found.tsx': 'export default function Missing() {\n  return <h1>Missing</h1>;\n}\n',
        'src/layouts/w/[workspace]/layout.tsx':
          "import { Outlet } from '@putnami/web';\nexport default function Layout() {\n  return <Outlet />;\n}\n",
      };
      for (const [path, source] of Object.entries(files)) {
        mkdirSync(join(projectRoot, path, '..'), { recursive: true });
        writeFileSync(join(projectRoot, path), source);
      }

      expectCompleteEvaluation(await runHook(projectRoot, contextPath));

      const application = readFileSync(join(projectRoot, '.gen', 'src', 'app', '.react-application.gen.tsx'), 'utf8');
      const layoutAt = application.indexOf(".reactLayout('/w/:workspace'");
      expect(layoutAt).toBeGreaterThan(-1);
      for (const registration of [
        ".reactPage('/w/:workspace'",
        ".reactError('/w/:workspace'",
        ".reactNotFound('/w/:workspace'",
      ]) {
        expect(application.indexOf(registration)).toBeGreaterThan(layoutAt);
      }
    },
    120_000,
  );
});
