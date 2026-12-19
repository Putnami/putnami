// Text edits at source positions, applied back to front, and the import
// helpers every codemod needs.
import { type ImportInfo, imports, ts, usesIdentifier } from './ast';

export type Edit = { start: number; end: number; text: string };

export class Editor {
  readonly edits: Edit[] = [];
  constructor(readonly text: string) {}

  replace(start: number, end: number, text: string) {
    this.edits.push({ start, end, text });
  }
  insert(at: number, text: string) {
    this.edits.push({ start: at, end: at, text });
  }
  replaceNode(sf: ts.SourceFile, node: ts.Node, text: string) {
    this.replace(node.getStart(sf), node.getEnd(), text);
  }
  /** Removes a whole statement with its trailing newline. */
  removeStatement(sf: ts.SourceFile, node: ts.Node) {
    const start = lineStart(this.text, node.getStart(sf));
    let end = node.getEnd();
    while (end < this.text.length && (this.text[end] === ' ' || this.text[end] === '\t')) end++;
    if (this.text[end] === '\n') end++;
    // no double blank line where the statement was
    if (start >= 2 && this.text[start - 1] === '\n' && this.text[start - 2] === '\n' && this.text[end] === '\n') end++;
    this.replace(start, end, '');
  }
  get changed() {
    return this.edits.length > 0;
  }
  apply(): string {
    const sorted = [...this.edits].sort((a, b) => b.start - a.start || b.end - a.end);
    let out = this.text;
    let lastStart = Number.POSITIVE_INFINITY;
    for (const e of sorted) {
      if (e.end > lastStart) {
        throw new Error(`overlapping edits at ${e.start}-${e.end}`);
      }
      out = out.slice(0, e.start) + e.text + out.slice(e.end);
      lastStart = e.start;
    }
    return out;
  }
}

export function lineStart(text: string, pos: number): number {
  let i = pos;
  while (i > 0 && text[i - 1] !== '\n') i--;
  return i;
}

/** The quote character the file uses for imports. */
export function quoteOf(sf: ts.SourceFile): string {
  for (const imp of imports(sf)) {
    const raw = imp.node.getText?.(sf);
    if (raw?.includes("'")) return "'";
    if (raw?.includes('"')) return '"';
  }
  return '"';
}

/** Whether the file ends its statements with semicolons. */
export function semiOf(sf: ts.SourceFile): string {
  const first = sf.statements.find((s) => ts.isImportDeclaration(s));
  if (!first) return ';';
  return first.getText(sf).trimEnd().endsWith(';') ? ';' : '';
}

/**
 * Adds `import { name } from "specifier"` unless the file imports it already;
 * merges into an existing import of the same module.
 */
export function ensureNamedImport(
  editor: Editor,
  sf: ts.SourceFile,
  specifier: string,
  name: string,
  opts: { typeOnly?: boolean; skipNodes?: ts.Node[] } = {},
) {
  const q = quoteOf(sf);
  const semi = semiOf(sf);
  const all = imports(sf).filter((i) => ts.isImportDeclaration(i.node));
  const same = all.find(
    (i) => i.specifier === specifier && !i.namespaceName && !(opts.skipNodes ?? []).includes(i.node),
  );
  if (same?.named.some((n) => n.alias === name)) return;
  if (same && !same.typeOnly && (same.named.length > 0 || !same.defaultName)) {
    const clause = (same.node as ts.ImportDeclaration).importClause?.namedBindings;
    if (clause && ts.isNamedImports(clause)) {
      const last = clause.elements[clause.elements.length - 1];
      if (last) {
        editor.insert(last.getEnd(), `, ${opts.typeOnly ? 'type ' : ''}${name}`);
        return;
      }
    }
  }
  const line = `import ${opts.typeOnly ? 'type ' : ''}{ ${name} } from ${q}${specifier}${q}${semi}\n`;
  insertImportLine(editor, sf, line);
}

export function ensureDefaultImport(editor: Editor, sf: ts.SourceFile, specifier: string, name: string) {
  const q = quoteOf(sf);
  const semi = semiOf(sf);
  if (imports(sf).some((i) => i.specifier === specifier && i.defaultName === name)) return;
  insertImportLine(editor, sf, `import ${name} from ${q}${specifier}${q}${semi}\n`);
}

/** Biome-like import groups: builtins, packages, aliases, relative. */
function importRank(spec: string): number {
  if (/^(node|bun):/.test(spec)) return 0;
  if (spec.startsWith('.')) return 3;
  if (/^(@\/|~\/|#)/.test(spec)) return 2;
  return 1;
}

export function compareImports(a: string, b: string): number {
  return importRank(a) - importRank(b) || (a < b ? -1 : a > b ? 1 : 0);
}

/**
 * Inserts an import line among the imports: at its sorted place when the
 * file's imports are sorted, else after the last one (after the directives
 * when there is none).
 */
export function insertImportLine(editor: Editor, sf: ts.SourceFile, line: string) {
  const decls = sf.statements.filter((s): s is ts.ImportDeclaration => ts.isImportDeclaration(s));
  const last = decls[decls.length - 1];
  const spec = line.match(/from\s+["']([^"']+)["']/)?.[1];
  if (last && spec) {
    const specs = decls.map((d) => (d.moduleSpecifier as ts.StringLiteral).text);
    const sorted = specs.every((s, i) => i === 0 || compareImports(specs[i - 1] as string, s) <= 0);
    if (sorted) {
      const before = decls.find((d) => compareImports(spec, (d.moduleSpecifier as ts.StringLiteral).text) < 0);
      if (before) {
        editor.insert(lineStart(editor.text, before.getStart(sf)), line);
        return;
      }
    }
  }
  if (last) {
    let end = last.getEnd();
    if (editor.text[end] === '\n') end++;
    editor.insert(end, line);
    return;
  }
  // after "use client" / "use server"
  let pos = 0;
  for (const stmt of sf.statements) {
    if (ts.isExpressionStatement(stmt) && ts.isStringLiteral(stmt.expression)) {
      pos = stmt.getEnd();
      if (editor.text[pos] === '\n') pos++;
    } else break;
  }
  // a blank line between the new import and the code
  editor.insert(pos, editor.text[pos] === '\n' || pos >= editor.text.length ? line : `${line}\n`);
}

/**
 * Drops the named bindings `names` from an import; the whole declaration
 * when nothing is left.
 */
export function removeImportNames(editor: Editor, sf: ts.SourceFile, imp: ImportInfo, names: string[]) {
  const decl = imp.node as ts.ImportDeclaration;
  const keep = imp.named.filter((n) => !names.includes(n.alias));
  if (keep.length === imp.named.length) return;
  if (keep.length === 0 && !imp.defaultName) {
    editor.removeStatement(sf, decl);
    return;
  }
  const bindings = decl.importClause?.namedBindings;
  if (!bindings) return;
  if (!keep.length) {
    // `import X, { a } from` → `import X from`
    const clause = decl.importClause as ts.ImportClause;
    editor.replace((clause.name as ts.Identifier).getEnd(), bindings.getEnd(), '');
    return;
  }
  const parts = keep.map(
    (n) => `${n.typeOnly ? 'type ' : ''}${n.name === n.alias ? n.name : `${n.name} as ${n.alias}`}`,
  );
  editor.replaceNode(sf, bindings, `{ ${parts.join(', ')} }`);
}

/** Removes the imports of `specifier` whose bindings the file no longer uses. */
export function pruneUnusedImports(
  text: string,
  path: string,
  specifiers: string[],
  parse: (p: string, t: string) => ts.SourceFile,
): string {
  const sf = parse(path, text);
  const editor = new Editor(text);
  for (const imp of imports(sf)) {
    if (!specifiers.includes(imp.specifier) || !ts.isImportDeclaration(imp.node)) continue;
    const unused = imp.named.filter((n) => !usesIdentifier(sf, n.alias)).map((n) => n.alias);
    const defaultUnused = imp.defaultName && !usesIdentifier(sf, imp.defaultName);
    if (unused.length === imp.named.length && (!imp.defaultName || defaultUnused) && !imp.namespaceName) {
      editor.removeStatement(sf, imp.node);
    } else if (unused.length) {
      removeImportNames(editor, sf, imp, unused);
    }
  }
  return editor.changed ? editor.apply() : text;
}

export function unifiedDiff(path: string, before: string, after: string, toPath = path): string {
  const a = before.split('\n');
  const b = after.split('\n');
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }
  const from = Math.max(0, start - 2);
  const out = [`--- a/${path}`, `+++ b/${toPath}`, `@@ -${from + 1} +${from + 1} @@`];
  for (let i = from; i < start; i++) out.push(` ${a[i]}`);
  for (let i = start; i < endA; i++) out.push(`-${a[i]}`);
  for (let i = start; i < endB; i++) out.push(`+${b[i]}`);
  for (let i = endA; i < Math.min(a.length, endA + 2); i++) out.push(` ${a[i]}`);
  return `${out.join('\n')}\n`;
}
