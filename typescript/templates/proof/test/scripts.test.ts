/**
 * Each script a TypeScript template declares runs a bin its own dependencies
 * ship, so `bun dev` in a project created from it starts with nothing else
 * installed: no global command, no Putnami CLI.
 */
import { describe, expect, test } from 'bun:test';
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { declaredDependencies, discoverTemplates, TYPESCRIPT_EXTENSION } from './harness';

const proofDir = dirname(import.meta.dir);
const templates = discoverTemplates(dirname(proofDir), TYPESCRIPT_EXTENSION);

/** The bins the packages `dependencies` names ship, as this project installs them. */
function shippedBins(dependencies: Record<string, string>): Set<string> {
  const bins = new Set<string>();
  for (const name of Object.keys(dependencies)) {
    const manifest = join(proofDir, 'node_modules', name, 'package.json');
    if (!existsSync(manifest)) continue;
    const bin = (JSON.parse(readFileSync(manifest, 'utf8')) as { bin?: string | Record<string, string> }).bin;
    if (typeof bin === 'string') bins.add(name.split('/').pop() as string);
    else for (const key of Object.keys(bin ?? {})) bins.add(key);
  }
  return bins;
}

describe('template scripts', () => {
  test('the server and web templates declare bun dev', () => {
    for (const name of ['typescript-server', 'typescript-web', 'typescript-web-database']) {
      const template = templates.find((t) => t.name === name);
      expect(template).toBeDefined();
      const pkg = JSON.parse(readFileSync(join(template?.dir as string, 'package.json.template'), 'utf8'));
      expect(pkg.scripts?.dev).toBe('putnami-dev');
    }
  });

  for (const template of templates) {
    test(`${template.name}: each script runs a bin its dependencies ship`, () => {
      const pkg = JSON.parse(readFileSync(join(template.dir, 'package.json.template'), 'utf8')) as {
        scripts?: Record<string, string>;
        dependencies?: Record<string, string>;
        devDependencies?: Record<string, string>;
      };
      const bins = shippedBins(declaredDependencies(pkg));
      for (const [script, command] of Object.entries(pkg.scripts ?? {})) {
        const program = command.trim().split(/\s+/)[0] as string;
        expect({ script, program, shipped: bins.has(program) }).toEqual({ script, program, shipped: true });
      }
    });
  }
});
