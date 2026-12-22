import { afterAll, describe, expect } from 'bun:test';
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { runClientBuild } from '../../src/ssr/generator/client-build.worker';

// A stylesheet's absolute url() names a file of the static folder, as `public/fonts/inter.woff2`
// served at `/fonts/inter.woff2`: the client build leaves it as written and still bundles a
// relative one.

const packageRoot = resolve(import.meta.dir, '..', '..');
// Under node_modules, which git ignores: an interrupted run leaves no file in the tree.
const testRoot = join(packageRoot, 'node_modules', '.putnami-test');
mkdirSync(testRoot, { recursive: true });
const workDir = mkdtempSync(join(testRoot, 'static-css-urls-'));

describe('absolute CSS url()', () => {
  afterAll(() => rmSync(workDir, { recursive: true, force: true }));

  specTest(
    'leaves an absolute url() of a stylesheet and of a CSS Module to the static folder',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'stylesheets-compile-at-build-time',
      check: 'an-absolute-css-url-is-left-to-the-static-folder',
    },
    async () => {
      writeFileSync(
        join(workDir, 'fonts.css'),
        '@font-face { font-family: Inter; src: url(/fonts/inter/x.woff2) format("woff2"); }\n' +
          '.hero { background: url("/img/hero.png"); }\n.dot { background: url(./dot.png); }\n',
      );
      writeFileSync(join(workDir, 'dot.png'), 'x');
      writeFileSync(join(workDir, 'card.module.css'), '.card { background: url(/img/card.png); }\n');
      const entry = join(workDir, 'entry.ts');
      writeFileSync(
        entry,
        "import './fonts.css';\nimport card from './card.module.css';\nglobalThis.card = card.card;\n",
      );
      const outdir = join(workDir, 'out');
      const report = await runClientBuild({
        entrypoint: entry,
        outdir,
        entryNaming: 'entry.[ext]',
        reportPath: join(workDir, 'report.json'),
        projectRoot: packageRoot,
      });

      const css = readdirSync(outdir)
        .filter((name) => name.endsWith('.css'))
        .map((name) => readFileSync(join(outdir, name), 'utf8'))
        .join('\n');
      expect(css).toContain('url(/fonts/inter/x.woff2)');
      expect(css).toContain('url(/img/hero.png)');
      expect(css).toContain('url(/img/card.png)');
      // A relative url() is still the bundle's.
      expect(css).not.toContain('./dot.png');
      expect(Object.keys(report.cssModules)).toHaveLength(1);
    },
  );
});
