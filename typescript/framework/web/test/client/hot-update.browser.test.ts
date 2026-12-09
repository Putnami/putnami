/**
 * The development entry under Bun's own dev server, in a real browser: Bun's
 * hot updates, `import.meta.hot.accept` and React Fast Refresh together.
 *
 * It generates the development entry of a small project, serves it with an
 * HTML import and `development: { hmr: true }`, opens it in a headless
 * Chromium driven over the DevTools protocol, edits a component and then the
 * page module, and checks that each edit applies without a reload and keeps
 * the page's state. A Bun upgrade that changes any of the three shows here.
 * It needs a Chromium: `PUTNAMI_TEST_CHROME`, Playwright's, or one on the
 * PATH. A host without one, such as the CI image, skips it, never passes it.
 * It is not one of the requirement's checks, since CI cannot run it: the
 * headless checks prove the requirement everywhere, and a local gate on a host
 * with a Chromium runs this test too.
 */
import { afterAll, describe, expect, setDefaultTimeout, test } from 'bun:test';
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { ReactClientGenerator } from '../../src/ssr/generator/react-client.generator';
import { CHROME, openBrowser } from '../utils/chromium';

// A browser, a dev server and file watches: size the timeout for a loaded CI host.
setDefaultTimeout(120_000);

const packageRoot = join(import.meta.dir, '..', '..');

const roots: string[] = [];
afterAll(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

/** A project with one page that counts, and a component it renders. */
function makeProject(): string {
  const project = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-web-hot-')));
  roots.push(project);
  const modules = join(project, 'node_modules');
  mkdirSync(join(modules, '@putnami'), { recursive: true });
  symlinkSync(packageRoot, join(modules, '@putnami', 'web'), 'junction');
  for (const name of ['react', 'react-dom', 'react-refresh']) {
    symlinkSync(join(packageRoot, 'node_modules', name), join(modules, name), 'junction');
  }
  mkdirSync(join(project, 'src', 'app'), { recursive: true });
  mkdirSync(join(project, 'src', 'components'), { recursive: true });
  writeFileSync(join(project, 'package.json'), JSON.stringify({ name: 'hot-fixture', private: true }));
  writeFileSync(
    join(project, 'src', 'components', 'label.tsx'),
    'export function Label() {\n  return <p id="label">one</p>;\n}\n',
  );
  writeFileSync(
    join(project, 'src', 'app', 'page.tsx'),
    [
      "import { page, useState } from '@putnami/web';",
      "import { Label } from '../components/label';",
      '',
      'export default page().render(function Home() {',
      '  const [count, setCount] = useState(0);',
      '  return (',
      '    <main>',
      '      <button id="add" onClick={() => setCount((value: number) => value + 1)}>add</button>',
      '      <span id="count">{count}</span>',
      '      <Label />',
      '      <p id="title">first</p>',
      '    </main>',
      '  );',
      '});',
      '',
    ].join('\n'),
  );
  return project;
}

/** Writes the development entry generation writes under putnami-dev, and a page that loads it. */
function writeEntry(project: string): string {
  const saved = process.env['PUTNAMI_PROJECT_ROOT'];
  process.env['PUTNAMI_PROJECT_ROOT'] = project;
  try {
    const app = join(project, 'src', 'app');
    const generator = new ReactClientGenerator(
      join(project, '.gen', 'src', 'app', '.react-client.gen.tsx'),
      'src/app',
      app,
      true,
    );
    expect(generator.refreshRuntime).toBe(true);
    generator.addPage('page.tsx', { relativeGenDir: '../../../src/app', scannedDir: app });
    generator.write();
  } finally {
    if (saved === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
    else process.env['PUTNAMI_PROJECT_ROOT'] = saved;
  }
  const html = join(project, '.gen', 'index.html');
  writeFileSync(
    html,
    '<!doctype html><html><head></head><body><div id="root"></div><script type="module" src="./src/app/.react-client.gen.tsx"></script></body></html>\n',
  );
  return html;
}

describe('the development entry in a browser', () => {
  // Without a Chromium the test is skipped, never passed.
  const run = CHROME ? test : test.skip;
  run('applies a component edit and a page edit without a reload, keeping the state', async () => {
    const project = makeProject();
    const html = writeEntry(project);
    const server = Bun.serve({
      port: 0,
      hostname: '127.0.0.1',
      development: { hmr: true, console: false },
      routes: { '/': (await import(html)).default },
      fetch: () => new Response('not found', { status: 404 }),
    });
    const page = await openBrowser(CHROME as string, `http://127.0.0.1:${server.port}/`);
    try {
      const count = "document.querySelector('#count')?.textContent";
      await page.waitFor(count, '0', 'the page');
      await page.evaluate(
        "window.__notReloaded = true; document.querySelector('#add').click(); document.querySelector('#add').click()",
      );
      await page.waitFor(count, '2', 'the count');

      const label = join(project, 'src', 'components', 'label.tsx');
      writeFileSync(label, readFileSync(label, 'utf8').replace('one', 'two'));
      await page.waitFor("document.querySelector('#label')?.textContent", 'two', 'the component edit');
      expect(await page.evaluate(count)).toBe('2');

      const home = join(project, 'src', 'app', 'page.tsx');
      writeFileSync(home, readFileSync(home, 'utf8').replace('first', 'second'));
      await page.waitFor("document.querySelector('#title')?.textContent", 'second', 'the page edit');
      expect(await page.evaluate(count)).toBe('2');
      expect(await page.evaluate('window.__notReloaded === true')).toBe(true);
    } finally {
      await page.close();
      await server.stop(true);
    }
  });
});
