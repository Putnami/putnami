// pages: the default export of `page.tsx`, `error.tsx` and `not-found.tsx`
// becomes the matching builder of @putnami/web. A page that is async only to
// await its `params` / `searchParams` props reads them with `useParams()` /
// `useSearchParams()` instead. A page that needs server data (other awaits)
// is left alone and reported: it needs a loader (pages.md).
import { hasModifier, imports, ts, walk } from '../core/ast';
import { Editor, ensureNamedImport } from '../core/edits';
import type { CodemodContext } from './context';

const BUILDERS: Record<string, string> = { page: 'page', error: 'error', 'not-found': 'notFound' };

export function pages(ctx: CodemodContext) {
  const appDir = ctx.appDir();
  let done = 0;
  for (const path of ctx.sourceFiles()) {
    if (!path.startsWith(`${appDir}/`)) continue;
    const base = path.slice(path.lastIndexOf('/') + 1).replace(/\.(t|j)sx?$/, '');
    const builder = BUILDERS[base];
    if (!builder) continue;
    const result = transformDefaultExport(ctx, path, builder);
    if (result === 'done') done++;
    else if (result !== 'already') ctx.note(`${path}: ${result}`);
  }
  if (done) ctx.note(`${done} page file(s) wrapped in the page builders of @putnami/web`);
}

export function transformDefaultExport(ctx: CodemodContext, path: string, builder: string): string {
  const text = ctx.read(path);
  const sf = ctx.parse(path);
  if (imports(sf).some((i) => i.specifier === '@putnami/web' && i.named.some((n) => n.name === builder)))
    return 'already';
  const editor = new Editor(text);
  let fn: ts.FunctionLikeDeclaration | undefined;
  const hooks: string[] = [];
  for (const stmt of sf.statements) {
    if (ts.isFunctionDeclaration(stmt) && hasModifier(stmt, ts.SyntaxKind.DefaultKeyword) && stmt.body) {
      fn = stmt;
      const exportStart = stmt.getStart(sf);
      const fnKeyword = stmt.getChildren(sf).find((c) => c.kind === ts.SyntaxKind.FunctionKeyword) as ts.Node;
      const props = builder === 'page' ? propsOnlyAwaited(sf, stmt) : null;
      if (props) {
        // `async function Page({ params }: { params: Promise<P> })` → `function Page()`
        const open = stmt.parameters.pos;
        const close = stmt.parameters.end;
        editor.replace(open, close, '');
        for (const a of props.awaits) {
          editor.replaceNode(sf, a.node, a.replacement);
          if (!hooks.includes(a.hook)) hooks.push(a.hook);
        }
      } else {
        const problem = check(stmt, builder);
        if (problem) return problem;
      }
      // `export default function X` → `export default page().render(function X`
      editor.replace(exportStart, fnKeyword.getStart(sf), `export default ${builder}().render(`);
      editor.insert(stmt.getEnd(), ');');
    } else if (ts.isExportAssignment(stmt) && !stmt.isExportEquals) {
      const e = stmt.expression;
      if (ts.isCallExpression(e) && ts.isPropertyAccessExpression(e.expression) && e.expression.name.text === 'render')
        return 'already';
      if (ts.isIdentifier(e)) {
        fn = findLocalFunction(sf, e.text);
        if (fn) {
          const problem = check(fn, builder);
          if (problem) return problem;
        }
      } else if (ts.isArrowFunction(e) || ts.isFunctionExpression(e)) {
        fn = e;
        const problem = check(e, builder);
        if (problem) return problem;
      } else {
        return 'default export is not a function: wrap it by hand';
      }
      editor.replaceNode(sf, e, `${builder}().render(${e.getText(sf)})`);
    }
  }
  if (!editor.changed) return 'no default export function found';
  let out = editor.apply();
  for (const name of [builder, ...hooks]) {
    const sf2 = ts.createSourceFile(path, out, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
    const editor2 = new Editor(out);
    if (name === builder) ensureNamedImport(editor2, sf2, '@putnami/web', builder);
    else ensureNamedImport(editor2, sf2, '@putnami/web', name);
    out = editor2.apply();
  }
  ctx.write(path, out);
  return 'done';
}

type PropAwait = { node: ts.AwaitExpression; replacement: string; hook: string };

/**
 * When a page's only awaits are `await params` / `await searchParams` of its
 * destructured props, the replacements that read them with hooks; else null.
 */
export function propsOnlyAwaited(sf: ts.SourceFile, fn: ts.FunctionDeclaration): { awaits: PropAwait[] } | null {
  if (!fn.body || fn.parameters.length > 1) return null;
  const param = fn.parameters[0];
  const locals = new Map<string, { prop: string; type?: string }>();
  if (param) {
    if (!ts.isObjectBindingPattern(param.name)) return null;
    const typeLiteral = param.type && ts.isTypeLiteralNode(param.type) ? param.type : undefined;
    for (const el of param.name.elements) {
      const prop = (el.propertyName ?? el.name).getText(sf);
      if (!ts.isIdentifier(el.name) || !['params', 'searchParams'].includes(prop)) return null;
      const member = typeLiteral?.members.find((m) => m.name?.getText(sf) === prop);
      const t =
        member &&
        ts.isPropertySignature(member) &&
        member.type &&
        ts.isTypeReferenceNode(member.type) &&
        member.type.typeName.getText(sf) === 'Promise'
          ? member.type.typeArguments?.[0]?.getText(sf)
          : undefined;
      locals.set(el.name.text, { prop, type: t });
    }
  }
  const awaits: PropAwait[] = [];
  let other = false;
  let bareUse = false;
  walk(fn.body, (node) => {
    if (ts.isAwaitExpression(node)) {
      const local = ts.isIdentifier(node.expression) ? locals.get(node.expression.text) : undefined;
      if (!local) {
        other = true;
        return;
      }
      if (local.prop === 'params')
        awaits.push({ node, replacement: `useParams${local.type ? `<${local.type}>` : ''}()`, hook: 'useParams' });
      else
        awaits.push({
          node,
          // the declared type, which Object.fromEntries widens to an index signature
          replacement: local.type
            ? `(Object.fromEntries(useSearchParams()[0]) as ${local.type})`
            : 'Object.fromEntries(useSearchParams()[0])',
          hook: 'useSearchParams',
        });
    } else if (ts.isIdentifier(node) && locals.has(node.text) && !(node.parent && ts.isAwaitExpression(node.parent))) {
      bareUse = true;
    }
  });
  if (other || bareUse) return null;
  if (!hasModifier(fn, ts.SyntaxKind.AsyncKeyword) && locals.size === 0) return null;
  return { awaits };
}

function check(fn: ts.FunctionLikeDeclaration, builder: string): string | null {
  if (hasModifier(fn, ts.SyntaxKind.AsyncKeyword)) {
    return 'async server component: move its data reads to a loader.ts and read them with useLoaderData() (pages.md), then wrap it';
  }
  if (fn.parameters.length > 0) {
    if (builder === 'error') return 'reads its props (error, reset): use useRouteError() (pages.md), then wrap it';
    return 'reads its props (params, searchParams): use useParams() / useSearchParams() or a loader (pages.md), then wrap it';
  }
  return null;
}

function findLocalFunction(sf: ts.SourceFile, name: string): ts.FunctionLikeDeclaration | undefined {
  for (const s of sf.statements) {
    if (ts.isFunctionDeclaration(s) && s.name?.text === name) return s;
    if (ts.isVariableStatement(s)) {
      for (const d of s.declarationList.declarations) {
        if (
          ts.isIdentifier(d.name) &&
          d.name.text === name &&
          d.initializer &&
          (ts.isArrowFunction(d.initializer) || ts.isFunctionExpression(d.initializer))
        )
          return d.initializer;
      }
    }
  }
  return undefined;
}
