// server-only: `import "server-only"` throws under Bun, which does not
// set the react-server condition. Removing it changes nothing else: Putnami
// does not bundle a server module into the client unless a client module
// imports it (the plan lists client modules).
import { imports, ts } from '../core/ast';
import { Editor } from '../core/edits';
import type { CodemodContext } from './context';

export function serverOnly(ctx: CodemodContext) {
  let count = 0;
  for (const path of ctx.sourceFiles()) {
    if (!ctx.read(path).includes('server-only')) continue;
    const sf = ctx.parse(path);
    const editor = new Editor(ctx.read(path));
    for (const imp of imports(sf)) {
      if (imp.specifier === 'server-only' && ts.isImportDeclaration(imp.node) && !imp.node.importClause) {
        editor.removeStatement(sf, imp.node);
        count++;
      }
    }
    if (editor.changed) ctx.write(path, editor.apply());
  }
  if (count) ctx.note(`${count} import(s) removed`);
}
