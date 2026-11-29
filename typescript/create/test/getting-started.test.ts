/**
 * The TypeScript getting-started page takes a reader from an empty directory to
 * a running app with Bun alone, so each command it gives must run in the
 * project `bun create @putnami` renders: every shell command of its Bun path,
 * in a fenced block or inline, names a Bun built-in, a template this package
 * offers, the directory that create made, or a script or bin the rendered
 * project provides. The create output it quotes is the bin's own.
 */
import { describe, expect, test } from 'bun:test';
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../src/cli';
import { renderTemplate } from '../src/render';
import { DEFAULT_TEMPLATE, findTemplate, TEMPLATES } from '../src/templates';
import { pinnedFixture } from './fixtures';

const projectDir = join(import.meta.dir, '..');
const pagePath = join(projectDir, '..', 'doc', 'framework', '00-getting-started.md');

/** The heading that ends the Bun path: what follows it runs the Putnami CLI. */
const CLI_HEADING = '## Next: the Putnami CLI';

/** The Bun subcommands that run no script of the project. */
const BUN_BUILTINS = new Set(['install', 'test', '--version']);

/** The programs the Bun path may run besides Bun: `docker` only for the optional image. */
const OTHER_PROGRAMS = new Set(['cd', 'curl', 'docker']);

/** The section of the page a reader follows with Bun alone. */
export function bunPath(page: string): string {
  const end = page.indexOf(CLI_HEADING);
  if (end === -1) {
    throw new Error(`the getting-started page has no "${CLI_HEADING}" heading`);
  }
  return page.slice(0, end);
}

/**
 * The shell commands of `text`: each line of a `bash` fenced block, and each
 * inline code span that starts with `bun ` or `bunx `, after any variable
 * assignment in front of it, with comments removed.
 */
export function shellCommands(text: string): string[] {
  const commands: string[] = [];
  const withoutFences = text.replace(/```(\w*)\n([\s\S]*?)```/g, (_match, lang: string, body: string) => {
    if (lang === 'bash' || lang === 'sh') {
      for (const line of body.split('\n')) {
        const command = line.replace(/\s+#.*$/, '').trim();
        if (command !== '' && !command.startsWith('#')) {
          commands.push(command);
        }
      }
    }
    return '';
  });
  for (const match of withoutFences.matchAll(/`([^`\n]+)`/g)) {
    const span = withoutBareAssignments(match[1] as string);
    if (/^bunx? /.test(span)) {
      commands.push(match[1] as string);
    }
  }
  return commands;
}

function withoutBareAssignments(command: string): string {
  return command.replace(/^(?:[A-Z_][A-Z0-9_]*=\S*\s+)+/, '');
}

/**
 * What a rendered project provides to `bun <name>` and `bun run <name>`: its
 * scripts and the bins its dependencies ship, each with the source of the bin
 * it runs, which names the options it takes.
 */
interface Provided {
  scripts: Map<string, string>;
  bins: Map<string, string>;
}

/** The scripts of a rendered template's package.json, and the bins its dependencies ship. */
function provided(template: (typeof TEMPLATES)[keyof typeof TEMPLATES]): Provided {
  const rendered = renderTemplate(template, {
    projectName: 'app',
    projectPath: '.',
    projectModule: 'app',
    putnamiVersion: '0.6.0',
    workspaceRelativePath: '.',
  });
  const pkg = JSON.parse(rendered['package.json'] as string) as {
    scripts?: Record<string, string>;
    dependencies?: Record<string, string>;
    devDependencies?: Record<string, string>;
  };
  const bins = new Map<string, string>();
  for (const name of Object.keys({ ...pkg.dependencies, ...pkg.devDependencies })) {
    const packageDir = join(projectDir, 'node_modules', name);
    const manifest = join(packageDir, 'package.json');
    if (!existsSync(manifest)) {
      continue;
    }
    const bin = (JSON.parse(readFileSync(manifest, 'utf8')) as { bin?: string | Record<string, string> }).bin;
    const entries = typeof bin === 'string' ? { [name.split('/').pop() as string]: bin } : (bin ?? {});
    for (const [key, file] of Object.entries(entries)) {
      bins.set(key, readFileSync(join(packageDir, file), 'utf8'));
    }
  }
  const scripts = new Map<string, string>();
  for (const [script, command] of Object.entries(pkg.scripts ?? {})) {
    scripts.set(script, bins.get(command.trim().split(/\s+/)[0] as string) ?? '');
  }
  return { scripts, bins };
}

/** The options `bun create @putnami` takes. */
const CREATE_OPTIONS = new Set(['--template', '--registry']);

/**
 * The template, directory and unknown options a `bun create @putnami` or
 * `bunx @putnami/create` command names, if it is one.
 */
function createCommand(
  words: readonly string[],
): { template: string; directory: string; unknown: string[] } | undefined {
  let rest: readonly string[];
  if (words[0] === 'bun' && words[1] === 'create' && words[2] === '@putnami') {
    rest = words.slice(3);
  } else if (words[0] === 'bunx' && /^@putnami\/create(@[\w.-]+)?$/.test(words[1] ?? '')) {
    rest = words.slice(2);
  } else {
    return undefined;
  }
  let template = DEFAULT_TEMPLATE as string;
  let directory = '';
  const unknown: string[] = [];
  for (let i = 0; i < rest.length; i++) {
    const word = rest[i] as string;
    if (CREATE_OPTIONS.has(word)) {
      if (word === '--template') {
        template = rest[i + 1] ?? '';
      }
      i++;
    } else if (word.startsWith('-')) {
      unknown.push(word);
    } else {
      directory = word;
    }
  }
  return { template, directory, unknown };
}

/** Why `command` would not run in the projects the page creates, or undefined when it would. */
export function problem(command: string, provides: readonly Provided[], created: Set<string>): string | undefined {
  const words = withoutBareAssignments(command).split(/\s+/);
  const create = createCommand(words);
  if (create) {
    if (!findTemplate(create.template)) {
      return `no template ${create.template}`;
    }
    if (create.unknown.length > 0) {
      return `bun create @putnami takes no ${create.unknown.join(', ')}`;
    }
    if (create.directory !== '') {
      created.add(create.directory);
    }
    return undefined;
  }
  const [program, first, second] = words;
  if (program === 'cd') {
    return created.has(first ?? '') ? undefined : `${first} is no directory the page created`;
  }
  if (program === 'curl') {
    return /^'?http:\/\/localhost:3000\//.test(first ?? '') ? undefined : 'calls no app the page serves';
  }
  if (program?.startsWith('./dist/serve.bundled-')) {
    return /^\.\/dist\/serve\.bundled-(linux|darwin)-(x64|arm64)$/.test(program)
      ? undefined
      : `${program} is no executable bun run build writes`;
  }
  if (program === 'docker') {
    return words.join(' ') === 'docker build dist'
      ? undefined
      : 'builds no image from the dist directory the build stages';
  }
  if (program !== 'bun') {
    return OTHER_PROGRAMS.has(program ?? '') ? undefined : `runs ${program}, which the Bun path does not install`;
  }
  if (BUN_BUILTINS.has(first ?? '')) {
    return undefined;
  }
  const name = (first === 'run' ? second : first) ?? '';
  const options = words.slice(first === 'run' ? 3 : 2).filter((word) => word.startsWith('-') && word !== '--');
  for (const p of provides) {
    const source = p.scripts.get(name) ?? (first === 'run' ? p.bins.get(name) : undefined);
    if (source === undefined) {
      return first === 'run'
        ? `bun run ${name} names no script or bin of every template`
        : `bun ${name} names no script of every template`;
    }
    const unknown = options.map((option) => option.split('=')[0] as string).filter((o) => !source.includes(`'${o}'`));
    if (unknown.length > 0) {
      return `${name} takes no ${unknown.join(', ')}`;
    }
  }
  return undefined;
}

/**
 * Whether `line` is one a template literal of `source` prints: each literal's
 * fixed text must match, and each `${...}` in it matches any text.
 */
export function printedBy(source: string, line: string): boolean {
  for (const match of source.matchAll(/`([^`]*)`/g)) {
    const parts = (match[1] as string).split(/\$\{[^}]*\}/);
    if (parts.length < 2) {
      continue;
    }
    const pattern = parts.map((part) => part.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('.+?');
    if (new RegExp(`^${pattern}$`).test(line)) {
      return true;
    }
  }
  return false;
}

describe('the TypeScript getting-started page', () => {
  const page = readFileSync(pagePath, 'utf8');
  const commands = shellCommands(bunPath(page));

  test('extracts fenced and inline commands, comments and assignments aside', () => {
    expect(
      shellCommands('```bash\nbun dev   # serve\n# a note\n```\nthen `PORT=3001 bun dev`, `bun.lock` and `ls`.'),
    ).toEqual(['bun dev', 'PORT=3001 bun dev']);
  });

  test('flags a command the rendered projects cannot run', () => {
    const provides = [
      {
        scripts: new Map([['build', "case '--image':"]]),
        bins: new Map([['putnami-generate', '']]),
      },
    ];
    const created = new Set<string>();
    expect(problem('bun create @putnami my-app --template server', provides, created)).toBeUndefined();
    expect(problem('cd my-app', provides, created)).toBeUndefined();
    expect(problem('bun run putnami-generate', provides, created)).toBeUndefined();
    expect(problem('bun run build -- --image', provides, created)).toBeUndefined();
    expect(problem('bun run build -- --imag', provides, created)).toBe('build takes no --imag');
    expect(problem('bun create @putnami x --tempate web', provides, created)).toBe(
      'bun create @putnami takes no --tempate',
    );
    expect(problem('docker build dist', provides, created)).toBeUndefined();
    expect(problem('PORT=8080 ./dist/serve.bundled-linux-x64', provides, created)).toBeUndefined();
    expect(problem('./dist/serve.bundled-linux-amd64', provides, created)).toBe(
      './dist/serve.bundled-linux-amd64 is no executable bun run build writes',
    );
    expect(problem('docker run app', provides, created)).toBe(
      'builds no image from the dist directory the build stages',
    );
    expect(problem('bun create @putnami x --template desktop', provides, created)).toBe('no template desktop');
    expect(problem('cd elsewhere', provides, created)).toBe('elsewhere is no directory the page created');
    expect(problem('bun lint', provides, created)).toBe('bun lint names no script of every template');
    expect(problem('bun putnami-generate', provides, created)).toBe(
      'bun putnami-generate names no script of every template',
    );
    expect(problem('bun run putnami-dev', provides, created)).toBe(
      'bun run putnami-dev names no script or bin of every template',
    );
    expect(problem('npm start', provides, created)).toBe('runs npm, which the Bun path does not install');
  });

  test('matches a line to the template literal that prints it', () => {
    const source = "log(`putnami-dev: generated in ${ms}ms, ${restarting ? 'restarted' : 'serving'} on port ${port}`);";
    expect(printedBy(source, 'putnami-dev: generated in 12ms, serving on port 3000')).toBe(true);
    expect(printedBy(source, 'putnami-dev: built in 12ms, serving on port 3000')).toBe(false);
    expect(printedBy('`no placeholder`', 'no placeholder')).toBe(false);
  });

  test('quotes the lines bun dev prints as their sources print them', () => {
    const application = join(projectDir, 'node_modules', '@putnami', 'application', 'src');
    const devLine = page.match(/^putnami-dev: .+$/m)?.[0] ?? '';
    const listening = page.match(/`(\S+ listening http:\/\/localhost:\d+)`/)?.[1] ?? '';
    expect(printedBy(readFileSync(join(application, 'dev', 'dev-server.ts'), 'utf8'), devLine)).toBe(true);
    expect(printedBy(readFileSync(join(application, 'http', 'http.plugin.ts'), 'utf8'), listening)).toBe(true);
  });

  test('names only package files the installed packages hold', () => {
    const paths = [...page.matchAll(/`node_modules\/(@putnami\/[\w-]+\/[\w./-]+\.md)`/g)].map((m) => m[1] as string);
    expect(paths.length).toBeGreaterThan(0);
    for (const path of paths.filter((p) => !p.includes('<'))) {
      expect({ path, exists: existsSync(join(projectDir, 'node_modules', path)) }).toEqual({ path, exists: true });
    }
  });

  test('gives the commands of a whole run: create, install, dev, test and build', () => {
    const words = commands.map((command) => withoutBareAssignments(command));
    for (const expected of ['bun create @putnami', 'bun install', 'bun dev', 'bun test', 'bun run build']) {
      expect({ expected, found: words.some((c) => c.startsWith(expected)) }).toEqual({ expected, found: true });
    }
  });

  test('names only commands the projects bun create @putnami renders can run', () => {
    const provides = Object.values(TEMPLATES).map(provided);
    const created = new Set<string>();
    const problems = commands
      .map((command) => ({ command, problem: problem(command, provides, created) }))
      .filter((entry) => entry.problem !== undefined);
    expect(problems).toEqual([]);
  });

  test('quotes the output bun create @putnami prints', () => {
    const cwd = mkdtempSync(join(tmpdir(), 'putnami-create-getting-started-'));
    try {
      const out: string[] = [];
      const versions = pinnedFixture();
      expect(
        run(['my-app'], { out: (line) => out.push(line), err: () => {}, cwd }, () => ({ version: '0.6.0', versions })),
      ).toBe(0);
      expect(page).toContain(`\`\`\`text\n${out.join('\n').trimEnd()}\n\`\`\``);
    } finally {
      rmSync(cwd, { recursive: true, force: true });
    }
  });
});
