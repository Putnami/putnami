// client-env: Next.js inlined process.env reads in client code; the Putnami
// client bundle replaces only NODE_ENV, and any other read throws at
// hydration. In a "use client" module, each other read is guarded so that the
// browser reads undefined; a value the browser needs comes from a loader.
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
    for (const read of processEnvReads(sf)) {
      if (read.name === 'NODE_ENV' || guarded(read.node)) continue;
      editor.replaceNode(sf, read.node, `(typeof process === "undefined" ? undefined : ${read.node.getText(sf)})`);
      names.push(read.name);
    }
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
