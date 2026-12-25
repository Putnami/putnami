// TypeScript AST helpers shared by the inventory and the codemods. The
// codemods edit the source text at AST positions, so that the formatting and
// comments of untouched code stay as they were.
import ts from 'typescript';

export { ts };

/** The syntax trees of this run, by path: one migrate reads a file of the app
 * several times, and a tree is never changed. */
const parsed = new Map<string, ts.SourceFile>();

/** The syntax tree of a text, parsed once for the same path and text. */
export function parse(path: string, text: string): ts.SourceFile {
  const known = parsed.get(path);
  if (known?.text === text) return known;
  const kind = path.endsWith('.tsx')
    ? ts.ScriptKind.TSX
    : path.endsWith('.jsx')
      ? ts.ScriptKind.JSX
      : path.endsWith('.js') || path.endsWith('.mjs') || path.endsWith('.cjs')
        ? ts.ScriptKind.JSX
        : ts.ScriptKind.TS;
  const sf = ts.createSourceFile(path, text, ts.ScriptTarget.Latest, true, kind);
  parsed.set(path, sf);
  return sf;
}

/** The directive prologue: `"use client"`, `"use server"`. */
export function directives(sf: ts.SourceFile): string[] {
  const out: string[] = [];
  for (const stmt of sf.statements) {
    if (ts.isExpressionStatement(stmt) && ts.isStringLiteral(stmt.expression)) {
      out.push(stmt.expression.text);
    } else {
      break;
    }
  }
  return out;
}

export type ImportInfo = {
  node: ts.Node;
  /** The string literal that names the module. */
  literal: ts.StringLiteral;
  specifier: string;
  typeOnly: boolean;
  /** A module a test mocks or asks its runner for, such as vi.mock("x"). */
  mock?: boolean;
  defaultName?: string;
  namespaceName?: string;
  named: { name: string; alias: string; typeOnly: boolean }[];
  line: number;
};

const importsOf = new WeakMap<ts.SourceFile, ImportInfo[]>();

export function imports(sf: ts.SourceFile): ImportInfo[] {
  const known = importsOf.get(sf);
  if (known) return known;
  const out: ImportInfo[] = [];
  importsOf.set(sf, out);
  for (const stmt of sf.statements) {
    if (ts.isImportDeclaration(stmt) && ts.isStringLiteral(stmt.moduleSpecifier)) {
      const clause = stmt.importClause;
      const info: ImportInfo = {
        node: stmt,
        literal: stmt.moduleSpecifier,
        specifier: stmt.moduleSpecifier.text,
        typeOnly: Boolean(clause?.isTypeOnly),
        named: [],
        line: lineOf(sf, stmt),
      };
      if (clause?.name) info.defaultName = clause.name.text;
      const bindings = clause?.namedBindings;
      if (bindings && ts.isNamespaceImport(bindings)) info.namespaceName = bindings.name.text;
      if (bindings && ts.isNamedImports(bindings)) {
        for (const el of bindings.elements) {
          info.named.push({
            name: (el.propertyName ?? el.name).text,
            alias: el.name.text,
            typeOnly: el.isTypeOnly,
          });
        }
      }
      out.push(info);
    } else if (ts.isExportDeclaration(stmt) && stmt.moduleSpecifier && ts.isStringLiteral(stmt.moduleSpecifier)) {
      const info: ImportInfo = {
        node: stmt,
        literal: stmt.moduleSpecifier,
        specifier: stmt.moduleSpecifier.text,
        typeOnly: stmt.isTypeOnly,
        named: [],
        line: lineOf(sf, stmt),
      };
      if (stmt.exportClause && ts.isNamedExports(stmt.exportClause)) {
        for (const el of stmt.exportClause.elements) {
          info.named.push({
            name: (el.propertyName ?? el.name).text,
            alias: el.name.text,
            typeOnly: el.isTypeOnly,
          });
        }
      }
      out.push(info);
    }
  }
  // dynamic import("x"), require("x") and the modules a test mocks
  const visit = (node: ts.Node) => {
    const mock = ts.isCallExpression(node) && mocksModule(node.expression);
    // the type of a module, `typeof import("x")`
    if (ts.isImportTypeNode(node) && ts.isLiteralTypeNode(node.argument) && ts.isStringLiteral(node.argument.literal)) {
      const literal = node.argument.literal;
      out.push({ node, literal, specifier: literal.text, typeOnly: true, named: [], line: lineOf(sf, node) });
    }
    if (
      ts.isCallExpression(node) &&
      (mock ||
        node.expression.kind === ts.SyntaxKind.ImportKeyword ||
        (ts.isIdentifier(node.expression) && node.expression.text === 'require')) &&
      node.arguments[0] &&
      ts.isStringLiteral(node.arguments[0])
    ) {
      out.push({
        node,
        literal: node.arguments[0],
        specifier: node.arguments[0].text,
        typeOnly: false,
        ...(mock ? { mock } : {}),
        named: [],
        line: lineOf(sf, node),
      });
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return out;
}

/** The functions of a test runner's object that take a module's specifier. */
const MOCK_CALLS: Record<string, readonly string[]> = {
  vi: ['mock', 'unmock', 'doMock', 'doUnmock', 'importActual', 'importMock'],
  jest: ['mock', 'unmock', 'doMock', 'dontMock', 'setMock', 'requireActual', 'requireMock', 'unstable_mockModule'],
  mock: ['module'],
};

/** Whether a call names a module for a test runner: vi.mock, jest.mock and
 * their kin, or mock.module of bun:test and node:test. */
export function mocksModule(callee: ts.Expression): boolean {
  return (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    (MOCK_CALLS[callee.expression.text]?.includes(callee.name.text) ?? false)
  );
}

export function lineOf(sf: ts.SourceFile, node: ts.Node): number {
  return sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1;
}

export function walk(node: ts.Node, visit: (node: ts.Node) => void) {
  visit(node);
  ts.forEachChild(node, (child) => walk(child, visit));
}

export function hasModifier(node: ts.Node, kind: ts.SyntaxKind): boolean {
  return Boolean(ts.canHaveModifiers(node) && ts.getModifiers(node)?.some((m) => m.kind === kind));
}

export type ExportInfo = {
  name: string;
  kind: 'function' | 'const' | 'class' | 'type' | 'default' | 'reexport';
  async: boolean;
  node: ts.Node;
  line: number;
};

/** Top-level exports of a module. */
export function exportsOf(sf: ts.SourceFile): ExportInfo[] {
  const out: ExportInfo[] = [];
  for (const stmt of sf.statements) {
    const exported = hasModifier(stmt, ts.SyntaxKind.ExportKeyword);
    const isDefault = hasModifier(stmt, ts.SyntaxKind.DefaultKeyword);
    if (ts.isFunctionDeclaration(stmt) && exported) {
      out.push({
        name: isDefault ? 'default' : (stmt.name?.text ?? 'default'),
        kind: isDefault ? 'default' : 'function',
        async: hasModifier(stmt, ts.SyntaxKind.AsyncKeyword),
        node: stmt,
        line: lineOf(sf, stmt),
      });
    } else if (ts.isVariableStatement(stmt) && exported) {
      for (const decl of stmt.declarationList.declarations) {
        if (!ts.isIdentifier(decl.name)) continue;
        const init = decl.initializer;
        const isFn = init && (ts.isArrowFunction(init) || ts.isFunctionExpression(init));
        out.push({
          name: decl.name.text,
          kind: 'const',
          async: Boolean(isFn && hasModifier(init, ts.SyntaxKind.AsyncKeyword)),
          node: decl,
          line: lineOf(sf, decl),
        });
      }
    } else if (ts.isClassDeclaration(stmt) && exported) {
      out.push({
        name: isDefault ? 'default' : (stmt.name?.text ?? 'default'),
        kind: 'class',
        async: false,
        node: stmt,
        line: lineOf(sf, stmt),
      });
    } else if ((ts.isTypeAliasDeclaration(stmt) || ts.isInterfaceDeclaration(stmt)) && exported) {
      out.push({ name: stmt.name.text, kind: 'type', async: false, node: stmt, line: lineOf(sf, stmt) });
    } else if (ts.isExportAssignment(stmt) && !stmt.isExportEquals) {
      out.push({ name: 'default', kind: 'default', async: false, node: stmt, line: lineOf(sf, stmt) });
    } else if (ts.isExportDeclaration(stmt) && stmt.exportClause && ts.isNamedExports(stmt.exportClause)) {
      for (const el of stmt.exportClause.elements) {
        out.push({
          name: el.name.text,
          kind: stmt.moduleSpecifier ? 'reexport' : 'const',
          async: false,
          node: el,
          line: lineOf(sf, el),
        });
      }
    }
  }
  return out;
}

/** `process.env.X` and `process.env["X"]` reads, with the variable name. */
export function processEnvReads(sf: ts.SourceFile): { name: string; node: ts.Node; line: number }[] {
  const out: { name: string; node: ts.Node; line: number }[] = [];
  walk(sf, (node) => {
    if ((ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) && isProcessEnv(node.expression)) {
      const name = ts.isPropertyAccessExpression(node)
        ? node.name.text
        : ts.isStringLiteral(node.argumentExpression)
          ? node.argumentExpression.text
          : '*';
      out.push({ name, node, line: lineOf(sf, node) });
    }
  });
  return out;
}

export function isProcessEnv(node: ts.Node): boolean {
  return (
    ts.isPropertyAccessExpression(node) &&
    node.name.text === 'env' &&
    ts.isIdentifier(node.expression) &&
    node.expression.text === 'process'
  );
}

/** The object literal property `name` of `obj`, or undefined. */
export function property(obj: ts.ObjectLiteralExpression, name: string): ts.PropertyAssignment | undefined {
  return obj.properties.find(
    (p): p is ts.PropertyAssignment =>
      ts.isPropertyAssignment(p) &&
      ((ts.isIdentifier(p.name) && p.name.text === name) || (ts.isStringLiteral(p.name) && p.name.text === name)),
  );
}

/** Evaluates a literal (string, number, boolean, array, object) or returns undefined. */
export function literalValue(node: ts.Node | undefined): unknown {
  if (!node) return undefined;
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text;
  if (ts.isNumericLiteral(node)) return Number(node.text);
  if (node.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (node.kind === ts.SyntaxKind.FalseKeyword) return false;
  if (ts.isAsExpression(node) || ts.isSatisfiesExpression(node) || ts.isParenthesizedExpression(node))
    return literalValue(node.expression);
  if (ts.isArrayLiteralExpression(node)) return node.elements.map((e) => literalValue(e));
  if (ts.isObjectLiteralExpression(node)) {
    const out: Record<string, unknown> = {};
    for (const p of node.properties) {
      if (ts.isPropertyAssignment(p) && (ts.isIdentifier(p.name) || ts.isStringLiteral(p.name))) {
        out[p.name.text] = literalValue(p.initializer);
      }
    }
    return out;
  }
  return undefined;
}

/** Names of the identifiers a node uses, for "is this import still used". */
export function usesIdentifier(sf: ts.SourceFile, name: string, except?: ts.Node): boolean {
  let used = false;
  walk(sf, (node) => {
    if (used || !ts.isIdentifier(node) || node.text !== name) return;
    if (except && node.pos >= except.pos && node.end <= except.end) return;
    const parent = node.parent;
    if (parent && (ts.isImportSpecifier(parent) || ts.isImportClause(parent) || ts.isNamespaceImport(parent))) return;
    if (parent && ts.isPropertyAccessExpression(parent) && parent.name === node) return;
    if (parent && ts.isPropertyAssignment(parent) && parent.name === node) return;
    used = true;
  });
  return used;
}
