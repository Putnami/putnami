/**
 * The compile script, bun-compile.ts: the bunfig.toml keys it applies as
 * `bun build --config` does, and the values it gives the ES modules that
 * import react, react-dom or react-router.
 */
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, setDefaultTimeout } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import {
  bundleConfig,
  bunfigBuildOptions,
  parseCompileArguments,
  reactValues,
  requiresSpecifier,
} from '../../src/build/bun-compile';
import { checkCompiledStart, compile, hostCompileTarget } from '../../src/build/compile';

// The end-to-end case compiles an executable.
setDefaultTimeout(60_000);

const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'compile-script' } as const;

let root: string;

beforeEach(() => {
  // Bun resolves real paths: on macOS the temporary directory is a link.
  root = realpathSync(mkdtempSync(join(tmpdir(), 'bun-compile-')));
});

afterEach(() => {
  rmSync(root, { recursive: true, force: true });
});

function write(files: Record<string, string>): void {
  for (const [path, content] of Object.entries(files)) {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), content);
  }
}

/**
 * Runs bun from dir, with the environment of this process, and answers its
 * stdout; a failure throws. A bundle names its modules by their path from the
 * working directory, and picks its JSX runtime from NODE_ENV: from this
 * process's directory and environment, `bun build` writes what an in-process
 * Bun.build writes.
 */
function bun(args: string[], dir: string = root, env: Record<string, string | undefined> = process.env): string {
  const result = Bun.spawnSync([process.execPath, ...args], { cwd: dir, env });
  if (result.exitCode !== 0) throw new Error(`bun ${args.join(' ')}: ${result.stderr.toString()}`);
  return result.stdout.toString();
}

/** The compile script. */
const SCRIPT = join(import.meta.dir, '../../src/build/bun-compile.ts');

/** Bundles argv[2] with the bunfig.toml argv[3] into argv[4], with the configuration of the script argv[1]. */
const BUNDLE = `
const [script, entry, config, outdir] = process.argv.slice(1);
const { bundleConfig } = await import(script);
const result = await Bun.build({ ...(await bundleConfig({ entry, config })), outdir });
if (!result.success) throw new Error(result.logs.map(String).join('\\n'));
`;

/** Bundles entry into outdir with Bun.build, as the script configures it, with or without its plugin. */
async function bundle(entry: string, outdir: string, options: { config?: string; plugin?: boolean } = {}) {
  const config = await bundleConfig({ entry: join(root, entry), config: options.config && join(root, options.config) });
  const result = await Bun.build({
    ...config,
    outdir: join(root, outdir),
    plugins: options.plugin === false ? [] : config.plugins,
  });
  if (!result.success) throw new Error(result.logs.map(String).join('\n'));
  return readFileSync(join(root, outdir, entry.replace(/^.*\//, '').replace(/\.[jt]sx?$/, '.js')), 'utf8');
}

describe('bunfigBuildOptions', () => {
  it('maps the build keys of a bunfig.toml to Bun.build options', () => {
    const options = bunfigBuildOptions(
      [
        'external = "left-pad"',
        'jsx = "react"',
        'jsxFactory = "h"',
        'jsxFragment = "Fragment"',
        'jsxImportSource = "preact"',
        'macros = false',
        'logLevel = "error"',
        'origin = "https://example.test"',
        '[define]',
        'FLAG = "true"',
        '[loader]',
        '".txt" = "file"',
        '[bundle]',
        'outdir = "elsewhere"',
        '[install]',
        'linker = "isolated"',
      ].join('\n'),
    );
    expect(options).toEqual({
      external: ['left-pad'],
      jsx: { runtime: 'classic', factory: 'h', fragment: 'Fragment', importSource: 'preact' },
      macros: false,
      define: { FLAG: 'true' },
      loader: { '.txt': 'file' },
    });
    expect(bunfigBuildOptions('jsx = "react-jsxDEV"').jsx).toEqual({ runtime: 'automatic', development: true });
    expect(bunfigBuildOptions('jsx = "react-jsx"').jsx).toEqual({ runtime: 'automatic', development: false });
    expect(bunfigBuildOptions('[test]\nroot = "test"\n')).toEqual({});
  });

  it('refuses the build keys the compile does not apply, and malformed values', () => {
    expect(() => bunfigBuildOptions('[macros]\nx = { y = "z" }')).toThrow(
      'the compile does not apply a table of macros',
    );
    expect(() => bunfigBuildOptions('[bundle]\nentryPoints = ["a.ts"]')).toThrow('does not apply [bundle] entryPoints');
    expect(() => bunfigBuildOptions('[bundle.packages]\nreact = false')).toThrow('does not apply [bundle] packages');
    expect(() => bunfigBuildOptions('define = 1')).toThrow('define must be a table of strings');
    expect(() => bunfigBuildOptions('external = [1]')).toThrow('external must be a string or an array of strings');
    expect(() => bunfigBuildOptions('jsx = "solid"')).toThrow("jsx must be 'react', 'react-jsx' or 'react-jsxDEV'");
  });

  specTest(
    'applies a bunfig.toml as bun build --config does',
    { ...SPEC, check: 'the-compile-applies-the-bunfig-as-bun-build-does' },
    async () => {
      write({
        'src/main.tsx': [
          "import text from './note.txt';",
          "import pad from 'left-pad';",
          'declare const FLAG: string;',
          'const h = (type: unknown, props: unknown) => ({ type, props });',
          "const Fragment = 'Fragment';",
          'const element = <b>{FLAG}<></></b>;',
          'console.log(JSON.stringify(element), text, pad, h, Fragment, process.env.NODE_ENV);',
          '',
        ].join('\n'),
        'src/note.txt': 'note\n',
        'tsconfig.json': '{"compilerOptions":{}}',
        'node_modules/left-pad/package.json': '{"name":"left-pad","main":"index.js"}',
        'node_modules/left-pad/index.js': 'module.exports = (s) => s;\n',
        // An ES module runtime, which the plugin leaves to Bun: this case compares the bunfig keys alone.
        'node_modules/react/package.json':
          '{"name":"react","exports":{"./jsx-runtime":"./runtime.js","./jsx-dev-runtime":"./runtime.js"}}',
        'node_modules/react/runtime.js':
          'export const jsx = (type, props) => ({ type, props }); export const jsxs = jsx; export const jsxDEV = jsx; export const Fragment = "F";\n',
        'node_modules/jsx-source/package.json':
          '{"name":"jsx-source","exports":{"./jsx-runtime":"./runtime.js","./jsx-dev-runtime":"./runtime.js"}}',
        'node_modules/jsx-source/runtime.js':
          'export const jsx = (type, props) => ({ type, props }); export const jsxs = jsx; export const jsxDEV = jsx; export const Fragment = "F";\n',
      });
      const bunfigs: Record<string, string> = {
        define: '[define]\nFLAG = "\\"from-bunfig\\""\n"process.env.NODE_ENV" = "\\"staging\\""\n',
        loader: '[loader]\n".txt" = "file"\n',
        external: 'external = ["left-pad"]\n',
        classic: 'jsx = "react"\njsxFactory = "h"\njsxFragment = "Fragment"\n',
        development: 'jsx = "react-jsxDEV"\njsxImportSource = "jsx-source"\n',
        neutral: 'logLevel = "error"\norigin = "https://example.test"\n[install]\nlinker = "isolated"\n',
      };
      // Both bundles run as the compile does: in a bun of their own, with
      // NODE_ENV=production, which picks the JSX runtime.
      const env = { ...process.env, NODE_ENV: 'production' };
      for (const [name, bunfig] of Object.entries(bunfigs)) {
        write({ [`${name}.toml`]: bunfig });
        const [entry, config] = [join(root, 'src/main.tsx'), join(root, `${name}.toml`)];
        const cli = join(root, `cli-${name}`);
        const ours = join(root, `ours-${name}`);
        bun(
          ['build', `--config=${config}`, '--env=disable', '--format=esm', '--target=bun', entry, '--outdir', cli],
          root,
          env,
        );
        bun(['-e', BUNDLE, SCRIPT, entry, config, ours], root, env);
        expect({ name, bundle: readFileSync(join(ours, 'main.js'), 'utf8') }).toEqual({
          name,
          bundle: readFileSync(join(cli, 'main.js'), 'utf8'),
        });
      }
    },
  );
});

describe('requiresSpecifier', () => {
  it('tells a require() of the specifier from an import', () => {
    expect(requiresSpecifier('var React = require("react");', 'react')).toBe(true);
    expect(requiresSpecifier('require( `react` )', 'react')).toBe(true);
    expect(requiresSpecifier("require.resolve('react/jsx-runtime', {})", 'react/jsx-runtime')).toBe(true);
    expect(requiresSpecifier('module.require("react")', 'react')).toBe(true);
    expect(requiresSpecifier('require("react-dom")', 'react')).toBe(false);
    expect(requiresSpecifier('requireReact("react")', 'react')).toBe(false);
    expect(requiresSpecifier("import React from 'react';", 'react')).toBe(false);
  });
});

describe('parseCompileArguments', () => {
  it('reads the command line the compile passes', () => {
    expect(
      parseCompileArguments([
        'e.ts',
        '--outfile',
        'o',
        '--target',
        'bun-linux-x64',
        '--bytecode',
        '--splitting',
        '--config=/p/bunfig.toml',
      ]),
    ).toEqual({
      entry: 'e.ts',
      outfile: 'o',
      target: 'bun-linux-x64',
      bytecode: true,
      splitting: true,
      config: '/p/bunfig.toml',
    });
    expect(parseCompileArguments(['e.ts', '--outfile', 'o', '--target', 't'])).toEqual({
      entry: 'e.ts',
      outfile: 'o',
      target: 't',
      bytecode: false,
    });
    expect(() => parseCompileArguments(['e.ts', '--outfile', 'o'])).toThrow('usage: bun-compile.ts');
    expect(() => parseCompileArguments(['e.ts', 'f.ts', '--outfile', 'o', '--target', 't'])).toThrow(
      'unexpected argument',
    );
  });
});

describe('reactValues', () => {
  /**
   * A react whose module.exports changes after it ran, imported by an ES
   * module and required by a CommonJS one, and a react-router that sets
   * __esModule and its own default.
   */
  function writeReactFixture(): void {
    write({
      'node_modules/react/package.json':
        '{"name":"react","exports":{".":"./index.js","./jsx-runtime":"./jsx-runtime.js","./jsx-dev-runtime":"./jsx-runtime.js"}}',
      'node_modules/react/index.js':
        "exports.version = 'ran';\nexports.patch = function () { exports.version = 'patched'; };\n",
      'node_modules/react/jsx-runtime.js':
        "exports.jsx = function (type) { return { type: type }; };\nexports.jsxs = exports.jsx;\nexports.jsxDEV = exports.jsx;\nexports.Fragment = 'Fragment';\n",
      'node_modules/react-router/package.json': '{"name":"react-router","main":"index.js"}',
      'node_modules/react-router/index.js':
        "Object.defineProperty(exports, '__esModule', { value: true });\nexports.default = 'router-default';\nexports.route = 'route';\n",
      'tsconfig.json': '{"compilerOptions":{"jsx":"react-jsx"}}',
      'src/required.cjs': "module.exports = require('react');\n",
      'src/main.tsx': [
        "import React, { patch, version } from 'react';",
        "import router, { route } from 'react-router';",
        "import required from './required.cjs';",
        '',
        'patch();',
        'const element = <b>{version}</b>;',
        'console.log(JSON.stringify({ version, live: React.version, element: element.type, required: required === React, router, route }));',
        '',
      ].join('\n'),
    });
  }

  it('gives an ES module the values bun run gives it, and a require() the module itself', async () => {
    writeReactFixture();
    const ran = bun(['src/main.tsx']);
    expect(JSON.parse(ran)).toMatchObject({ version: 'ran', live: 'patched', element: 'b', required: true });

    await bundle('src/main.tsx', 'with-plugin');
    expect(bun(['with-plugin/main.js'])).toBe(ran);

    // Bun's own bundle reads each export through a getter, so it sees the
    // later assignment. Once it reads values, as `bun run` does, this fails,
    // and the plugin is no longer needed.
    await bundle('src/main.tsx', 'without-plugin', { plugin: false });
    expect(JSON.parse(bun(['without-plugin/main.js']))).toMatchObject({ version: 'patched' });
  });

  it('keeps the import of a module that sets __esModule and its own default', async () => {
    writeReactFixture();
    const plugin = reactValues(root);
    const config = await bundleConfig({ entry: join(root, 'src/main.tsx') });
    const result = await Bun.build({ ...config, plugins: [plugin], outdir: join(root, 'out') });
    expect(result.success).toBe(true);
    const output = readFileSync(join(root, 'out', 'main.js'), 'utf8');
    expect(output).toContain('react-values:node_modules%2Freact%2Findex.js');
    expect(output).not.toContain('react-values:node_modules%2Freact-router');
  });

  specTest(
    'compiles an executable that reads the React exports bun run reads',
    { ...SPEC, check: 'the-executable-reads-react-exports-as-bun-run-does' },
    async () => {
      writeReactFixture();
      const executable = await compile({
        projectRoot: root,
        entrypoint: 'src/main.tsx',
        outdir: join(root, 'dist'),
        target: hostCompileTarget(),
      });
      expect(Bun.spawnSync([executable], { cwd: root }).stdout.toString()).toBe(bun(['src/main.tsx']));
    },
  );
});

describe('splitting', () => {
  specTest(
    'compiles, with splitting, an executable that starts where bun run does, with a package imported through its root and a subpath',
    { ...SPEC, check: 'a-split-executable-evaluates-a-package-reached-two-ways-as-bun-run-does' },
    async () => {
      // A module imports `lib/v4` at startup; a module the entry imports through import() imports
      // `lib`. A bundle of a Bun older than 1.5.0 without splitting wraps lib's modules in
      // initializers the first module never calls, and the executable fails with "undefined is not
      // a constructor": the project turns splitting on.
      write({
        'node_modules/lib/package.json':
          '{"name":"lib","type":"module","exports":{".":"./index.js","./v4":"./v4/index.js"},"sideEffects":false}',
        'node_modules/lib/v4/schemas.js':
          'export function lazy(getter) { return new Lazy(getter); }\nexport const Lazy = /* @__PURE__ */ (() => class Lazy { constructor(g) { this.g = g; } })();\n',
        'node_modules/lib/v4/external.js': "export * from './schemas.js';\n",
        'node_modules/lib/v4/index.js': "export * from './external.js';\n",
        'node_modules/lib/index.js': "export * from './v4/external.js';\n",
        'src/startup.ts': "import * as v4 from 'lib/v4';\nexport const started = v4.lazy(() => 1);\n",
        'src/later.ts': "import { lazy } from 'lib';\nexport const later = lazy(() => 2);\n",
        'src/main.ts':
          "import { started } from './startup';\nconst { later } = await import('./later');\nconsole.log(typeof started, typeof later);\n",
      });
      expect(bun(['src/main.ts']).trim()).toBe('object object');
      const executable = await compile({
        projectRoot: root,
        entrypoint: 'src/main.ts',
        outdir: join(root, 'dist'),
        target: hostCompileTarget(),
        splitting: true,
      });
      const run = Bun.spawnSync([executable], { cwd: root });
      expect(run.stderr.toString()).not.toContain('is not a constructor');
      expect(run.exitCode).toBe(0);
      expect(run.stdout.toString().trim()).toBe('object object');
      // The executable embeds its chunks; a compile without the option embeds none.
      expect(readFileSync(executable).includes('/$bunfs/root/chunk-')).toBe(true);
      const unsplit = await compile({
        projectRoot: root,
        entrypoint: 'src/main.ts',
        outdir: join(root, 'unsplit'),
        target: hostCompileTarget(),
      });
      expect(readFileSync(unsplit).includes('/$bunfs/root/chunk-')).toBe(false);
      // putnami-build starts the executable once: the split one passes it, and on the Bun the
      // workspace pins, 1.5.0, the unsplit one too.
      expect(await checkCompiledStart(executable, 'PUTNAMI_START_CHECK')).toBeUndefined();
      expect(await checkCompiledStart(unsplit, 'PUTNAMI_START_CHECK')).toBeUndefined();
      // An executable that fails at start with the error of a package evaluated out of order fails
      // the check, which names the option.
      write({
        'src/crash.ts': "const Missing = Reflect.get(globalThis, 'NoSuchClass');\nconsole.log(new Missing());\n",
      });
      const crash = await compile({
        projectRoot: root,
        entrypoint: 'src/crash.ts',
        outdir: join(root, 'crash'),
        target: hostCompileTarget(),
      });
      await expect(checkCompiledStart(crash, 'PUTNAMI_START_CHECK')).rejects.toThrow(
        /is not a constructor[\s\S]*compileSplitting/,
      );
    },
  );
});

describe('staticCssUrls', () => {
  it("compiles an executable whose stylesheet's absolute url() names a file of the static folder", async () => {
    write({
      'src/fonts.css': '@font-face { font-family: Inter; src: url(/fonts/inter.woff2) format("woff2"); }\n',
      'src/main.ts': "import './fonts.css';\nconsole.log('started');\n",
    });
    const executable = await compile({
      projectRoot: root,
      entrypoint: 'src/main.ts',
      outdir: join(root, 'dist'),
      target: hostCompileTarget(),
    });
    const run = Bun.spawnSync([executable], { cwd: root });
    expect(run.stdout.toString().trim()).toBe('started');
    expect(run.exitCode).toBe(0);
  });
});
