// fetch-cache: `fetch(url, { next: { revalidate: N } })` used the data
// cache of Next.js; `fetchWithRevalidate(url, N)` keeps successful GET answers
// in memory for N seconds. Other options of the call are passed through.
import { property, ts, walk } from '../core/ast';
import { Editor, ensureNamedImport } from '../core/edits';
import type { CodemodContext } from './context';

export function fetchCache(ctx: CodemodContext) {
  let count = 0;
  for (const path of ctx.sourceFiles()) {
    const text = ctx.read(path);
    if (!text.includes('next:') && !text.includes('next :')) continue;
    const sf = ctx.parse(path);
    const editor = new Editor(text);
    walk(sf, (node) => {
      if (!ts.isCallExpression(node) || !ts.isIdentifier(node.expression) || node.expression.text !== 'fetch') return;
      const [url, opts] = node.arguments;
      if (!url || !opts || !ts.isObjectLiteralExpression(opts)) return;
      const next = property(opts, 'next');
      if (!next) return;
      const line = sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1;
      if (!ts.isObjectLiteralExpression(next.initializer)) {
        ctx.note(`${path}:${line}: next options are not a literal: port by hand`);
        return;
      }
      const revalidate = property(next.initializer, 'revalidate');
      const tags = property(next.initializer, 'tags');
      if (!revalidate || next.initializer.properties.length > (tags ? 2 : 1)) {
        ctx.note(`${path}:${line}: next options other than revalidate (${next.initializer.getText(sf)}): port by hand`);
        return;
      }
      if (revalidate.initializer.getText(sf) === 'false') {
        ctx.note(`${path}:${line}: revalidate: false caches forever: use a large number or cache at startup`);
        return;
      }
      if (tags) ctx.note(`${path}:${line}: next.tags dropped (no revalidateTag in Putnami)`);
      const rest = opts.properties.filter((p) => p !== next);
      const restText = rest.length ? `, { ${rest.map((p) => p.getText(sf)).join(', ')} }` : '';
      editor.replaceNode(
        sf,
        node,
        `fetchWithRevalidate(${url.getText(sf)}, ${revalidate.initializer.getText(sf)}${restText})`,
      );
      count++;
    });
    if (!editor.changed) continue;
    const out = editor.apply();
    const sf2 = ts.createSourceFile(
      path,
      out,
      ts.ScriptTarget.Latest,
      true,
      path.endsWith('x') ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
    );
    const ed2 = new Editor(out);
    ensureNamedImport(ed2, sf2, ctx.moduleImport('lib/fetch-cache.ts'), 'fetchWithRevalidate');
    ctx.write(path, ed2.apply());
  }
  if (count) {
    ctx.ensureTemplate('lib/fetch-cache.ts', 'lib/fetch-cache.ts');
    ctx.note(`${count} fetch call(s) rewritten`);
  }
}
