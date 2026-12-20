// route-handlers: a Next.js route handler is a function of a standard
// Request that returns a Response. Its body stays as it is, renamed
// handle<METHOD> and still exported, for the code that calls it, and the export becomes an endpoint that calls it with the
// request, which sends the returned Response as is, a stream included.
// NextResponse and NextRequest become their Fetch counterparts, a redirect to
// a path keeps a relative Location, and route segment config is dropped.
import { exportsOf, imports, ts, walk } from '../core/ast';
import { Editor, ensureNamedImport } from '../core/edits';
import { HTTP_METHODS, SEGMENT_CONFIG } from '../core/routes';
import type { CodemodContext } from './context';

export function routeHandlers(ctx: CodemodContext) {
  for (const path of ctx.sourceFiles()) {
    if (
      !(path.startsWith(`${ctx.apiDir()}/`) || path.startsWith(`${ctx.routesDir()}/`)) ||
      !/\/route\.(t|j)sx?$/.test(path)
    )
      continue;
    for (const n of transformRouteHandler(ctx, path)) ctx.note(`${path}: ${n}`);
  }
}

export function transformRouteHandler(ctx: CodemodContext, path: string): string[] {
  const notes: string[] = [];
  const text = ctx.read(path);
  const sf = ctx.parse(path);
  const editor = new Editor(text);
  const tail: string[] = [];
  let wrapped = 0;
  // the request types retypeRequest replaced, inside which the walk changes
  // nothing
  const retyped = new Set<ts.Node>();
  const retype = (params: ts.NodeArray<ts.ParameterDeclaration>) => {
    const type = retypeRequest(sf, editor, params, retyped);
    if (type) retyped.add(type);
  };
  // the specifiers of each local export list made endpoints, and the
  // functions they name that were renamed
  const lists = new Map<ts.ExportDeclaration, ts.ExportSpecifier[]>();
  const renamed = new Set<ts.Node>();

  for (const exp of exportsOf(sf)) {
    if (SEGMENT_CONFIG.includes(exp.name) && ts.isVariableDeclaration(exp.node)) {
      const stmt = exp.node.parent.parent as ts.VariableStatement;
      if (stmt.declarationList.declarations.length === 1) {
        editor.removeStatement(sf, stmt);
        notes.push(
          `dropped the route segment config \`${exp.name}\`: a long-running server has no function timeout, edge runtime or ISR`,
        );
      }
      continue;
    }
    if (!(HTTP_METHODS as readonly string[]).includes(exp.name)) continue;
    const handler = `handle${exp.name}`;
    const node = exp.node;
    if (ts.isFunctionDeclaration(node) && node.body && node.name) {
      // export async function GET(request, context) {...}: the handler stays
      // exported, for the code that calls it
      editor.replaceNode(sf, node.name, handler);
      retype(node.parameters);
      tail.push(endpointLine(sf, exp.name, handler, node.parameters));
      wrapped++;
    } else if (ts.isVariableDeclaration(node) && node.initializer && ts.isIdentifier(node.name)) {
      const init = node.initializer;
      if (!(ts.isArrowFunction(init) || ts.isFunctionExpression(init))) {
        notes.push(`${exp.name} is built by \`${init.getText(sf).slice(0, 40)}\`: make it an endpoint by hand`);
        continue;
      }
      // export const GET = async (request) => ...
      const stmt = node.parent.parent as ts.VariableStatement;
      const exportKeyword = stmt.modifiers?.find((m) => m.kind === ts.SyntaxKind.ExportKeyword);
      if (stmt.declarationList.declarations.length !== 1 || !exportKeyword) {
        notes.push(`${exp.name} shares its declaration: make it an endpoint by hand`);
        continue;
      }
      editor.replaceNode(sf, node.name, handler);
      retype(init.parameters);
      tail.push(endpointLine(sf, exp.name, handler, init.parameters));
      wrapped++;
    } else if (exp.kind === 'reexport') {
      notes.push(`${exp.name} is re-exported from another module: make it an endpoint there`);
    } else if (ts.isExportSpecifier(node)) {
      // const handler = async (request) => ...; export { handler as GET }
      const local = (node.propertyName ?? node.name).text;
      const fn = localFunction(sf, local);
      if (!fn) {
        notes.push(`${exp.name} exports ${local}, which is no function of this module: make it an endpoint by hand`);
        continue;
      }
      // a function named as a method, `export { GET }`, is renamed as the
      // others, since the endpoint takes its name
      let callee = local;
      if ((HTTP_METHODS as readonly string[]).includes(local)) {
        callee = `handle${local}`;
        if (!renamed.has(fn.name)) editor.replaceNode(sf, fn.name, callee);
        renamed.add(fn.name);
      }
      retype(fn.fn.parameters);
      tail.push(callee === handler ? `export { ${handler} };` : `export { ${callee} as ${handler} };`);
      tail.push(endpointLine(sf, exp.name, callee, fn.fn.parameters));
      const list = node.parent.parent;
      lists.set(list, [...(lists.get(list) ?? []), node]);
      wrapped++;
    }
  }
  // an export list loses the handlers made endpoints, and goes when none is left
  for (const [list, done] of lists) {
    const clause = list.exportClause as ts.NamedExports;
    const keep = clause.elements.filter((el) => !done.includes(el));
    if (keep.length === 0) editor.removeStatement(sf, list);
    else editor.replaceNode(sf, clause, `{ ${keep.map((el) => el.getText(sf)).join(', ')} }`);
  }
  // export const { GET, POST } = handlers
  for (const stmt of sf.statements) {
    if (!ts.isVariableStatement(stmt) || !stmt.modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword)) continue;
    for (const decl of stmt.declarationList.declarations) {
      if (ts.isIdentifier(decl.name)) continue;
      const from = decl.initializer ? ` from \`${decl.initializer.getText(sf).slice(0, 40)}\`` : '';
      for (const name of bindingNames(decl.name))
        if ((HTTP_METHODS as readonly string[]).includes(name))
          notes.push(`${name} is destructured${from}: make it an endpoint by hand`);
    }
  }

  const nextServer = imports(sf).find((i) => i.specifier === 'next/server');
  const localName = (name: string) => nextServer?.named.find((n) => n.name === name)?.alias;
  const nr = localName('NextResponse');
  const nq = localName('NextRequest');
  walk(sf, (node) => {
    if (
      nr &&
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      ts.isIdentifier(node.expression.expression) &&
      node.expression.expression.text === nr
    ) {
      const method = node.expression.name.text;
      if (method === 'json') editor.replaceNode(sf, node.expression.expression, 'Response');
      else if (method === 'redirect') {
        const target = node.arguments[0];
        const init = node.arguments[1];
        const status = init ? (ts.isNumericLiteral(init) ? init.text : `(${init.getText(sf)}).status ?? 307`) : '307';
        const relative = target && relativeLocation(sf, target);
        if (relative)
          editor.replaceNode(sf, node, `new Response(null, { headers: { location: ${relative} }, status: ${status} })`);
        else if (target) editor.replaceNode(sf, node, `Response.redirect(${target.getText(sf)}, ${status})`);
      } else if (method === 'next' || method === 'rewrite') {
        notes.push(`NextResponse.${method}() at line ${line(sf, node)} belongs to a middleware: middleware.md`);
      }
    }
    if (nr && ts.isNewExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === nr) {
      editor.replaceNode(sf, node.expression, 'Response');
    }
    if (
      nq &&
      ts.isTypeReferenceNode(node) &&
      ts.isIdentifier(node.typeName) &&
      node.typeName.text === nq &&
      ![...retyped].some((t) => node.pos >= t.pos && node.end <= t.end)
    ) {
      editor.replaceNode(sf, node, 'Request');
    }
    if (ts.isPropertyAccessExpression(node) && node.name.text === 'nextUrl' && ts.isIdentifier(node.expression)) {
      editor.replaceNode(sf, node, `new URL(${node.expression.text}.url)`);
    }
    if (
      ts.isBindingElement(node) &&
      ts.isObjectBindingPattern(node.parent) &&
      (node.propertyName ?? node.name).getText(sf) === 'nextUrl'
    ) {
      notes.push(`destructures nextUrl at line ${line(sf, node)}: read new URL(request.url) in its place`);
    }
    if (
      ts.isPropertyAccessExpression(node) &&
      node.name.text === 'cookies' &&
      ts.isIdentifier(node.expression) &&
      ts.isPropertyAccessExpression(node.parent)
    ) {
      notes.push(
        `${node.expression.text}.cookies at line ${line(sf, node)}: parse the cookie header or read the session`,
      );
    }
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.name.text === 'formData'
    ) {
      notes.push(`reads formData() at line ${line(sf, node)}: above 1 MiB, give the endpoint .maxBodySize(bytes)`);
    }
  });

  if (!editor.changed) return notes;
  let out = editor.apply();
  if (tail.length) out = `${out.replace(/\s*$/, '\n')}\n${tail.join('\n')}\n`;
  out = pruneNextServer(path, out);
  if (wrapped) {
    const sf2 = ts.createSourceFile(
      path,
      out,
      ts.ScriptTarget.Latest,
      true,
      path.endsWith('x') ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
    );
    const ed = new Editor(out);
    ensureNamedImport(ed, sf2, '@putnami/application', 'endpoint');
    out = ed.apply();
    notes.push(
      path.startsWith(`${ctx.routesDir()}/`)
        ? `${wrapped} handler(s) made endpoints; serve src/routes with api({ scanPath }) without prefix`
        : `${wrapped} handler(s) made endpoints; mount src/api with api({ prefix: '/api' }) when the routes lived under /api`,
    );
  }
  ctx.write(path, out);
  return notes;
}

/** The export that calls the handler with the request, and with the route
 * params when it takes a second argument: as a promise, as Next.js 15 passes
 * them, unless the handler types them as a plain object, as Next.js 14 did,
 * cast to the type the handler declares. */
function endpointLine(
  sf: ts.SourceFile,
  method: string,
  handler: string,
  params: ts.NodeArray<ts.ParameterDeclaration>,
): string {
  if (params.length === 0) return `export const ${method} = endpoint().handle(() => ${handler}());`;
  if (params.length === 1) return `export const ${method} = endpoint().handle((ctx) => ${handler}(ctx.req));`;
  const type = params[1]?.type;
  const plain = type !== undefined && plainParams(sf, type);
  let context = plain ? '{ params: ctx.params }' : '{ params: Promise.resolve(ctx.params) }';
  // Through unknown: a context typed by an interface, or by params the
  // router's string record does not match, is no subtype TypeScript accepts.
  if (type) context = `${context} as unknown as Parameters<typeof ${handler}>[1]`;
  return `export const ${method} = endpoint().handle((ctx) => ${handler}(ctx.req, ${context}));`;
}

/** Whether the type of a handler's second argument declares params that are
 * no promise: `{ params: { id: string } }`. */
function plainParams(sf: ts.SourceFile, type: ts.TypeNode): boolean {
  if (!ts.isTypeLiteralNode(type)) return false;
  const member = type.members.find((m) => m.name?.getText(sf) === 'params');
  if (!member || !ts.isPropertySignature(member) || !member.type) return false;
  return !(ts.isTypeReferenceNode(member.type) && member.type.typeName.getText(sf) === 'Promise');
}

/** Types the request parameter as a standard Request when NextRequest typed
 * it, and answers the type node it replaced. */
function retypeRequest(
  sf: ts.SourceFile,
  editor: Editor,
  params: ts.NodeArray<ts.ParameterDeclaration>,
  retyped: Set<ts.Node>,
): ts.TypeNode | undefined {
  const type = params[0]?.type;
  if (!type || retyped.has(type) || !/NextRequest/.test(type.getText(sf))) return undefined;
  editor.replaceNode(sf, type, 'Request');
  return type;
}

/** The function a module-level name declares, a function declaration or a
 * variable whose initializer is a function, with the identifier that names
 * it. */
function localFunction(
  sf: ts.SourceFile,
  name: string,
): { fn: ts.SignatureDeclaration; name: ts.Identifier } | undefined {
  for (const stmt of sf.statements) {
    if (ts.isFunctionDeclaration(stmt) && stmt.name?.text === name && stmt.body) return { fn: stmt, name: stmt.name };
    if (!ts.isVariableStatement(stmt)) continue;
    for (const d of stmt.declarationList.declarations) {
      const init = d.initializer;
      if (
        ts.isIdentifier(d.name) &&
        d.name.text === name &&
        init &&
        (ts.isArrowFunction(init) || ts.isFunctionExpression(init))
      )
        return { fn: init, name: d.name };
    }
  }
  return undefined;
}

/** The names a destructuring binds. */
function bindingNames(pattern: ts.BindingName): string[] {
  if (ts.isIdentifier(pattern)) return [pattern.text];
  return pattern.elements.flatMap((el) => (ts.isBindingElement(el) ? bindingNames(el.name) : []));
}

function line(sf: ts.SourceFile, node: ts.Node): number {
  return sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1;
}

/** `new URL("/x", request.url)`, or a template of it, as the path expression;
 * else null. */
function relativeLocation(sf: ts.SourceFile, node: ts.Expression): string | null {
  if (
    ts.isNewExpression(node) &&
    ts.isIdentifier(node.expression) &&
    node.expression.text === 'URL' &&
    node.arguments?.length === 2
  ) {
    const first = node.arguments[0] as ts.Expression;
    const second = node.arguments[1] as ts.Expression;
    const isRequestUrl = /\.url$|\.nextUrl$/.test(second.getText(sf));
    const isPath =
      (ts.isStringLiteral(first) && first.text.startsWith('/')) ||
      ts.isTemplateExpression(first) ||
      ts.isNoSubstitutionTemplateLiteral(first);
    if (isRequestUrl && isPath) return first.getText(sf);
  }
  return null;
}

/** Drops the next/server names the code no longer uses, and the import when
 * none is left. */
function pruneNextServer(path: string, text: string): string {
  const sf = ts.createSourceFile(
    path,
    text,
    ts.ScriptTarget.Latest,
    true,
    path.endsWith('x') ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
  );
  const nextServer = imports(sf).find((i) => i.specifier === 'next/server' && ts.isImportDeclaration(i.node));
  if (!nextServer) return text;
  const used = (name: string) => {
    let found = false;
    walk(sf, (n) => {
      if (
        !found &&
        ts.isIdentifier(n) &&
        n.text === name &&
        !(ts.isImportSpecifier(n.parent) || ts.isImportClause(n.parent))
      )
        found = true;
    });
    return found;
  };
  const keep = nextServer.named.filter((n) => used(n.alias));
  const editor = new Editor(text);
  if (keep.length === 0) editor.removeStatement(sf, nextServer.node);
  else if (keep.length !== nextServer.named.length) {
    const bindings = (nextServer.node as ts.ImportDeclaration).importClause?.namedBindings as ts.NamedImports;
    editor.replaceNode(
      sf,
      bindings,
      `{ ${keep.map((n) => `${n.typeOnly ? 'type ' : ''}${n.name === n.alias ? n.name : `${n.name} as ${n.alias}`}`).join(', ')} }`,
    );
  }
  return editor.changed ? editor.apply() : text;
}
