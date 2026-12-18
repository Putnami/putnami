/**
 * The AGENTS.md of a project rendered from a Bun template leads an agent to
 * the local documentation on its first try: every path it names exists in the
 * rendered project once the packages its package.json declares are installed
 * where a workspace installs them, under the project's own node_modules. A
 * package the project does not declare yet is named with the commands that
 * add it, and its pages exist in the package this repository publishes.
 */
import { afterAll, describe, expect, test } from 'bun:test';
import { existsSync, readdirSync, readFileSync } from 'node:fs';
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
 * The size bound of each web template's AGENTS.md, a start here that points to
 * the learning page, and the feature whose check this proof observes for it.
 * typescript-web's AGENTS.md is 2 224 bytes once it names the address a test
 * runner takes.
 */
const STARTS_HERE: Record<string, { feature: string; maxBytes: number }> = {
  'typescript-web': { feature: 'typescript/web-template', maxBytes: 2304 },
  'typescript-web-database': { feature: 'typescript/web-database-template', maxBytes: 3 * 1024 },
};

/**
 * The bound of the guidance a rendered web app holds besides the learning
 * page: its AGENTS.md, its README and the app skills a workspace installs. The
 * learning page is the one source of the common path; the others point to its
 * sections instead of repeating them. 10 937 bytes when it was set, 20 360
 * before the guidance pointed to the page; 12 243 once the AGENTS.md named the
 * address a test runner takes and the README linked to the page's section on
 * it: the AGENTS.md had 7 bytes left, and a reader who opens only the project
 * needs that address.
 */
const WEB_APP_GUIDANCE_MAX_BYTES = 12_500;

/** The learning page of a server-rendered app, and the app skills of the TypeScript extension. */
const LEARNING_PAGE = join(root, 'typescript', 'framework', 'web', 'doc', 'build-a-web-app.md');
const APP_SKILLS = join(root, 'typescript', 'extension', 'agent-src', 'skills');

/** The anchors of the headings of `markdown`, as a Markdown renderer slugs them, outside code fences. */
export function headingAnchors(markdown: string): Set<string> {
  const anchors = new Set<string>();
  let fenced = false;
  for (const line of markdown.split('\n')) {
    if (line.startsWith('```')) fenced = !fenced;
    const heading = fenced ? undefined : /^#{1,6} (.+)$/.exec(line)?.[1];
    if (heading) {
      anchors.add(
        heading
          .toLowerCase()
          .replace(/[^a-z0-9 -]/g, '')
          .replace(/ /g, '-'),
      );
    }
  }
  return anchors;
}

/** The sections of the learning page that `markdown` links to, by anchor. */
export function learningPageAnchors(markdown: string): string[] {
  return [...markdown.matchAll(/build-a-web-app\.md#([a-z0-9-]+)/g)].map((match) => match[1] as string);
}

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

  test('reads the anchors of the headings outside code fences', () => {
    expect([...headingAnchors('# A page\n\n```yaml\n# conf/x.yaml\n```\n\n## Show one row, `[id]`\n')]).toEqual([
      'a-page',
      'show-one-row-id',
    ]);
    expect(learningPageAnchors('`doc/build-a-web-app.md#test` and `doc/build-a-web-app.md`')).toEqual(['test']);
  });

  specTest(
    'typescript-web: its guidance fits its bound and links the learning page by section',
    {
      feature: 'typescript/web-template',
      requirement: 'its-agent-guidance-starts-here',
      check: 'its-guidance-links-the-learning-page-by-section',
    },
    () => {
      const template = templates.find((t) => t.name === 'typescript-web');
      if (!template) throw new Error('the typescript-web template is not beside the proof');
      const project = prepareProject(root, proofDir, template);
      rendered.push(project);
      const guidance = [
        { name: 'AGENTS.md', text: readFileSync(join(project.project, 'AGENTS.md'), 'utf8') },
        { name: 'README.md', text: readFileSync(join(project.project, 'README.md'), 'utf8') },
        ...readdirSync(APP_SKILLS)
          .sort()
          .map((name) => ({ name, text: readFileSync(join(APP_SKILLS, name, 'SKILL.md'), 'utf8') })),
      ];
      expect(guidance.length).toBe(7);
      const bytes = guidance.reduce((total, { text }) => total + Buffer.byteLength(text), 0);
      expect(bytes).toBeLessThanOrEqual(WEB_APP_GUIDANCE_MAX_BYTES);

      const anchors = headingAnchors(readFileSync(LEARNING_PAGE, 'utf8'));
      for (const { name, text } of guidance) {
        if (name.startsWith('putnami-'))
          expect({ name, links: learningPageAnchors(text).length > 0 }).toEqual({ name, links: true });
        for (const anchor of learningPageAnchors(text)) {
          expect({ name, anchor, resolves: anchors.has(anchor) }).toEqual({ name, anchor, resolves: true });
        }
      }
    },
  );

  // Each guided AGENTS.md names `strict` and every type-check strictness flag
  // the TypeScript extension's tsconfig turns on.
  test('names each strictness flag the workspace tsconfig adds to strict', () => {
    const tsconfig = JSON.parse(
      readFileSync(join(root, 'typescript', 'extension', 'config', 'tsconfig.json'), 'utf8'),
    ) as {
      compilerOptions: Record<string, unknown>;
    };
    const flags = Object.entries(tsconfig.compilerOptions)
      .filter(
        ([name, value]) =>
          value === true &&
          /^(noImplicit|noUnused|noUnchecked|noFallthrough|noPropertyAccess|strict.|exactOptional|useUnknown)/.test(
            name,
          ),
      )
      .map(([name]) => name);
    expect(flags.length).toBeGreaterThan(0);
    for (const template of templates.filter((t) => GUIDED_TEMPLATES.has(t.name))) {
      const markdown = readFileSync(join(template.dir, 'AGENTS.md'), 'utf8');
      const missing = ['strict', ...flags].filter((flag) => !markdown.includes(`\`${flag}\``));
      expect({ template: template.name, missing }).toEqual({ template: template.name, missing: [] });
    }
  });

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
