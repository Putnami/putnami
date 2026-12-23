// client-env: Next.js inlined process.env reads in client code; the Putnami
// client bundle replaces only NODE_ENV, and any other read throws at
// hydration. A Putnami page renders on the client too, so the client bundle
// holds every module a page, layout or "use client" module reaches, shared
// modules included. In each of them, each other read is guarded so that the
// browser reads undefined; a value the browser needs comes from a loader. A
// value Next.js inlined, NEXT_PUBLIC_* or a name of the env block of
// next.config, is left as written: declared under putnami.react.public, the
// build inlines it, which a guard would defeat.
import { posix } from 'node:path';
import { walkFiles } from '../core/files';
import { directives, imports, processEnvReads, ts } from '../core/ast';
import { Editor } from '../core/edits';
import { CodemodContext } from './context';

export function clientEnv(ctx: CodemodContext) {
  // a module this migration neither writes nor puts in the client bundle was
  // listed by the one that did
  const held = new Set(
    clientModules(new CodemodContext(ctx.root, ctx.project, [], undefined, undefined, null, ctx.aliases)),
  );
  for (const path of clientModules(ctx)) {
    if (!ctx.read(path).includes('process.env')) continue;
    const sf = ctx.parse(path);
    const editor = new Editor(ctx.read(path));
    const names: string[] = [];
    const inlined = new Set<string>();
    for (const read of processEnvReads(sf)) {
      if (read.name === 'NODE_ENV' || guarded(read.node)) continue;
      if (read.name.startsWith('NEXT_PUBLIC_') || ctx.publicEnv.has(read.name)) {
        if (!ctx.declaredPublic.has(read.name) && (ctx.files.includes(path) || !held.has(path))) inlined.add(read.name);
        continue;
      }
      editor.replaceNode(sf, read.node, `(typeof process === "undefined" ? undefined : ${read.node.getText(sf)})`);
      names.push(read.name);
    }
    if (inlined.size)
      ctx.note(
        `${path}: reads ${[...inlined].join(', ')}, which Next.js inlined: declare each under putnami.react.public in conf/.env.yaml (mapping.md#client-processenv-and-base-path)`,
      );
    if (!editor.changed) continue;
    ctx.write(path, editor.apply());
    ctx.note(
      `${path}: guarded the client reads of ${[...new Set(names)].join(', ')}; a value the browser needs comes from a loader (mapping.md#client-processenv-and-base-path)`,
    );
  }
}

/** The files of a page folder that only the server runs. */
const SERVER_FILES = /^(loader|action|layout\.loader|route|get|post|put|patch|delete)\.(t|j)sx?$/;

/** The project's source files the client bundle holds: the modules of its
 * app directory but the loaders and actions, every "use client" module this
 * migration writes, and the project modules they import, transitively,
 * through relative paths and the project's aliases. */
export function clientModules(ctx: CodemodContext): string[] {
  const appDir = ctx.appDir();
  const isSource = (p: string) => /\.(t|j)sx?$/.test(p) && !p.endsWith('.d.ts');
  const roots = new Set<string>();
  for (const path of [...walkFiles(ctx.root, appDir), ...ctx.pending.keys()])
    if (
      path.startsWith(`${appDir}/`) &&
      isSource(path) &&
      ctx.exists(path) &&
      !SERVER_FILES.test(posix.basename(path)) &&
      !/\.(test|spec)\.[^.]+$/.test(path)
    )
      roots.add(path);
  for (const path of ctx.sourceFiles()) if (directives(ctx.parse(path)).includes('use client')) roots.add(path);
  const reached = new Set<string>();
  const queue = [...roots];
  while (queue.length) {
    const path = queue.pop() as string;
    if (reached.has(path)) continue;
    reached.add(path);
    for (const imp of imports(ctx.parse(path))) {
      if (imp.typeOnly || imp.mock) continue;
      const found = resolveInProject(ctx, path, imp.specifier);
      if (found && !reached.has(found)) queue.push(found);
    }
  }
  return [...reached].sort();
}

/** The project file an import names, through a relative path or an alias
 * of the project, the app's aliases mapped on its src/. */
function resolveInProject(ctx: CodemodContext, from: string, specifier: string): string | null {
  let base: string;
  const alias = [...ctx.aliases].find(([prefix]) => specifier.startsWith(prefix));
  if (specifier.startsWith('.')) base = posix.join(posix.dirname(from), specifier);
  else if (alias) base = posix.join(alias[1], specifier.slice(alias[0].length));
  else return null;
  if (!base.startsWith(`${ctx.project}/`)) return null;
  const exts = ['.ts', '.tsx', '.js', '.jsx'];
  for (const candidate of [base, ...exts.map((e) => base + e), ...exts.map((e) => `${base}/index${e}`)])
    if (/\.(t|j)sx?$/.test(candidate) && ctx.exists(candidate)) return candidate;
  return null;
}

/** Whether a read sits in the false branch of a `typeof process` test. */
function guarded(node: ts.Node): boolean {
  for (let n: ts.Node | undefined = node.parent; n; n = n.parent) {
    if (ts.isConditionalExpression(n) && /typeof\s+process/.test(n.condition.getText())) return true;
  }
  return false;
}
