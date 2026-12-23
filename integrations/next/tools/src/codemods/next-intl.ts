// next-intl: next-intl is use-intl, its core, with the wiring of Next.js around
// it. Its hooks and types keep their names in use-intl, and
// NextIntlClientProvider is IntlProvider. What next-intl adds for Next.js, its
// server functions, routing and middleware, is left with a note.
import { imports, ts, walk } from '../core/ast';
import { Editor } from '../core/edits';
import type { CodemodContext } from './context';

const RULE = 'mapping.md#next-intl';
const PROVIDER = 'NextIntlClientProvider';

export function nextIntl(ctx: CodemodContext) {
  for (const path of ctx.files) {
    if (!/\.(t|j)sx?$/.test(path) || !ctx.read(path).includes('next-intl')) continue;
    const sf = ctx.parse(path);
    const editor = new Editor(ctx.read(path));
    const rename = (literal: ts.StringLiteral) => {
      const quote = literal.getText(sf)[0];
      editor.replaceNode(sf, literal, `${quote}use-intl${quote}`);
    };
    let local: string | undefined; // the provider, when the module imports it under its own name
    for (const imp of imports(sf)) {
      if (imp.specifier.startsWith('next-intl/')) ctx.note(`${path}: imports ${imp.specifier}: ${RULE}`);
      if (imp.specifier !== 'next-intl') continue;
      rename(imp.literal);
      if (imp.named.some((n) => n.name === 'useExtracted'))
        ctx.note(`${path}: imports useExtracted, which use-intl does not have: ${RULE}`);
      const clause = ts.isImportDeclaration(imp.node)
        ? imp.node.importClause?.namedBindings
        : ts.isExportDeclaration(imp.node)
          ? imp.node.exportClause
          : undefined;
      if (!clause || !(ts.isNamedImports(clause) || ts.isNamedExports(clause))) continue;
      for (const el of clause.elements) {
        if ((el.propertyName ?? el.name).text !== PROVIDER) continue;
        if (el.propertyName) editor.replaceNode(sf, el.propertyName, 'IntlProvider');
        // a re-export keeps its name for the modules that import it
        else if (ts.isNamedExports(clause)) editor.insert(el.name.getStart(sf), 'IntlProvider as ');
        else editor.replaceNode(sf, el.name, 'IntlProvider');
        if (ts.isNamedImports(clause)) local = el.name.text;
      }
    }
    if (local) {
      const name = local === PROVIDER ? 'IntlProvider' : local;
      walk(sf, (node) => {
        if (!ts.isIdentifier(node) || node.text !== local) return;
        const parent = node.parent;
        if (ts.isImportSpecifier(parent)) return;
        if (
          (ts.isJsxOpeningElement(parent) || ts.isJsxSelfClosingElement(parent)) &&
          !parent.attributes.properties.some((p) => ts.isJsxSpreadAttribute(p)) &&
          !['locale', 'messages'].every((prop) =>
            parent.attributes.properties.some((p) => p.name?.getText(sf) === prop),
          )
        )
          ctx.note(
            `${path}: <${name}> takes its locale and messages as props, which next-intl read from its request configuration: ${RULE}`,
          );
        if (name === local) return;
        if ((ts.isPropertyAccessExpression(parent) || ts.isPropertyAssignment(parent)) && parent.name === node) return;
        if (ts.isExportSpecifier(parent)) {
          if (parent.parent.parent.moduleSpecifier || (parent.propertyName && parent.propertyName !== node)) return;
          if (parent.propertyName) editor.replaceNode(sf, node, name);
          else editor.insert(node.getStart(sf), `${name} as `);
        } else if (ts.isShorthandPropertyAssignment(parent)) editor.replaceNode(sf, node, `${local}: ${name}`);
        else editor.replaceNode(sf, node, name);
      });
    }
    // the types an app declares for its messages
    for (const stmt of sf.statements)
      if (ts.isModuleDeclaration(stmt) && ts.isStringLiteral(stmt.name) && stmt.name.text === 'next-intl')
        rename(stmt.name);
    if (editor.changed) ctx.write(path, editor.apply());
  }
}
