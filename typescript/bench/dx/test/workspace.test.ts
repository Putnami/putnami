import { afterAll, afterEach, beforeAll, describe, expect, it, setDefaultTimeout } from 'bun:test';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readlinkSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { findWorkspaceRoot } from '../src/args';
import {
  addDependencies,
  copySources,
  createWorkspace,
  extensionDigest,
  localReplacements,
  packageDigest,
  sourceTrees,
  workspaceIntegrity,
  lockedBunVersion,
  PROJECT,
  PROJECT_EXTENSIONS,
  parseEngine,
  pinGoToolchain,
  type RenderVars,
  renderTemplate,
  SOURCE_EXTENSIONS,
  TEMPLATE_TREE,
  substitute,
} from '../src/workspace';

// These tests copy source trees, render templates and build workspaces: give
// them room on a loaded CI host, where a gate runs many projects at once.
setDefaultTimeout(120_000);

const root = findWorkspaceRoot(import.meta.dir);
const vars: RenderVars = {
  projectName: 'app',
  projectPath: 'app',
  projectModule: 'app_mod',
  putnamiVersion: 'latest',
  workspaceRelativePath: '..',
};

const dirs: string[] = [];
function scratch(): string {
  const dir = mkdtempSync(join(tmpdir(), 'dx-bench-ws-'));
  dirs.push(dir);
  return dir;
}
afterEach(() => {
  for (const dir of dirs.splice(0)) {
    rmSync(dir, { recursive: true, force: true });
  }
});

describe('substitute', () => {
  it('replaces every placeholder', () => {
    expect(substitute('<%= projectName %>/<%= workspaceRelativePath %>', vars)).toBe('app/..');
  });

  it('fails on a placeholder it has no value for', () => {
    expect(() => substitute('<%= unknown %>', vars)).toThrow('placeholder <%= unknown %> has no value');
  });
});

describe('renderTemplate', () => {
  it('renders as the CLI does: root exclusions skipped, templates substituted, __module__ renamed', () => {
    const src = scratch();
    for (const [path, content] of Object.entries({
      'putnami.template.json': '{}',
      'putnami.json': '{}',
      '.hidden': 'x',
      'specs/a.json': '{}',
      'package.json.template': '{"name":"<%= projectName %>"}',
      'src/__module__/index.ts': 'export {};',
      'src/.kept': 'nested dotfiles stay',
    })) {
      mkdirSync(join(src, path, '..'), { recursive: true });
      writeFileSync(join(src, path), content);
    }
    const dst = join(scratch(), 'out');
    renderTemplate(src, dst, vars);
    expect(readFileSync(join(dst, 'package.json'), 'utf8')).toBe('{"name":"app"}');
    expect(existsSync(join(dst, 'src', 'app_mod', 'index.ts'))).toBe(true);
    expect(existsSync(join(dst, 'src', '.kept'))).toBe(true);
    for (const skipped of ['putnami.template.json', 'putnami.json', '.hidden', 'specs', 'package.json.template']) {
      expect(existsSync(join(dst, skipped))).toBe(false);
    }
  });

  it('renders every committed TypeScript application template with no placeholder left', () => {
    for (const name of ['typescript-server', 'typescript-web']) {
      const dst = join(scratch(), name);
      renderTemplate(join(root, 'typescript', 'templates', name), dst, vars);
      expect(JSON.parse(readFileSync(join(dst, 'package.json'), 'utf8')).name).toBe('app');
    }
  });
});

describe('createWorkspace', () => {
  it('links the run copy of the source extensions, names every archive and pins the Go toolchain of the repository', () => {
    const base = scratch();
    const dir = join(base, 'ws');
    const sources = join(base, 'sources');
    const digest = copySources(root, sources);
    const archives = new Map([
      ['@putnami/application', '/v/putnami-application-0.0.0.tgz'],
      ['@putnami/runtime', '/v/putnami-runtime-0.0.0.tgz'],
    ]);
    const project = createWorkspace({
      root,
      dir,
      template: join(root, 'typescript', 'templates', 'typescript-server'),
      archives,
      sources,
    });
    expect(project).toBe(join(dir, PROJECT));
    for (const extension of SOURCE_EXTENSIONS) {
      expect(readlinkSync(join(dir, extension))).toBe(join(sources, extension));
      expect(existsSync(join(dir, extension, 'putnami.extension.json'))).toBe(true);
    }
    expect(existsSync(join(dir, 'tooling', 'extension-sdk', 'go.mod'))).toBe(true);
    expect(extensionDigest(sources)).toBe(digest);
    writeFileSync(join(dir, SOURCE_EXTENSIONS[0] as string, 'planted.ts'), 'export {};');
    expect(extensionDigest(sources)).not.toBe(digest);
    expect(existsSync(join(root, SOURCE_EXTENSIONS[0] as string, 'planted.ts'))).toBe(false);
    expect(copySources(root, sources)).toBe(digest);
    const integrity = workspaceIntegrity(dir, sources);
    rmSync(join(dir, SOURCE_EXTENSIONS[0] as string));
    mkdirSync(join(dir, SOURCE_EXTENSIONS[0] as string));
    expect(workspaceIntegrity(dir, sources)).not.toBe(integrity);
    const workspace = JSON.parse(readFileSync(join(dir, 'putnami.workspace.json'), 'utf8'));
    expect(workspace).toEqual({ name: 'dx-bench', includes: [PROJECT], extensions: [...SOURCE_EXTENSIONS] });
    const pkg = JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8'));
    expect(pkg.catalog['@putnami/runtime']).toBe('file:/v/putnami-runtime-0.0.0.tgz');
    expect(pkg.overrides).toEqual(pkg.catalog);
    const repositoryLock = JSON.parse(readFileSync(join(root, 'putnami.lock.json'), 'utf8'));
    const lock = JSON.parse(readFileSync(join(dir, 'putnami.lock.json'), 'utf8'));
    expect(lock.toolchains.go).toEqual(repositoryLock.toolchains.go);
    expect(existsSync(join(dir, '.git'))).toBe(true);
    expect(existsSync(join(project, 'src', 'api', 'get.ts'))).toBe(true);
  });

  describe('with the extensions and projects of a task', () => {
    // The copy outlives each test, which removes its own scratch directories.
    let shared: string;
    let sources: string;
    beforeAll(() => {
      shared = mkdtempSync(join(tmpdir(), 'dx-bench-sources-'));
      sources = join(shared, 'sources');
      copySources(root, sources);
    });
    afterAll(() => {
      rmSync(shared, { recursive: true, force: true });
    });
    const create = (extensions?: string[], projects?: string[]) => {
      const dir = join(scratch(), 'ws');
      createWorkspace({
        root,
        dir,
        template: join(root, 'typescript', 'templates', 'typescript-server'),
        archives: new Map(),
        sources,
        ...(extensions ? { extensions } : {}),
        ...(projects ? { projects } : {}),
      });
      return dir;
    };
    const clientgen = PROJECT_EXTENSIONS[0] as string;
    const onlyClientgen = () =>
      sourceTrees(root).filter((tree) => !sourceTrees(root, SOURCE_EXTENSIONS).includes(tree));

    it('links the client generator trees only for a task that loads it', () => {
      expect(onlyClientgen()).toContain(clientgen.slice(1));
      const plain = create();
      for (const tree of onlyClientgen()) {
        expect(existsSync(join(plain, tree))).toBe(false);
      }
      const loaded = create([clientgen]);
      for (const tree of onlyClientgen()) {
        expect(readlinkSync(join(loaded, tree))).toBe(join(sources, tree));
      }
    });

    it('includes the nested projects in the manifest and the package workspaces, and loads the extension', () => {
      const dir = create([clientgen], ['clients/items']);
      const manifest = JSON.parse(readFileSync(join(dir, 'putnami.workspace.json'), 'utf8'));
      expect(manifest.includes).toEqual([PROJECT, `${PROJECT}/clients/items`]);
      expect(manifest.extensions).toEqual([...SOURCE_EXTENSIONS, clientgen]);
      const pkg = JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8'));
      expect(pkg.workspaces).toEqual([PROJECT, `${PROJECT}/clients/items`]);
    });

    it('refuses an extension the benchmark does not link', () => {
      expect(() => create(['/tooling/elsewhere'])).toThrow('a workspace loads no /tooling/elsewhere');
    });

    it('digests the links of the trees the manifest loads, and refuses a tree planted where none is linked', () => {
      const plain = create();
      const integrity = workspaceIntegrity(plain, sources);
      // A planted tree the workspace does not link is not one of its links: the digest ignores it.
      const planted = join(plain, onlyClientgen()[0] as string);
      mkdirSync(planted, { recursive: true });
      expect(workspaceIntegrity(plain, sources)).toBe(integrity);
      rmSync(planted, { recursive: true });
      // A link the manifest loads that is replaced changes the digest.
      const loaded = create([clientgen]);
      const before = workspaceIntegrity(loaded, sources);
      const link = join(loaded, clientgen.slice(1));
      rmSync(link);
      mkdirSync(link);
      expect(workspaceIntegrity(loaded, sources)).not.toBe(before);
      // Loading another extension changes the manifest, and so the digest.
      const manifestPath = join(plain, 'putnami.workspace.json');
      const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'));
      writeFileSync(manifestPath, JSON.stringify({ ...manifest, extensions: [...manifest.extensions, clientgen] }));
      expect(workspaceIntegrity(plain, sources)).not.toBe(integrity);
    });
  });

  it('pins the Go toolchain again over a lock an install rewrote', () => {
    const dir = scratch();
    writeFileSync(
      join(dir, 'putnami.lock.json'),
      JSON.stringify({ version: 5, toolchains: { bun: { version: '1.4.5' } } }),
    );
    pinGoToolchain(root, dir);
    const lock = JSON.parse(readFileSync(join(dir, 'putnami.lock.json'), 'utf8'));
    expect(lock.toolchains.bun).toEqual({ version: '1.4.5' });
    expect(lock.toolchains.go.version).toBeString();
    expect(lockedBunVersion(dir)).toBe('1.4.5');
  });
});

describe('parseEngine', () => {
  it('reads the path ./putnamiw --print-engine prints', () => {
    expect(parseEngine('{"path":"/p/putnami","key":"k","root":"/r"}')).toEqual({ path: '/p/putnami', key: 'k' });
    expect(parseEngine('Building putnami CLI...')).toBeUndefined();
    expect(parseEngine('{"key":"k"}')).toBeUndefined();
  });
});

describe('addDependencies', () => {
  it('declares framework packages from the workspace catalog, in name order', () => {
    const project = scratch();
    writeFileSync(join(project, 'package.json'), JSON.stringify({ name: 'app', dependencies: { react: '^19' } }));
    addDependencies(project, ['@putnami/migration', '@putnami/database']);
    const pkg = JSON.parse(readFileSync(join(project, 'package.json'), 'utf8'));
    expect(Object.keys(pkg.dependencies)).toEqual(['@putnami/database', '@putnami/migration', 'react']);
    expect(pkg.dependencies['@putnami/database']).toBe('catalog:');
  });
});

describe('source trees', () => {
  it('reads the local paths the replace directives of a go.mod point at', () => {
    const goMod = [
      'module example',
      'replace go.putnami.dev/protocol/cli => ../../protocols/cli',
      'replace (',
      '\tgo.putnami.dev/sdk/extension => ../../tooling/extension-sdk',
      '\tgolang.org/x/text => golang.org/x/text v0.1.0',
      ')',
    ].join('\n');
    expect(localReplacements(goMod)).toEqual(['../../protocols/cli', '../../tooling/extension-sdk']);
  });

  it('copies the source extensions with every local module they replace, transitively', () => {
    const trees = sourceTrees(root);
    expect(trees).toContain('typescript/extension');
    expect(trees).toContain('tooling/dev');
    expect(trees).toContain('tooling/extension-sdk');
    expect(trees.some((tree) => tree.startsWith('protocols/'))).toBe(true);
    expect([...trees].sort()).toEqual(trees);
  });
});

describe('workspaceIntegrity', () => {
  // One copy of the source trees serves every test here: none of them changes it.
  let shared = '';
  beforeAll(() => {
    shared = mkdtempSync(join(tmpdir(), 'dx-bench-sources-'));
    copySources(root, join(shared, 'sources'));
  });
  afterAll(() => {
    rmSync(shared, { recursive: true, force: true });
  });

  const setUp = () => {
    const base = scratch();
    const sources = join(shared, 'sources');
    const dir = join(base, 'ws');
    createWorkspace({
      root,
      dir,
      template: join(root, 'typescript', 'templates', 'typescript-server'),
      archives: new Map([['@putnami/runtime', '/v/r.tgz']]),
      sources,
    });
    return { dir, sources };
  };

  it('changes with the workspace manifest and the framework entries of the root package.json, not with the project', () => {
    const { dir, sources } = setUp();
    const before = workspaceIntegrity(dir, sources);
    writeFileSync(join(dir, PROJECT, 'src', 'extra.ts'), 'export {};');
    expect(workspaceIntegrity(dir, sources)).toBe(before);
    for (const [file, edit] of [
      ['putnami.workspace.json', (v: Record<string, unknown>) => ({ ...v, extensions: ['/elsewhere'] })],
      ['package.json', (v: Record<string, unknown>) => ({ ...v, overrides: {} })],
    ] as const) {
      const path = join(dir, file);
      const original = readFileSync(path, 'utf8');
      writeFileSync(path, JSON.stringify(edit(JSON.parse(original))));
      expect(workspaceIntegrity(dir, sources)).not.toBe(before);
      writeFileSync(path, original);
    }
    expect(workspaceIntegrity(dir, sources)).toBe(before);
  });

  it('stays unchanged when an install rewrites the lock or adds a catalog entry of another package', () => {
    const { dir, sources } = setUp();
    const before = workspaceIntegrity(dir, sources);
    writeFileSync(
      join(dir, 'putnami.lock.json'),
      JSON.stringify({ version: 5, toolchains: { bun: { version: '1.4.5' } } }),
    );
    const pkgPath = join(dir, 'package.json');
    const pkg = JSON.parse(readFileSync(pkgPath, 'utf8'));
    pkg.catalog['zod'] = '^4';
    writeFileSync(pkgPath, JSON.stringify(pkg));
    expect(workspaceIntegrity(dir, sources)).toBe(before);
    pinGoToolchain(root, dir);
    expect(JSON.parse(readFileSync(join(dir, 'putnami.lock.json'), 'utf8')).toolchains.go.version).toBeString();
  });

  it('leaves out the projects the manifest lists only for a workspace that started with no project', () => {
    const { dir, sources } = setUp();
    const before = workspaceIntegrity(dir, sources);
    const empty = workspaceIntegrity(dir, sources, join(dir, PROJECT), new Map());
    const path = join(dir, 'putnami.workspace.json');
    const manifest = JSON.parse(readFileSync(path, 'utf8'));
    writeFileSync(path, JSON.stringify({ ...manifest, includes: [PROJECT, 'other'] }));
    expect(workspaceIntegrity(dir, sources)).not.toBe(before);
    expect(workspaceIntegrity(dir, sources, join(dir, PROJECT), new Map())).toBe(empty);
  });

  it('changes with an installed framework package', () => {
    const { dir, sources } = setUp();
    const installed = join(dir, PROJECT, 'node_modules', '@putnami', 'runtime');
    mkdirSync(installed, { recursive: true });
    writeFileSync(join(installed, 'index.js'), 'export {};');
    const before = workspaceIntegrity(dir, sources);
    writeFileSync(join(installed, 'index.js'), 'export const planted = 1;');
    expect(workspaceIntegrity(dir, sources)).not.toBe(before);
    // A workspace that started with no project holds each installed package that is not its archive's.
    const archived = new Map([['@putnami/runtime', packageDigest(installed)]]);
    const empty = workspaceIntegrity(dir, sources, join(dir, PROJECT), archived);
    rmSync(join(dir, PROJECT, 'node_modules'), { recursive: true, force: true });
    expect(workspaceIntegrity(dir, sources, join(dir, PROJECT), archived)).toBe(empty);
    mkdirSync(installed, { recursive: true });
    writeFileSync(join(installed, 'index.js'), 'export const other = 2;');
    expect(workspaceIntegrity(dir, sources, join(dir, PROJECT), archived)).not.toBe(empty);
  });
});

describe('a workspace with no project', () => {
  it('declares the project, renders none and links the templates of the tree where the CLI finds them', () => {
    const base = scratch();
    const dir = join(base, 'ws');
    const sources = join(base, 'sources');
    copySources(root, sources);
    const project = createWorkspace({ root, dir, archives: new Map(), sources });
    expect(existsSync(project)).toBe(false);
    expect(readlinkSync(join(dir, TEMPLATE_TREE))).toBe(join(sources, TEMPLATE_TREE));
    expect(existsSync(join(dir, TEMPLATE_TREE, 'typescript-web', 'putnami.template.json'))).toBe(true);
    const workspace = JSON.parse(readFileSync(join(dir, 'putnami.workspace.json'), 'utf8'));
    expect(workspace.includes).toEqual([PROJECT]);
    const integrity = workspaceIntegrity(dir, sources, project, new Map());
    rmSync(join(dir, TEMPLATE_TREE));
    mkdirSync(join(dir, TEMPLATE_TREE));
    expect(workspaceIntegrity(dir, sources, project, new Map())).not.toBe(integrity);
  });
});
