import { describe, expect, test } from 'bun:test';
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative, sep } from 'node:path';
import { specTest } from '@putnami/spectest';
import { evalTemplate, normalizeProjectModule, type RenderVars, renderTemplate } from '../src/render';
import { TEMPLATES } from '../src/templates';
import { isRootExclusion, TEMPLATE_MANIFEST, TEMPLATE_ROOT_EXCLUSIONS } from '../src/templates.macro';

const FEATURE = 'typescript/create-package';

const byCodeUnit = (a: string, b: string): number => (a < b ? -1 : a > b ? 1 : 0);
const repositoryRoot = join(import.meta.dir, '..', '..', '..');
const templatesDir = join(import.meta.dir, '..', '..', 'templates');

const vars: RenderVars = {
  projectName: 'my-app',
  projectPath: '.',
  projectModule: 'my_app',
  putnamiVersion: '1.2.3',
  workspaceRelativePath: '.',
};

/** Every file of a template directory the CLI renderer copies, read from disk. */
function filesOnDisk(dir: string): Record<string, string> {
  const files: Record<string, string> = {};
  const walk = (current: string): void => {
    for (const entry of readdirSync(current, { withFileTypes: true })) {
      if (current === dir && (entry.name.startsWith('.') || entry.name === TEMPLATE_MANIFEST)) {
        continue;
      }
      if (current === dir && TEMPLATE_ROOT_EXCLUSIONS.includes(entry.name)) {
        continue;
      }
      const path = join(current, entry.name);
      if (entry.isDirectory()) {
        walk(path);
      } else {
        files[relative(dir, path).split(sep).join('/')] = readFileSync(path, 'utf8');
      }
    }
  };
  walk(dir);
  return files;
}

describe('the templates the package holds', () => {
  specTest(
    'every template file is rendered by the CLI rules',
    {
      feature: FEATURE,
      requirement: 'renders-the-template-sources',
      check: 'every-template-file-is-rendered-by-the-cli-rules',
    },
    () => {
      for (const [short, template] of Object.entries(TEMPLATES)) {
        const disk = filesOnDisk(join(templatesDir, template.name));
        expect({ short, files: Object.keys(template.files).sort(byCodeUnit) }).toEqual({
          short,
          files: Object.keys(disk).sort(byCodeUnit),
        });
        expect(template.files).toEqual(disk);

        const rendered = renderTemplate(template, vars);
        for (const [path, content] of Object.entries(disk)) {
          if (path.endsWith('.template')) {
            const target = path.slice(0, -'.template'.length);
            expect(rendered[target]).toBe(evalTemplate(content, vars));
            expect(path in rendered).toBe(false);
          } else {
            expect(rendered[path]).toBe(content);
          }
        }
        expect(Object.keys(rendered).length).toBe(Object.keys(disk).length);
        expect(Object.values(rendered).some((content) => content.includes('<%= projectName %>'))).toBe(false);
      }
    },
  );

  specTest(
    'the root exclusions match the template protocol',
    {
      feature: FEATURE,
      requirement: 'renders-the-template-sources',
      check: 'the-root-exclusions-match-the-template-protocol',
    },
    () => {
      const source = readFileSync(join(repositoryRoot, 'protocols', 'template', 'template.go'), 'utf8');
      const body =
        source.split('func IsTemplateRootPackagingExclusion(name string) bool {')[1]?.split('\n}\n')[0] ?? '';
      expect(body).toContain('strings.HasPrefix(name, ".")');
      const names = [...body.matchAll(/case ([^:]*):/g)].flatMap((clause) =>
        [...(clause[1] ?? '').matchAll(/"([^"]*)"/g)].map((name) => name[1]),
      );
      expect(names).toEqual([...TEMPLATE_ROOT_EXCLUSIONS]);
      expect(isRootExclusion('.gitignore')).toBe(true);
      expect(isRootExclusion(TEMPLATE_MANIFEST)).toBe(true);
      expect(isRootExclusion('src')).toBe(false);
    },
  );

  test('each template names its manifest name and description', () => {
    expect(TEMPLATES.server.name).toBe('typescript-server');
    expect(TEMPLATES.web.name).toBe('typescript-web');
    expect(TEMPLATES.web.description.length).toBeGreaterThan(0);
  });
});

describe('the render rules', () => {
  test('a variable with an empty value leaves its placeholder, as EvalTemplate does', () => {
    expect(evalTemplate('<%= projectName %>/<%= putnamiVersion %>', { ...vars, putnamiVersion: '' })).toBe(
      'my-app/<%= putnamiVersion %>',
    );
  });

  test('a __module__ segment takes the project module', () => {
    const rendered = renderTemplate(
      {
        name: 'probe',
        description: '',
        files: { 'src/__module__/a.ts.template': '<%= projectModule %>', 'b.txt': 'b' },
      },
      vars,
    );
    expect(rendered).toEqual({ 'src/my_app/a.ts': 'my_app', 'b.txt': 'b' });
  });

  test('a project module is normalized as NormalizeProjectModule does', () => {
    expect(normalizeProjectModule('My-App')).toBe('my_app');
    expect(normalizeProjectModule('@scope/web-app')).toBe('scope_web_app');
    expect(normalizeProjectModule('9lives')).toBe('pkg_9lives');
    expect(normalizeProjectModule('---')).toBe('pkg');
  });
});
