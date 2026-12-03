/**
 * The AGENTS.md of a project rendered from a Bun template leads an agent to
 * the local documentation on its first try: every path it names exists in the
 * rendered project once the packages its package.json declares are installed
 * where a workspace installs them, under the project's own node_modules. A
 * package the project does not declare yet is named with the commands that
 * add it, and its pages exist in the package this repository publishes.
 */
import { afterAll, describe, expect, test } from 'bun:test';
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  declaredDependencies,
  discoverTemplates,
  disposeProject,
  findWorkspaceRoot,
  prepareProject,
  type RenderedProject,
  readPackageJson,
  TYPESCRIPT_EXTENSION,
} from './harness';

const proofDir = dirname(import.meta.dir);
const root = findWorkspaceRoot(proofDir);
const templates = discoverTemplates(dirname(proofDir), TYPESCRIPT_EXTENSION);

/** The templates whose AGENTS.md this proof reads. */
const GUIDED_TEMPLATES = new Set(['typescript-server', 'typescript-web', 'typescript-web-database']);

/**
 * The size bound of each web template's guidance, so its start here stays
 * short, and the feature whose check this proof observes for it.
 */
const STARTS_HERE: Record<string, { feature: string; maxBytes: number }> = {
  'typescript-web': { feature: 'typescript/web-template', maxBytes: 5 * 1024 },
  'typescript-web-database': { feature: 'typescript/web-database-template', maxBytes: 3 * 1024 },
};

const FRAMEWORK_PATH = /^node_modules\/(@putnami\/[^/]+)\/(.+)$/;

/** A path the guidance names: a code span that holds a slash and no space. */
function namedPaths(markdown: string): { line: string; path: string }[] {
  const paths: { line: string; path: string }[] = [];
  for (const line of markdown.split('\n')) {
    for (const match of line.matchAll(/`([^`\s]+)`/g)) {
      const span = match[1] as string;
      if (
        span.includes('/') &&
        span !== 'doc/' &&
        !span.startsWith('@') &&
        !span.includes('<') &&
        !span.startsWith('.')
      ) {
        paths.push({ line, path: span });
      }
    }
  }
  return paths;
}

/**
 * Resolves each named path against the project. A bare `doc/<page>` follows
 * the package an earlier span of the same line named.
 */
function resolvedPaths(markdown: string): { path: string; pkg?: string; inPackage?: string }[] {
  const out: { path: string; pkg?: string; inPackage?: string }[] = [];
  let lastLine = '';
  let lastPackage: string | undefined;
  for (const { line, path } of namedPaths(markdown)) {
    if (line !== lastLine) {
      lastLine = line;
      lastPackage = undefined;
    }
    const framework = FRAMEWORK_PATH.exec(path);
    if (framework) {
      lastPackage = framework[1];
      out.push({ path, pkg: framework[1], inPackage: framework[2] });
    } else if (path.startsWith('doc/') && lastPackage) {
      out.push({ path: `node_modules/${lastPackage}/${path}`, pkg: lastPackage, inPackage: path });
    } else {
      out.push({ path });
    }
  }
  return out;
}

/** The directory of a @putnami package in this repository. */
function frameworkDir(pkg: string): string {
  return join(root, 'typescript', 'framework', pkg.slice('@putnami/'.length));
}

function missingPaths(rendered: RenderedProject): string[] {
  const markdown = readFileSync(join(rendered.project, 'AGENTS.md'), 'utf8');
  const declared = declaredDependencies(readPackageJson(rendered.project));
  const missing: string[] = [];
  for (const { path, pkg, inPackage } of resolvedPaths(markdown)) {
    if (pkg && !(pkg in declared)) {
      // Not installed yet: the guidance says how to add it, and the page is
      // one the package ships.
      if (!markdown.includes('putnami deps add <package>') || !markdown.includes('bun add <package>')) {
        missing.push(`${path} (${pkg} is not declared, and the guidance does not say how to add it)`);
      }
      if (!existsSync(join(frameworkDir(pkg), inPackage as string))) {
        missing.push(`${path} (${pkg} ships no ${inPackage})`);
      }
      continue;
    }
    if (!existsSync(join(rendered.project, path))) {
      missing.push(path);
    }
  }
  return missing;
}

const rendered: RenderedProject[] = [];
afterAll(() => {
  for (const project of rendered) disposeProject(project);
});

describe('the AGENTS.md of a rendered project', () => {
  test('the proof finds the guided templates', () => {
    expect(templates.filter((t) => GUIDED_TEMPLATES.has(t.name)).map((t) => t.name)).toEqual([
      'typescript-server',
      'typescript-web',
      'typescript-web-database',
    ]);
  });

  for (const template of templates.filter((t) => GUIDED_TEMPLATES.has(t.name))) {
    const body = () => {
      const project = prepareProject(root, proofDir, template);
      rendered.push(project);
      const markdown = readFileSync(join(project.project, 'AGENTS.md'), 'utf8');
      expect(resolvedPaths(markdown).length).toBeGreaterThan(0);
      expect(missingPaths(project)).toEqual([]);
      const startsHere = STARTS_HERE[template.name];
      if (startsHere) {
        expect(markdown).toContain('## Start here');
        expect(Buffer.byteLength(markdown)).toBeLessThanOrEqual(startsHere.maxBytes);
      }
    };
    const name = `${template.name}: every path it names exists once its packages are installed`;
    const startsHere = STARTS_HERE[template.name];
    if (startsHere) {
      specTest(
        name,
        {
          feature: startsHere.feature,
          requirement: 'its-agent-guidance-starts-here',
          check: 'every-path-its-agents-md-names-exists',
        },
        body,
      );
    } else {
      test(name, body);
    }
  }

  test('reads only pages the proof declares as inputs', () => {
    const patterns = new Set(
      (
        JSON.parse(readFileSync(join(proofDir, 'putnami.json'), 'utf8')) as {
          options?: { test?: { filePatterns?: string[] } };
        }
      ).options?.test?.filePatterns ?? [],
    );
    for (const template of templates.filter((t) => GUIDED_TEMPLATES.has(t.name))) {
      const markdown = readFileSync(join(template.dir, 'AGENTS.md'), 'utf8');
      for (const { pkg, inPackage } of resolvedPaths(markdown)) {
        if (!pkg) continue;
        const dir = `../../framework/${pkg.slice('@putnami/'.length)}`;
        const pattern = inPackage?.startsWith('doc/') ? `${dir}/doc/*.md` : `${dir}/${inPackage}`;
        expect({ pkg, inPackage, declared: patterns.has(pattern) }).toEqual({ pkg, inPackage, declared: true });
      }
    }
  });
});
