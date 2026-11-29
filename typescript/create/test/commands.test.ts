/**
 * Every Bun command a created project is told to run exists in it: the bin's
 * output, each template's README and AGENTS.md, this package's README and
 * AI.md, and the getting-started page name only Bun built-ins and scripts of
 * the rendered package.json.
 */
import { describe, expect, test } from 'bun:test';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../src/cli';
import { renderTemplate } from '../src/render';
import { TEMPLATES } from '../src/templates';
import { pinnedFixture } from './fixtures';

/** The Bun subcommands that run no package.json script. */
const BUILTINS = new Set([
  'add',
  'build',
  'create',
  'i',
  'init',
  'install',
  'link',
  'pm',
  'remove',
  'test',
  'upgrade',
  'x',
]);

const projectDir = join(import.meta.dir, '..');
const gettingStarted = join(projectDir, '..', 'doc', 'framework', '00-getting-started.md');

/** The script each `bun <name>` or `bun run <name>` in `text` runs; built-ins name none. */
export function scriptsNamed(text: string): string[] {
  const names = new Set<string>();
  for (const match of text.matchAll(/\bbun (run )?([a-z][\w:-]*)/g)) {
    const name = match[2] as string;
    if (match[1] !== undefined || !BUILTINS.has(name)) {
      names.add(name);
    }
  }
  return [...names].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
}

function scriptsOf(packageJson: string): string[] {
  return Object.keys((JSON.parse(packageJson) as { scripts?: Record<string, string> }).scripts ?? {});
}

const vars = {
  projectName: 'app',
  projectPath: '.',
  projectModule: 'app',
  putnamiVersion: '0.6.0',
  workspaceRelativePath: '.',
};

function binOutput(): string {
  const cwd = mkdtempSync(join(tmpdir(), 'putnami-create-commands-'));
  try {
    const out: string[] = [];
    const versions = pinnedFixture();
    expect(
      run(['app'], { out: (line) => out.push(line), err: () => {}, cwd }, () => ({ version: '0.6.0', versions })),
    ).toBe(0);
    return out.join('\n');
  } finally {
    rmSync(cwd, { recursive: true, force: true });
  }
}

describe('the Bun commands a created project is told to run', () => {
  test('finds the scripts a text names, and no built-in', () => {
    expect(scriptsNamed('bun install, bun dev, bun test, bun run build, bunx @putnami/create, Bun alone')).toEqual([
      'build',
      'dev',
    ]);
  });

  for (const [short, template] of Object.entries(TEMPLATES)) {
    test(`each one the ${short} template names is a script of its package.json`, () => {
      const rendered = renderTemplate(template, vars);
      const scripts = scriptsOf(rendered['package.json'] as string);
      const sources: Record<string, string> = {
        [`the ${short} template README.md`]: rendered['README.md'] ?? '',
        [`the ${short} template AGENTS.md`]: rendered['AGENTS.md'] ?? '',
        'the bin output': binOutput(),
        'typescript/create/README.md': readFileSync(join(projectDir, 'README.md'), 'utf8'),
        'typescript/create/AI.md': readFileSync(join(projectDir, 'AI.md'), 'utf8'),
        'typescript/doc/framework/00-getting-started.md': readFileSync(gettingStarted, 'utf8'),
      };
      // Every source with a missing script, so one run names them all.
      const missing: Record<string, string[]> = {};
      for (const [source, text] of Object.entries(sources)) {
        const absent = scriptsNamed(text).filter((name) => !scripts.includes(name));
        if (absent.length > 0) {
          missing[source] = absent;
        }
      }
      expect(missing).toEqual({});
    });
  }
});
