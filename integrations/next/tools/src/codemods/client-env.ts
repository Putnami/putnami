// client-env: Next.js inlined process.env reads in client code; the Putnami
// client bundle replaces only NODE_ENV, and any other read throws at
// hydration. In a "use client" module, each other read is guarded so that the
// browser reads undefined; a value the browser needs comes from a loader. A
// value Next.js inlined, NEXT_PUBLIC_* or a name of the env block of
// next.config, is left as written: declared under putnami.react.public, the
// build inlines it, which a guard would defeat.
import { directives, processEnvReads, ts } from '../core/ast';
import { Editor } from '../core/edits';
import type { CodemodContext } from './context';

export function clientEnv(ctx: CodemodContext) {
  for (const path of ctx.sourceFiles()) {
    if (!ctx.read(path).includes('process.env')) continue;
    const sf = ctx.parse(path);
    if (!directives(sf).includes('use client')) continue;
    const editor = new Editor(ctx.read(path));
    const names: string[] = [];
    const inlined = new Set<string>();
    for (const read of processEnvReads(sf)) {
      if (read.name === 'NODE_ENV' || guarded(read.node)) continue;
      if (read.name.startsWith('NEXT_PUBLIC_') || ctx.publicEnv.has(read.name)) {
        inlined.add(read.name);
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

/** Whether a read sits in the false branch of a `typeof process` test. */
function guarded(node: ts.Node): boolean {
  for (let n: ts.Node | undefined = node.parent; n; n = n.parent) {
    if (ts.isConditionalExpression(n) && /typeof\s+process/.test(n.condition.getText())) return true;
  }
  return false;
}
