/**
 * The TypeScript templates, rendered and run against this repository's
 * framework sources.
 *
 * For each template beside this project, the proof renders it into a throwaway
 * workspace, runs the preBuild hooks, lints it with the Biome check
 * `putnami lint` runs, type-checks it the way `build~types` does and runs the
 * tests the template ships. Each step observes a check of the feature the
 * template declares about itself, so the spec gate
 * sees each template keep its promise. The static checks below keep this
 * project's cache key complete: every file a rendered project reads is a
 * declared input, so a change to a template or to the framework reruns it.
 */
import { afterAll, beforeAll, describe, expect, test } from 'bun:test';
import { existsSync, mkdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  applyExampleRemoval,
  BIOME_CONFIG,
  declaredDependencies,
  discoverTemplates,
  disposeProject,
  filesImporting,
  findWorkspaceRoot,
  INIT_SOURCE,
  lint,
  prepareProject,
  type RenderedProject,
  readExampleRemoval,
  readPackageJson,
  runPreBuildHooks,
  runTests,
  runTypecheckScript,
  type StepResult,
  TEMPLATE_PROTOCOL_SOURCE,
  TEMPLATE_ROOT_EXCLUSIONS,
  type Template,
  TYPESCRIPT_EXTENSION,
  typeCheck,
  WORKSPACE_GITIGNORE,
} from './harness';

const proofDir = dirname(import.meta.dir);
const root = findWorkspaceRoot(proofDir);
const templatesDir = dirname(proofDir);
const templates = discoverTemplates(templatesDir, TYPESCRIPT_EXTENSION);

/** A step can compile the whole framework from source on a loaded host. */
const STEP_TIMEOUT_MS = 300_000;

/** The templates a project runs with Bun alone, which declare typescript and a typecheck script. */
const BUN_ONLY_TEMPLATES = new Set(['typescript-server', 'typescript-web', 'typescript-web-database']);

/** A check of a template's feature, which one step observes. */
interface StepCheck {
  requirement: string;
  check: string;
}

/**
 * The check each step observes. A template whose packages declare no preBuild
 * hook declares no hook check, so its hook step stays a plain test.
 */
const STEPS = {
  hooks: { requirement: 'a-rendered-project-type-checks', check: 'its-prebuild-hooks-certify-their-routes' },
  lint: { requirement: 'a-rendered-project-passes-lint', check: 'the-biome-check-reports-nothing' },
  types: { requirement: 'a-rendered-project-type-checks', check: 'it-type-checks-as-build-types-does' },
  tests: { requirement: 'a-rendered-project-passes-its-tests', check: 'bun-test-passes' },
  folders: {
    requirement: 'a-folder-is-imported-through-its-index',
    check: 'its-putnami-json-turns-the-folder-check-on',
  },
  staticIds: { requirement: 'a-server-rendered-form-keeps-static-ids', check: 'static-ids-pass-the-biome-check' },
  removal: {
    requirement: 'the-examples-leave-with-the-ui-kit',
    check: 'the-documented-removal-leaves-a-passing-project',
  },
} as const satisfies Record<string, StepCheck>;

/**
 * A server-rendered page whose form fields carry static ids: a label names its
 * input, and the input names its hint. Server rendering has no useId to call.
 */
const STATIC_IDS_PAGE = `import { page } from '@putnami/web';

export default page().render(function StaticIdsPage() {
  return (
    <form method='post'>
      <label htmlFor='title'>Title</label>
      <input id='title' name='title' aria-describedby='title-hint' required />
      <p id='title-hint'>Between 1 and 200 characters.</p>
      <button type='submit'>Save</button>
    </form>
  );
});
`;

/**
 * The checks a template declares beyond the steps: those agents-guidance.test.ts
 * and production-executable.test.ts observe, and the dependency and exports
 * checks below, by the template that declares them.
 */
const GUIDANCE_CHECKS: Record<string, string[]> = {
  'typescript-library': ['its-public-surface-is-its-exports#its-package-json-exports-its-entry'],
  'typescript-web': [
    'its-agent-guidance-starts-here#every-path-its-agents-md-names-exists',
    'its-agent-guidance-starts-here#its-guidance-links-the-learning-page-by-section',
    'its-production-executable-starts-where-its-agent-guidance-says#the-documented-executable-serves-its-home-page',
  ],
  'typescript-web-database': [
    'its-agent-guidance-starts-here#every-path-its-agents-md-names-exists',
    'it-ships-no-examples-and-no-ui-kit#the-rendered-project-holds-no-examples-and-no-ui-kit',
    'its-business-code-is-organized-by-domain#route-files-call-the-domains',
  ],
};

/** The check of a template whose business code is kept by domain, and whose routes call it. */
const BY_DOMAIN: StepCheck = {
  requirement: 'its-business-code-is-organized-by-domain',
  check: 'route-files-call-the-domains',
};

/** The domains of a template organized by domain: each folder under src/ holds its table and its service. */
const DOMAINS = ['items', 'tags'];

/** The check of a library template whose public surface is its exports. */
const EXPORTS_ITS_ENTRY: StepCheck = {
  requirement: 'its-public-surface-is-its-exports',
  check: 'its-package-json-exports-its-entry',
};

/** The check of a template that ships no example pages and no component kit. */
const NO_EXAMPLES: StepCheck = {
  requirement: 'it-ships-no-examples-and-no-ui-kit',
  check: 'the-rendered-project-holds-no-examples-and-no-ui-kit',
};

const proofConfig = JSON.parse(readFileSync(join(proofDir, 'putnami.json'), 'utf8')) as {
  dependencies?: string[];
  options?: { test?: { filePatterns?: string[] } };
};
const filePatterns = new Set(proofConfig.options?.test?.filePatterns ?? []);
const proofPackage = readPackageJson(proofDir);

function expectSuccess(step: string, result: StepResult): void {
  if (result.exitCode !== 0) {
    throw new Error(`${step} exited ${result.exitCode}:\n${result.output.slice(-8000)}`);
  }
}

/** The proof-relative path of a directory, with forward slashes. */
function fromProof(dir: string): string {
  return relative(proofDir, dir).replaceAll('\\', '/');
}

/** Every check the template's features declare, as `requirement#check`. */
function declaredChecks(template: Template): string[] {
  return template.features.flatMap((feature) =>
    feature.requirements.flatMap((requirement) =>
      (requirement.verification?.checks ?? []).map((check) => `${requirement.id}#${check}`),
    ),
  );
}

/** Whether the template's project renders server-side pages with @putnami/web. */
function rendersPages(template: Template): boolean {
  const templatePackage = JSON.parse(readFileSync(join(template.dir, 'package.json.template'), 'utf8'));
  return '@putnami/web' in declaredDependencies(templatePackage);
}

/** Whether a step's check applies to the template. */
function applies(template: Template, name: keyof typeof STEPS): boolean {
  switch (name) {
    case 'hooks':
      return hasPreBuildHook(template);
    case 'folders':
      return BUN_ONLY_TEMPLATES.has(template.name);
    case 'staticIds':
      return rendersPages(template);
    case 'removal':
      return readExampleRemoval(template) !== undefined;
    default:
      return true;
  }
}

/** Whether a package the template declares runs a preBuild hook. */
function hasPreBuildHook(template: Template): boolean {
  const templatePackage = JSON.parse(readFileSync(join(template.dir, 'package.json.template'), 'utf8'));
  return Object.keys(declaredDependencies(templatePackage)).some((name) => {
    const manifest = join(proofDir, 'node_modules', name, 'putnami.extension.json');
    return existsSync(manifest) && JSON.parse(readFileSync(manifest, 'utf8')).hooks?.preBuild !== undefined;
  });
}

/**
 * Registers one step of a template's proof: a specTest observing `observes`
 * when the template's feature declares that check, and a plain test otherwise.
 */
function step(
  template: Template,
  name: string,
  observes: StepCheck,
  body: () => Promise<void>,
  timeoutMs = STEP_TIMEOUT_MS,
): void {
  const feature = template.features[0];
  if (feature && declaredChecks(template).includes(`${observes.requirement}#${observes.check}`)) {
    specTest(name, { feature: feature.id, ...observes }, body, timeoutMs);
    return;
  }
  test(name, body, timeoutMs);
}

describe('the proof keeps its cache key complete', () => {
  test('it finds the TypeScript templates beside it', () => {
    expect(templates.length).toBeGreaterThan(0);
  });

  test('every template beside it is a declared input', () => {
    expect(filePatterns.has('../*/putnami.template.json')).toBe(true);
    for (const template of templates) {
      expect(filePatterns.has(`../${template.name}/**`)).toBe(true);
    }
  });

  test('the workspace tsconfig a rendered project extends is a declared input', () => {
    expect(filePatterns.has(fromProof(join(root, 'typescript', 'extension', 'config', 'tsconfig.json')))).toBe(true);
  });

  test('the Biome configuration a rendered project is linted with is a declared input', () => {
    expect(filePatterns.has(fromProof(join(root, BIOME_CONFIG)))).toBe(true);
  });

  test('a render leaves out the root entries a template archive leaves out', () => {
    expect(filePatterns.has(fromProof(join(root, TEMPLATE_PROTOCOL_SOURCE)))).toBe(true);
    const source = readFileSync(join(root, TEMPLATE_PROTOCOL_SOURCE), 'utf8');
    const body = source.split('func IsTemplateRootPackagingExclusion(name string) bool {')[1]?.split('\n}\n')[0] ?? '';
    expect(body).toContain('strings.HasPrefix(name, ".")');
    const names = [...body.matchAll(/case ([^:]*):/g)].flatMap((clause) =>
      [...(clause[1] ?? '').matchAll(/"([^"]*)"/g)].map((name) => name[1]),
    );
    expect(names).toEqual([...TEMPLATE_ROOT_EXCLUSIONS]);
  });

  test('the .gitignore a rendered workspace holds is the one putnami init writes', () => {
    expect(filePatterns.has(fromProof(join(root, INIT_SOURCE)))).toBe(true);
    const source = readFileSync(join(root, INIT_SOURCE), 'utf8');
    expect(source.match(/const defaultGitignore = `([^`]*)`/)?.[1]).toBe(WORKSPACE_GITIGNORE);
  });

  test('every dependency a template declares is installed here under the same specifier', () => {
    const declared = declaredDependencies(proofPackage);
    for (const template of templates) {
      const templatePackage = JSON.parse(readFileSync(join(template.dir, 'package.json.template'), 'utf8'));
      for (const [name, specifier] of Object.entries(declaredDependencies(templatePackage))) {
        // A template names a framework package through the workspace catalog;
        // here it is this repository's own package.
        const expected = name.startsWith('@putnami/') ? 'workspace:*' : specifier;
        expect({ template: template.name, name, specifier: declared[name] }).toEqual({
          template: template.name,
          name,
          specifier: expected,
        });
      }
    }
  });

  test('the typescript a template declares is the version the extension installs in a workspace', () => {
    const extension = JSON.parse(
      readFileSync(join(root, 'typescript', 'extension', 'putnami.extension.json'), 'utf8'),
    ) as { workspaceDevDependencies?: Record<string, string> };
    for (const template of templates.filter((candidate) => BUN_ONLY_TEMPLATES.has(candidate.name))) {
      const templatePackage = JSON.parse(readFileSync(join(template.dir, 'package.json.template'), 'utf8'));
      const declared = declaredDependencies(templatePackage)['typescript'] ?? '';
      const installed = extension.workspaceDevDependencies?.['typescript'] ?? '';
      expect({ template: template.name, typescript: declared }).toEqual({
        template: template.name,
        typescript: installed,
      });
    }
  });

  test('the framework files a rendered project reads are declared inputs', () => {
    for (const [name, specifier] of Object.entries(declaredDependencies(proofPackage))) {
      if (!specifier.startsWith('workspace:')) {
        continue;
      }
      const dir = fromProof(realpathSync(join(proofDir, 'node_modules', name)));
      const expected = [`${dir}/package.json`, `${dir}/src/**`];
      const manifest = join(proofDir, 'node_modules', name, 'putnami.extension.json');
      if (existsSync(manifest) && JSON.parse(readFileSync(manifest, 'utf8')).hooks) {
        expected.push(`${dir}/bin/**`, `${dir}/putnami.extension.json`);
      }
      for (const pattern of expected) {
        expect({ name, pattern, declared: filePatterns.has(pattern) }).toEqual({ name, pattern, declared: true });
      }
    }
  });
});

describe('every template declares the promise this proof observes', () => {
  test('every template declares one feature of its own, under tooling/project-scaffolding', () => {
    for (const template of templates) {
      expect({
        template: template.name,
        features: template.features.length,
        relations: template.features[0]?.relations,
      }).toEqual({
        template: template.name,
        features: 1,
        relations: [{ kind: 'parent', target: 'tooling/project-scaffolding' }],
      });
    }
  });

  // A session that validates a template without running this proof reads the
  // checks from this proof's last test result only when the proof depends on it.
  test('every template is a dependency, so its spec gate finds this proof', () => {
    for (const template of templates) {
      const project = `/${relative(root, template.dir).replaceAll('\\', '/')}`;
      expect({ project, dependency: proofConfig.dependencies?.includes(project) }).toEqual({
        project,
        dependency: true,
      });
    }
  });

  test('every template declares the check of each step it runs, and only those', () => {
    for (const template of templates) {
      const expected = Object.entries(STEPS)
        .filter(([name]) => applies(template, name as keyof typeof STEPS))
        .map(([, { requirement, check }]) => `${requirement}#${check}`)
        .concat(GUIDANCE_CHECKS[template.name] ?? [])
        .sort((left, right) => left.localeCompare(right));
      const declared = declaredChecks(template).sort((left, right) => left.localeCompare(right));
      expect({ template: template.name, checks: declared }).toEqual({ template: template.name, checks: expected });
    }
  });
});

for (const template of templates) {
  describe(`the ${template.name} template`, () => {
    let rendered: RenderedProject | undefined;
    const current = (): RenderedProject => {
      if (!rendered) {
        throw new Error(`the ${template.name} template was not rendered`);
      }
      return rendered;
    };

    beforeAll(() => {
      rendered = prepareProject(root, proofDir, template);
    });

    afterAll(() => {
      disposeProject(rendered);
    });

    step(template, 'runs its preBuild hooks', STEPS.hooks, async () => {
      expectSuccess('the preBuild hooks', await runPreBuildHooks(current(), 'test'));
    });

    // After the hooks, so the files they write are linted too.
    step(template, 'passes the Biome check of putnami lint', STEPS.lint, async () => {
      expectSuccess('the Biome check', await lint(current()));
    });

    step(template, 'type-checks the way build~types does', STEPS.types, async () => {
      expectSuccess('the type-check', await typeCheck(current()));
    });

    if (applies(template, 'folders')) {
      step(template, 'turns on the check that a folder is imported through its index.ts', STEPS.folders, async () => {
        const config = JSON.parse(readFileSync(join(current().project, 'putnami.json'), 'utf8')) as {
          options?: Record<string, Record<string, unknown>>;
        };
        expect(config.options?.[TYPESCRIPT_EXTENSION]).toEqual({ 'imports-through-index': true });
        // The extension declares the option it reads, on both commands that run the check.
        const extension = JSON.parse(
          readFileSync(join(root, 'typescript', 'extension', 'putnami.extension.json'), 'utf8'),
        ) as { commands: Record<string, { flags?: Record<string, { default?: unknown }> }> };
        for (const command of ['lint', 'validate']) {
          expect(extension.commands[command]?.flags?.['imports-through-index']?.default).toBe(false);
        }
      });
    }

    // Plain test: the script is the project's, and the workspace root's own include must not leak into it.
    test.skipIf(!BUN_ONLY_TEMPLATES.has(template.name))(
      'its typecheck script checks the project alone and passes',
      async () => {
        expectSuccess('bun run typecheck', await runTypecheckScript(current()));
      },
      STEP_TIMEOUT_MS,
    );

    step(template, 'passes the tests it ships', STEPS.tests, async () => {
      expectSuccess('bun test', await runTests(current()));
    });

    if (declaredChecks(template).includes(`${NO_EXAMPLES.requirement}#${NO_EXAMPLES.check}`)) {
      step(template, 'holds no example pages and declares no @putnami/ui', NO_EXAMPLES, async () => {
        expect(existsSync(join(current().project, 'src', 'app', '(examples)'))).toBe(false);
        expect(Object.keys(declaredDependencies(readPackageJson(current().project)))).not.toContain('@putnami/ui');
        expect(filesImporting(current(), '@putnami/ui')).toEqual([]);
      });
    }

    if (declaredChecks(template).includes(`${BY_DOMAIN.requirement}#${BY_DOMAIN.check}`)) {
      step(template, 'keeps each table in its domain, and its routes call the domain', BY_DOMAIN, async () => {
        const database = filesImporting(current(), '@putnami/database');
        // A route declares no table, migration or repository: it injects a domain's service.
        expect(database.filter((file) => file.startsWith('src/app/'))).toEqual([]);
        for (const domain of DOMAINS) {
          expect(database).toContain(`src/${domain}/${domain}.table.ts`);
          expect(database).toContain(`src/${domain}/${domain}.service.ts`);
          const table = readFileSync(join(current().project, 'src', domain, `${domain}.table.ts`), 'utf8');
          expect(table).toContain(`Table('${domain}'`);
          expect(table).toContain('sqlSourceInline(');
          const service = readFileSync(join(current().project, 'src', domain, `${domain}.service.ts`), 'utf8');
          expect(service).toContain('Repository<');
          expect(existsSync(join(current().project, 'src', domain, 'index.ts'))).toBe(true);
        }
        // Each domain's service is what a route injects.
        for (const route of [
          'src/app/loader.ts',
          'src/app/action.ts',
          'src/app/tags/loader.ts',
          'src/app/tags/action.ts',
        ]) {
          const text = readFileSync(join(current().project, route), 'utf8');
          expect({ route, callsAService: /import \{ \w+Service \} from '(?:\.\.\/)+\w+'/.test(text) }).toEqual({
            route,
            callsAService: true,
          });
        }
      });
    }

    if (declaredChecks(template).includes(`${EXPORTS_ITS_ENTRY.requirement}#${EXPORTS_ITS_ENTRY.check}`)) {
      step(template, 'exports its entry, the main its putnami.json names', EXPORTS_ITS_ENTRY, async () => {
        const project = current().project;
        const manifest = readPackageJson(project) as { exports?: unknown };
        const config = JSON.parse(readFileSync(join(project, 'putnami.json'), 'utf8')) as { main?: string };
        expect(typeof manifest.exports).toBe('object');
        const exports = manifest.exports as Record<string, unknown>;
        expect(config.main).toBeDefined();
        expect(exports['.']).toBe(`./${config.main}`);
        expect(existsSync(join(project, config.main ?? ''))).toBe(true);
      });
    }

    // Last: it adds a page to the rendered project, lints it and takes it out again.
    if (applies(template, 'staticIds')) {
      step(template, 'accepts static ids on a server-rendered form', STEPS.staticIds, async () => {
        const dir = join(current().project, 'src', 'app', 'static-ids');
        mkdirSync(dir, { recursive: true });
        writeFileSync(join(dir, 'page.tsx'), STATIC_IDS_PAGE);
        try {
          expectSuccess('the Biome check of a page with static ids', await lint(current()));
        } finally {
          rmSync(dir, { recursive: true, force: true });
        }
      });
    }
  });

  const removal = readExampleRemoval(template);
  if (removal) {
    describe(`the ${template.name} template without its examples`, () => {
      let rendered: RenderedProject | undefined;

      beforeAll(() => {
        rendered = prepareProject(root, proofDir, template);
      });

      afterAll(() => {
        disposeProject(rendered);
      });

      step(
        template,
        'passes lint, the type-check and its tests after the README removal step',
        STEPS.removal,
        async () => {
          if (!rendered) {
            throw new Error(`the ${template.name} template was not rendered`);
          }
          expect(filesImporting(rendered, removal.packageName).length).toBeGreaterThan(0);
          applyExampleRemoval(rendered, removal);
          expect(filesImporting(rendered, removal.packageName)).toEqual([]);
          if (hasPreBuildHook(template)) {
            expectSuccess('the preBuild hooks', await runPreBuildHooks(rendered, 'test'));
          }
          expectSuccess('the Biome check', await lint(rendered));
          expectSuccess('the type-check', await typeCheck(rendered));
          if (BUN_ONLY_TEMPLATES.has(template.name)) {
            expectSuccess('bun run typecheck', await runTypecheckScript(rendered));
          }
          expectSuccess('bun test', await runTests(rendered));
        },
        4 * STEP_TIMEOUT_MS,
      );
    });
  }
}
