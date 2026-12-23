// The package.json of the project: the module type of the app, and the
// scripts migrate --rest carries with the tools they run.
import { posix } from 'node:path';
import { join } from 'node:path';
import type { CodemodContext } from './codemods/context';
import { readJSON } from './core/files';

type Manifest = Record<string, unknown>;

const table = (pkg: Manifest, name: string) => (pkg[name] as Record<string, string> | undefined) ?? {};

/** A command of a script that runs Next.js. */
const RUNS_NEXT = /(^|[\s&|;"'(])next(\s+(dev|build|start|lint|typegen|info|telemetry)\b|\s*$|\s+-)/;

/** Gives the project the module type of the app, which its scripts and
 * configs were written for. */
export function carryModuleType(root: string, app: string, ctx: CodemodContext) {
  const type = readJSON(join(root, app, 'package.json'))?.['type'];
  const file = posix.join(ctx.project, 'package.json');
  if (typeof type !== 'string' || !ctx.exists(file)) return;
  const pkg = JSON.parse(ctx.read(file)) as Manifest;
  if (pkg['type'] !== undefined) return;
  const out: Manifest = {};
  let placed = false;
  for (const [key, value] of Object.entries(pkg)) {
    if (!placed && !['$schema', 'name', 'version', 'private', 'description'].includes(key)) {
      out['type'] = type;
      placed = true;
    }
    out[key] = value;
  }
  if (!placed) out['type'] = type;
  ctx.write(file, `${JSON.stringify(out, null, 2)}\n`);
}

/** Gives the project the version of the app when the moved code reads it from
 * package.json, whose import names the project's now. */
export function carryVersion(root: string, app: string, ctx: CodemodContext) {
  const version = readJSON(join(root, app, 'package.json'))?.['version'];
  const file = posix.join(ctx.project, 'package.json');
  if (typeof version !== 'string' || !ctx.exists(file)) return;
  const pkg = JSON.parse(ctx.read(file)) as Manifest;
  if (pkg['version'] === version) return;
  pkg['version'] = version;
  ctx.write(file, `${JSON.stringify(pkg, null, 2)}\n`);
  ctx.did(`${file}: took the version ${version} of the app, which the moved code reads`);
}

/** The scripts copied, by name, the packages whose commands they run and the
 * steps left. */
export type CarriedScripts = { packages: string[]; notes: string[]; carried: Record<string, string> };

/** Scripts a package manager runs by itself on an install or a publication. */
const LIFECYCLE =
  /^((pre|post)?install|(pre|post)?prepare|(pre|post)?publish|prepublishOnly|(pre|post)pack|dependencies)$/;

/** Copies to the project the scripts of the app it lacks, but those that run
 * Next.js, and answers the packages whose commands the copied scripts run and
 * the steps left. */
export function carryScripts(root: string, app: string, ctx: CodemodContext): CarriedScripts {
  const file = posix.join(ctx.project, 'package.json');
  const source = readJSON(join(root, app, 'package.json')) ?? {};
  if (!ctx.exists(file)) return { packages: [], notes: [], carried: {} };
  const pkg = JSON.parse(ctx.read(file)) as Manifest;
  const scripts = { ...table(pkg, 'scripts') };
  const notes: string[] = [];
  const carried: string[] = [];
  const next: string[] = [];
  for (const [name, command] of Object.entries(table(source, 'scripts'))) {
    if (LIFECYCLE.test(name))
      notes.push(
        `${file}: the ${name} script of the app, \`${command}\`, runs with the package manager: not carried, add it by hand where it belongs`,
      );
    else if (RUNS_NEXT.test(command)) next.push(name);
    else if (scripts[name] === undefined) {
      scripts[name] = command;
      carried.push(name);
    } else if (scripts[name] !== command)
      notes.push(
        `${file}: keeps its own ${name} script, where the app's ran \`${command}\`${name === 'build' ? ': run its steps before the build: services.md#steps-before-the-build' : ''}`,
      );
  }
  if (next.length) notes.push(`${file}: the scripts ${next.join(', ')} of the app run Next.js: not carried`);
  if (carried.length) {
    pkg['scripts'] = scripts;
    ctx.write(file, `${JSON.stringify(pkg, null, 2)}\n`);
    ctx.did(`${file}: took the scripts ${carried.join(', ')} of the app`);
  }
  const words = new Set(carried.flatMap((n) => (scripts[n] as string).split(/[\s&|;"'()]+/)));
  const packages = Object.keys({ ...table(source, 'dependencies'), ...table(source, 'devDependencies') }).filter(
    (name) => name !== 'next' && commandsOf(root, app, name).some((c) => words.has(c)),
  );
  // the client prisma generates imports it, and git ignores that code
  if (packages.includes('prisma') && table(source, 'dependencies')['@prisma/client'] !== undefined)
    packages.push('@prisma/client');
  return { packages, notes, carried: Object.fromEntries(carried.map((n) => [n, scripts[n] as string])) };
}

/** The steps the app's build script runs beside next build, each script it
 * names by npm-run-all included. */
export function buildSteps(root: string, app: string): string[] {
  const scripts = table(readJSON(join(root, app, 'package.json')) ?? {}, 'scripts');
  const build = scripts['build'];
  if (!build) return [];
  const pre = scripts['prebuild'] ? ['prebuild'] : [];
  const steps = build.split(/\s*(?:&&|;)\s*/).flatMap((step) => {
    const all = /^(?:npm-run-all|run-s|run-p)\s+(.+)$/.exec(step);
    return all ? (all[1] as string).split(/\s+/).filter((s) => !s.startsWith('-')) : [step];
  });
  const runsNext = (step: string) =>
    RUNS_NEXT.test(scripts[step.replace(/^(?:npm|pnpm|yarn|bun)\s+(?:run\s+)?/, '')] ?? step);
  return [...pre, ...steps.filter((s) => s && !runsNext(s))];
}

/** The commands an installed package of the app provides. */
function commandsOf(root: string, app: string, name: string): string[] {
  for (let dir = app; ; dir = posix.dirname(dir)) {
    const pkg = readJSON(join(root, dir, 'node_modules', name, 'package.json'));
    if (pkg) {
      const bin = pkg['bin'];
      if (typeof bin === 'string') return [posix.basename(name)];
      return bin && typeof bin === 'object' ? Object.keys(bin) : [];
    }
    if (dir === '.' || dir === '') return [];
  }
}
