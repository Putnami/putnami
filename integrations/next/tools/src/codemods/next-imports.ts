// next-imports: the next/* components with a counterpart. `Link` of next/link
// becomes `Link` of @putnami/web, with `to` in place of `href`; next/image an
// `<img>`; next/form a `<form>`; next/script `Script` of @putnami/web. The
// imports the codemod cannot port, next/navigation and next/font, are left
// with a note naming their reference.
import { imports, ts, walk } from '../core/ast';
import { Editor, ensureNamedImport, insertImportLine, quoteOf, semiOf } from '../core/edits';
import type { CodemodContext } from './context';

/** next/image props an `<img>` has no use for. */
const IMAGE_ONLY_PROPS = [
  'priority',
  'fill',
  'placeholder',
  'blurDataURL',
  'quality',
  'unoptimized',
  'loader',
  'overrideSrc',
];

export function nextImports(ctx: CodemodContext) {
  for (const path of ctx.sourceFiles()) {
    const text = ctx.read(path);
    if (!text.includes('next/')) continue;
    for (const n of transformNextImports(ctx, path)) ctx.note(`${path}: ${n}`);
  }
}

export function transformNextImports(ctx: CodemodContext, path: string): string[] {
  const notes: string[] = [];
  const text = ctx.read(path);
  const sf = ctx.parse(path);
  const editor = new Editor(text);
  const tags = new Map<string, string>(); // local component name → its replacement tag
  const webImports: { name: string; alias: string }[] = [];
  const hrefToTo = new Set<string>();
  const strip = new Map<string, string[]>();
  for (const imp of imports(sf)) {
    if (!ts.isImportDeclaration(imp.node)) continue;
    const local = imp.defaultName;
    switch (imp.specifier) {
      case 'next/link':
        if (local) {
          webImports.push({ name: 'Link', alias: local });
          hrefToTo.add(local);
          editor.removeStatement(sf, imp.node);
        }
        break;
      case 'next/image':
        if (local) {
          tags.set(local, 'img');
          strip.set(local, IMAGE_ONLY_PROPS);
          editor.removeStatement(sf, imp.node);
          notes.push('next/image became <img>: no optimizer; a fill image needs its own positioning');
        }
        break;
      case 'next/form':
        if (local) {
          tags.set(local, 'form');
          editor.removeStatement(sf, imp.node);
        }
        break;
      case 'next/script':
        if (local) {
          webImports.push({ name: 'Script', alias: local });
          strip.set(local, ['strategy', 'onLoad', 'onReady']);
          editor.removeStatement(sf, imp.node);
          notes.push('next/script became Script of @putnami/web: add its host to the page CSP (services.md)');
        }
        break;
      case 'next/navigation':
        notes.push('imports next/navigation: mapping.md#nextnavigation-nextlink-and-friends');
        break;
      case 'next/font/google':
      case 'next/font/local':
        notes.push(`imports ${imp.specifier}: services.md`);
        break;
    }
  }
  walk(sf, (node) => {
    if (!(ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node) || ts.isJsxClosingElement(node))) return;
    if (!ts.isIdentifier(node.tagName)) return;
    const name = node.tagName.text;
    const tag = tags.get(name);
    if (tag) editor.replaceNode(sf, node.tagName, tag);
    if (ts.isJsxClosingElement(node)) return;
    for (const attr of node.attributes.properties) {
      if (!ts.isJsxAttribute(attr) || !ts.isIdentifier(attr.name)) continue;
      const attrName = attr.name.text;
      if (hrefToTo.has(name) && attrName === 'href') {
        const value = attr.initializer;
        if (value && ts.isStringLiteral(value) && /^[a-z]+:/i.test(value.text)) {
          notes.push(
            `an external link at line ${sf.getLineAndCharacterOfPosition(attr.getStart(sf)).line + 1}: use <a href> for it`,
          );
        }
        editor.replaceNode(sf, attr.name, 'to');
      }
      // the attribute goes with the space before it, and nothing else of its line
      if (strip.get(name)?.includes(attrName)) editor.replace(attr.getFullStart(), attr.getEnd(), '');
    }
  });
  if (!editor.changed) return notes;
  let out = editor.apply();
  for (const { name, alias } of webImports) {
    const sf2 = ts.createSourceFile(path, out, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
    const ed = new Editor(out);
    if (name === alias) ensureNamedImport(ed, sf2, '@putnami/web', name);
    else
      insertImportLine(
        ed,
        sf2,
        `import { ${name} as ${alias} } from ${quoteOf(sf2)}@putnami/web${quoteOf(sf2)}${semiOf(sf2)}\n`,
      );
    out = ed.apply();
  }
  ctx.write(path, out);
  return notes;
}
