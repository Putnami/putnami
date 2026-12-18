import { afterEach, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { installedOverBuiltinPlugin } from '../../src/ssr/generator/installed-over-builtin';

describe('an installed package named after a Node.js builtin', () => {
  const dirs: string[] = [];
  afterEach(() => {
    for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
  });

  function project(): string {
    const dir = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-installed-builtin-')));
    dirs.push(dir);
    const pkg = join(dir, 'node_modules', 'punycode');
    mkdirSync(pkg, { recursive: true });
    writeFileSync(
      join(pkg, 'package.json'),
      JSON.stringify({ name: 'punycode', version: '2.3.1', main: 'punycode.js' }),
    );
    writeFileSync(join(pkg, 'punycode.js'), 'module.exports = { toUnicode: (s) => "installed:" + s };\n');
    writeFileSync(join(dir, 'entry.ts'), 'import { toUnicode } from "punycode";\nconsole.log(toUnicode("x"));\n');
    return dir;
  }

  it("resolves to the package, not Bun's browser polyfill of the builtin", async () => {
    const dir = project();
    const result = await Bun.build({
      entrypoints: [join(dir, 'entry.ts')],
      target: 'browser',
      plugins: [installedOverBuiltinPlugin(dir)!],
    });
    expect(result.success).toBe(true);
    expect(await result.outputs[0]!.text()).toContain('installed:');
  });

  it('fails without it, as the browser build did', async () => {
    const dir = project();
    const failed = await Bun.build({ entrypoints: [join(dir, 'entry.ts')], target: 'browser', throw: false });
    expect(failed.success).toBe(false);
  });

  it('registers nothing for a project that installs no package named after a builtin', () => {
    const dir = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-installed-builtin-')));
    dirs.push(dir);
    expect(installedOverBuiltinPlugin(dir)).toBeUndefined();
  });

  it('keeps a node: specifier on the builtin', async () => {
    const dir = project();
    writeFileSync(join(dir, 'entry.ts'), 'import { EventEmitter } from "node:events";\nconsole.log(EventEmitter);\n');
    const result = await Bun.build({
      entrypoints: [join(dir, 'entry.ts')],
      target: 'browser',
      plugins: [installedOverBuiltinPlugin(dir)!],
    });
    expect(result.success).toBe(true);
    expect(await result.outputs[0]!.text()).not.toContain('installed:');
  });
  it("takes the package's browser entry, not its Node.js one", async () => {
    const dir = project();
    const pkg = join(dir, 'node_modules', 'punycode');
    writeFileSync(
      join(pkg, 'package.json'),
      JSON.stringify({ name: 'punycode', main: 'punycode.js', browser: 'browser.js' }),
    );
    writeFileSync(join(pkg, 'browser.js'), 'module.exports = { toUnicode: (s) => "browser:" + s };\n');
    const result = await Bun.build({
      entrypoints: [join(dir, 'entry.ts')],
      target: 'browser',
      plugins: [installedOverBuiltinPlugin(dir)!],
    });
    expect(result.success).toBe(true);
    expect(await result.outputs[0]!.text()).toContain('browser:');
  });

  it('leaves the polyfill to a package with no entry, such as a placeholder', async () => {
    const dir = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-installed-builtin-')));
    dirs.push(dir);
    const pkg = join(dir, 'node_modules', 'crypto');
    mkdirSync(pkg, { recursive: true });
    writeFileSync(join(pkg, 'package.json'), JSON.stringify({ name: 'crypto', version: '1.0.1' }));
    writeFileSync(join(dir, 'entry.ts'), 'import { createHash } from "crypto";\nconsole.log(createHash);\n');
    const result = await Bun.build({
      entrypoints: [join(dir, 'entry.ts')],
      target: 'browser',
      plugins: [installedOverBuiltinPlugin(dir)!],
      throw: false,
    });
    expect(result.logs.map(String).join('\n')).not.toContain('Cannot find module');
  });

  it('ignores a package Bun ships under a builtin name, such as ws', () => {
    const dir = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-installed-builtin-')));
    dirs.push(dir);
    const pkg = join(dir, 'node_modules', 'ws');
    mkdirSync(pkg, { recursive: true });
    writeFileSync(join(pkg, 'package.json'), JSON.stringify({ name: 'ws', main: 'index.js' }));
    writeFileSync(join(pkg, 'index.js'), 'module.exports = {};\n');
    expect(installedOverBuiltinPlugin(dir)).toBeUndefined();
  });
  it('gives a require() the CommonJS entry and an import the module entry', async () => {
    const dir = project();
    const pkg = join(dir, 'node_modules', 'punycode');
    writeFileSync(
      join(pkg, 'package.json'),
      JSON.stringify({ name: 'punycode', main: 'punycode.js', module: 'punycode.es6.js' }),
    );
    writeFileSync(join(pkg, 'punycode.js'), 'module.exports = { ucs2: { decode: () => "cjs" } };\n');
    writeFileSync(
      join(pkg, 'punycode.es6.js'),
      'export const toUnicode = () => "esm";\nexport default { ucs2: {} };\n',
    );
    writeFileSync(join(dir, 'required.js'), 'module.exports = require("punycode").ucs2.decode();\n');
    writeFileSync(
      join(dir, 'entry.ts'),
      'import { toUnicode } from "punycode";\nimport r from "./required.js";\nconsole.log(toUnicode(), r);\n',
    );
    const result = await Bun.build({
      entrypoints: [join(dir, 'entry.ts')],
      target: 'browser',
      plugins: [installedOverBuiltinPlugin(dir)!],
    });
    expect(result.success).toBe(true);
    const text = await result.outputs[0]!.text();
    expect(text).toContain('"cjs"');
    expect(text).toContain('"esm"');
  });
});
