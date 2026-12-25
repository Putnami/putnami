// pages: the default export of `page.tsx`, `error.tsx`, `not-found.tsx` and
// `layout.tsx` becomes the matching builder of @putnami/web. A page that is
// async only to await its `params` / `searchParams` props reads them with
// `useParams()` / `useSearchParams()` instead. A layout that reads only its
// `children` renders `<Outlet />` in their place. A page that needs server
// data (other awaits) is left alone and reported: it needs a loader
// (pages.md). The route segment config of a page or layout is dropped, and a
// `metadata` export that holds only a title becomes the title the page
// renders, composed with the title templates of its layouts, as Next.js
// composed it.
import { existsSync, readFileSync } from 'node:fs';
import { join, posix } from 'node:path';
import { exportsOf, hasModifier, imports, parse, ts, walk } from '../core/ast';
import { Editor, ensureNamedImport, pruneUnusedImports, quoteOf } from '../core/edits';
import { SEGMENT_CONFIG } from '../core/routes';
import type { CodemodContext } from './context';

const BUILDERS: Record<string, string> = { page: 'page', error: 'error', 'not-found': 'notFound', layout: 'layout' };

export function pages(ctx: CodemodContext) {
  const appDir = ctx.appDir();
  let done = 0;
  for (const path of ctx.sourceFiles()) {
    if (!path.startsWith(`${appDir}/`)) continue;
    const base = path.slice(path.lastIndexOf('/') + 1).replace(/\.(t|j)sx?$/, '');
    const builder = BUILDERS[base];
    if (base === 'loading') {
      ctx.note(
        `${path}: the router reads no loading.tsx: show it from the layout while useNavigation().state is 'loading', or as a <Suspense> fallback: pages.md#loading-files`,
      );
      continue;
    }
    if (!builder) continue;
    if (builder === 'page' || builder === 'layout') dropSegmentConfig(ctx, path);
    const title = titleOf(ctx, path, builder === 'layout');
    const read = typeof title === 'object' ? title : null;
    const result = transformDefaultExport(ctx, path, builder, read?.title);
    if (result === 'done') {
      done++;
      if (read) dropMetadata(ctx, path);
      else if (typeof title === 'string') ctx.note(`${path}: ${title}`);
    } else if (result !== 'already') {
      ctx.note(`${path}: ${result}`);
      if (read?.title !== undefined)
        ctx.note(
          `${path}: exports metadata, whose title reads ${JSON.stringify(read.title)} in the templates of its layouts: render it with <Title> of @putnami/web: pages.md#pages`,
        );
    }
  }
  if (done) ctx.did(`${done} page and layout file(s) wrapped in the builders of @putnami/web`);
}

/** Removes the route segment config of a page or layout: a long-running
 * server renders each request. */
function dropSegmentConfig(ctx: CodemodContext, path: string) {
  const sf = ctx.parse(path);
  const editor = new Editor(ctx.read(path));
  const dropped: string[] = [];
  for (const exp of exportsOf(sf)) {
    if (!SEGMENT_CONFIG.includes(exp.name) || !ts.isVariableDeclaration(exp.node)) continue;
    const stmt = exp.node.parent.parent as ts.VariableStatement;
    if (stmt.declarationList.declarations.length !== 1) continue;
    editor.removeStatement(sf, stmt);
    dropped.push(exp.name);
  }
  if (!editor.changed) return;
  ctx.write(path, editor.apply());
  ctx.did(
    `${path}: dropped the route segment config ${dropped.map((d) => `\`${d}\``).join(', ')}: a Putnami page renders each request`,
  );
}

type TitleMetadata = { title?: string; template?: string; default?: string; absolute?: string };

/** The `export const metadata` statement of a module and its title, when the
 * metadata holds only a title of string literals. */
function titleMetadata(sf: ts.SourceFile): { stmt: ts.VariableStatement; title: TitleMetadata } | null {
  for (const stmt of sf.statements) {
    if (!ts.isVariableStatement(stmt) || !hasModifier(stmt, ts.SyntaxKind.ExportKeyword)) continue;
    const decls = stmt.declarationList.declarations;
    const decl = decls[0];
    if (decls.length !== 1 || !decl || !ts.isIdentifier(decl.name) || decl.name.text !== 'metadata') continue;
    let init = decl.initializer;
    while (init && (ts.isAsExpression(init) || ts.isSatisfiesExpression(init) || ts.isParenthesizedExpression(init)))
      init = init.expression;
    if (!init || !ts.isObjectLiteralExpression(init) || init.properties.length !== 1) return null;
    const prop = init.properties[0];
    if (!prop || !ts.isPropertyAssignment(prop) || prop.name.getText(sf) !== 'title') return null;
    const value = prop.initializer;
    if (ts.isStringLiteral(value) || ts.isNoSubstitutionTemplateLiteral(value))
      return { stmt, title: { title: value.text } };
    if (!ts.isObjectLiteralExpression(value)) return null;
    const title: TitleMetadata = {};
    for (const p of value.properties) {
      const key = p.name?.getText(sf);
      if (
        !ts.isPropertyAssignment(p) ||
        !(key === 'template' || key === 'default' || key === 'absolute') ||
        !(ts.isStringLiteral(p.initializer) || ts.isNoSubstitutionTemplateLiteral(p.initializer))
      )
        return null;
      title[key] = p.initializer.text;
    }
    return { stmt, title };
  }
  return null;
}

/** The title a page or layout renders, from its title-only metadata, as
 * Next.js resolves it: a title, or a layout's default, in the template the
 * layouts above it leave; an absolute title as it is. Null when the module
 * exports no metadata; the guided step, which says why, when its metadata
 * holds more than a title or a layout above it gives its title in a way this
 * cannot read; `title` is undefined for a layout that holds only a template,
 * which its pages compose. */
function titleOf(ctx: CodemodContext, path: string, layout: boolean): { title?: string } | string | null {
  const sf = ctx.parse(path);
  const own = titleMetadata(sf);
  const source = ctx.sources.get(path);
  if (!own && exportsOf(sf).some((e) => e.name === 'metadata'))
    return 'exports metadata, which holds more than a title of string literals: render <Title> and <Meta> of @putnami/web: pages.md#layouts';
  if (!own || !source || !ctx.nextAppDir) return null;
  const { title } = own;
  if (title.absolute !== undefined) return { title: title.absolute };
  const text = layout ? (title.default ?? title.title) : title.title;
  if (text === undefined) return layout ? {} : null;
  // Next.js composes a title with the template of the layouts of the
  // segments above its own: the layout beside a page or layout is not one
  const template = templateAbove(ctx.root, ctx.nextAppDir, posix.dirname(posix.dirname(source)));
  if (typeof template === 'object' && template !== null)
    return `exports metadata, whose title takes the template of ${template.unknown}, which migrate cannot read: render <Title> of @putnami/web, the title in that template: pages.md#layouts`;
  return { title: template ? template.replaceAll('%s', text) : text };
}

/** How a layout gives its title: none, a template (null for a title without
 * one, which ends the template above it), or in a way this cannot read. */
type LayoutTitle = 'none' | 'unknown' | { template: string | null };

/** The title of a layout, from its `metadata`, or from the object literals
 * its `generateMetadata` returns when they all give the same one. */
function layoutTitle(sf: ts.SourceFile): LayoutTitle {
  const generate = exportsOf(sf).find((e) => e.name === 'generateMetadata');
  if (generate) {
    const fn = ts.isVariableDeclaration(generate.node) ? generate.node.initializer : generate.node;
    if (!fn || !(ts.isFunctionDeclaration(fn) || ts.isArrowFunction(fn) || ts.isFunctionExpression(fn)))
      return 'unknown';
    const titles = returnedBy(fn).map(objectTitle);
    const first = titles[0];
    if (first === undefined) return 'unknown';
    return titles.every((t) => JSON.stringify(t) === JSON.stringify(first)) ? first : 'unknown';
  }
  for (const stmt of sf.statements) {
    if (!ts.isVariableStatement(stmt) || !hasModifier(stmt, ts.SyntaxKind.ExportKeyword)) continue;
    const decl = stmt.declarationList.declarations.find((d) => ts.isIdentifier(d.name) && d.name.text === 'metadata');
    if (decl) return objectTitle(decl.initializer);
  }
  return 'none';
}

/** The expressions a function returns, those of the functions inside it left
 * out; an undefined one is a bare `return`. */
function returnedBy(
  fn: ts.FunctionDeclaration | ts.ArrowFunction | ts.FunctionExpression,
): (ts.Expression | undefined)[] {
  if (!fn.body) return [];
  if (!ts.isBlock(fn.body)) return [fn.body];
  const out: (ts.Expression | undefined)[] = [];
  const visit = (node: ts.Node) => {
    if (ts.isReturnStatement(node)) out.push(node.expression);
    else if (!ts.isFunctionLike(node)) ts.forEachChild(node, visit);
  };
  ts.forEachChild(fn.body, visit);
  return out;
}

/** The title a metadata object gives. */
function objectTitle(metadata: ts.Expression | undefined): LayoutTitle {
  let object = metadata;
  while (
    object &&
    (ts.isAsExpression(object) || ts.isSatisfiesExpression(object) || ts.isParenthesizedExpression(object))
  )
    object = object.expression;
  if (!object || !ts.isObjectLiteralExpression(object)) return 'unknown';
  const nameOf = (p: ts.ObjectLiteralElementLike) =>
    p.name && (ts.isIdentifier(p.name) || ts.isStringLiteral(p.name)) ? p.name.text : undefined;
  const at = object.properties.findIndex((p) => nameOf(p) === 'title');
  // a spread after the title may replace it
  if (object.properties.slice(at + 1).some((p) => ts.isSpreadAssignment(p))) return 'unknown';
  const prop = object.properties[at];
  if (!prop) return 'none';
  if (!ts.isPropertyAssignment(prop)) return 'unknown';
  const value = prop.initializer;
  if (ts.isStringLiteral(value) || ts.isNoSubstitutionTemplateLiteral(value)) return { template: null };
  if (!ts.isObjectLiteralExpression(value) || value.properties.some((p) => ts.isSpreadAssignment(p))) return 'unknown';
  const template = value.properties.find((p) => nameOf(p) === 'template');
  if (!template) return { template: null };
  if (
    !ts.isPropertyAssignment(template) ||
    !(ts.isStringLiteral(template.initializer) || ts.isNoSubstitutionTemplateLiteral(template.initializer))
  )
    return 'unknown';
  return { template: template.initializer.text };
}

/** The title template the layouts of the Next.js app leave at `dir`: that of
 * the nearest layout, from `dir` up to the app directory, that gives a title,
 * since it replaces those above it; null when none does. `unknown` names that
 * layout when its title cannot be read. */
function templateAbove(root: string, appDir: string, dir: string): string | null | { unknown: string } {
  if (dir !== appDir && !dir.startsWith(`${appDir}/`)) return null;
  for (let d = dir; ; d = posix.dirname(d)) {
    for (const ext of ['tsx', 'jsx', 'ts', 'js']) {
      const file = posix.join(d, `layout.${ext}`);
      if (!existsSync(join(root, file))) continue;
      const found = layoutTitle(parse(file, readFileSync(join(root, file), 'utf8')));
      if (found === 'unknown') return { unknown: file };
      if (found !== 'none') return found.template;
      break;
    }
    if (d === appDir) return null;
  }
}

/** Removes the title-only metadata export and the Metadata type it named. */
function dropMetadata(ctx: CodemodContext, path: string) {
  const sf = ctx.parse(path);
  const found = titleMetadata(sf);
  if (!found) return;
  const editor = new Editor(ctx.read(path));
  editor.removeStatement(sf, found.stmt);
  ctx.write(path, pruneUnusedImports(editor.apply(), path, ['next'], parse));
}

export function transformDefaultExport(ctx: CodemodContext, path: string, builder: string, title?: string): string {
  const text = ctx.read(path);
  const sf = ctx.parse(path);
  if (imports(sf).some((i) => i.specifier === '@putnami/web' && i.named.some((n) => n.name === builder)))
    return 'already';
  const editor = new Editor(text);
  const hooks: string[] = [];
  const q = quoteOf(sf);
  const literal = title === undefined ? '' : `${q}${title.replace(/\\/g, '\\\\').replaceAll(q, `\\${q}`)}${q}`;
  const open = `export default ${builder}().render(${title === undefined ? '' : `withTitle(${literal}, `}`;
  const close = title === undefined ? ')' : '))';
  // the edits that free a function of the props a builder does not pass,
  // else the problem that keeps it as it is
  const prepare = (fn: ts.FunctionLikeDeclaration): string | null => {
    if (builder === 'layout') {
      const document = rendersDocument(fn);
      if (document) return document;
      const outlets = childrenOnly(sf, fn);
      if (outlets) {
        editor.replace(fn.parameters.pos, fn.parameters.end, '');
        for (const node of outlets) editor.replaceNode(sf, node, '<Outlet />');
        if (outlets.length) hooks.push('Outlet');
        return null;
      }
    }
    const props = builder === 'page' && ts.isFunctionDeclaration(fn) ? propsOnlyAwaited(sf, fn) : null;
    if (props) {
      // `async function Page({ params }: { params: Promise<P> })` → `function Page()`
      editor.replace(fn.parameters.pos, fn.parameters.end, '');
      for (const a of props.awaits) {
        editor.replaceNode(sf, a.node, a.replacement);
        if (!hooks.includes(a.hook)) hooks.push(a.hook);
      }
      return null;
    }
    return check(fn, builder);
  };
  for (const stmt of sf.statements) {
    if (ts.isFunctionDeclaration(stmt) && hasModifier(stmt, ts.SyntaxKind.DefaultKeyword) && stmt.body) {
      const exportStart = stmt.getStart(sf);
      const fnKeyword = stmt.getChildren(sf).find((c) => c.kind === ts.SyntaxKind.FunctionKeyword) as ts.Node;
      const problem = prepare(stmt);
      if (problem) return problem;
      // `export default function X` → `export default page().render(function X`
      editor.replace(exportStart, fnKeyword.getStart(sf), open);
      editor.insert(stmt.getEnd(), `${close};`);
    } else if (ts.isExportAssignment(stmt) && !stmt.isExportEquals) {
      const e = stmt.expression;
      if (ts.isCallExpression(e) && ts.isPropertyAccessExpression(e.expression) && e.expression.name.text === 'render')
        return 'already';
      if (ts.isIdentifier(e)) {
        const fn = findLocalFunction(sf, e.text);
        if (fn) {
          const problem = check(fn, builder);
          if (problem) return problem;
        }
      } else if (ts.isArrowFunction(e) || ts.isFunctionExpression(e)) {
        const problem = prepare(e);
        if (problem) return problem;
      } else {
        return 'default export is not a function: wrap it by hand';
      }
      editor.replace(stmt.getStart(sf), e.getStart(sf), open);
      editor.insert(e.getEnd(), close);
    }
  }
  if (!editor.changed) return 'no default export function found';
  let out = editor.apply();
  const named: [string, string][] = [
    ...[builder, ...hooks].map((name): [string, string] => ['@putnami/web', name]),
    ...(title === undefined ? [] : [[ctx.moduleImport('lib/page-title.tsx'), 'withTitle'] as [string, string]]),
  ];
  for (const [specifier, name] of named) {
    const sf2 = ts.createSourceFile(path, out, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
    const editor2 = new Editor(out);
    ensureNamedImport(editor2, sf2, specifier, name);
    out = editor2.apply();
  }
  if (title !== undefined) ctx.ensureTemplate('lib/page-title.tsx', 'lib/page-title.tsx');
  ctx.write(path, out);
  return 'done';
}

/** Why a layout stays as it is when it renders the document itself. */
function rendersDocument(fn: ts.FunctionLikeDeclaration): string | null {
  let html = false;
  walk(fn, (node) => {
    if ((ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) && node.tagName.getText() === 'html')
      html = true;
  });
  return html
    ? 'renders <html> and <body>: a Putnami layout renders what goes inside them, <Lang> and <Title> for their attributes: merge it into the root layout of the project (pages.md#layouts)'
    : null;
}

/** When a layout reads only its `children` prop, and renders it only as a
 * JSX child, the `{children}` expressions to replace with `<Outlet />`; else
 * null. */
function childrenOnly(sf: ts.SourceFile, fn: ts.FunctionLikeDeclaration): ts.JsxExpression[] | null {
  if (!fn.body || hasModifier(fn, ts.SyntaxKind.AsyncKeyword) || fn.parameters.length > 1) return null;
  const param = fn.parameters[0];
  if (!param) return [];
  if (!ts.isObjectBindingPattern(param.name) || param.name.elements.length !== 1) return null;
  const el = param.name.elements[0] as ts.BindingElement;
  if ((el.propertyName ?? el.name).getText(sf) !== 'children' || !ts.isIdentifier(el.name)) return null;
  const local = el.name.text;
  const outlets: ts.JsxExpression[] = [];
  let other = false;
  walk(fn.body, (node) => {
    if (!ts.isIdentifier(node) || node.text !== local) return;
    const parent = node.parent;
    if (ts.isJsxExpression(parent) && ts.isJsxElement(parent.parent)) outlets.push(parent);
    else if (!(ts.isPropertyAccessExpression(parent) && parent.name === node)) other = true;
  });
  return other ? null : outlets;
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
    if (builder === 'layout')
      return 'async server component: move its server reads to layout.loader.ts and read them with useLoaderData() (pages.md#layouts), then wrap it';
    return 'async server component: move its data reads to a loader.ts and read them with useLoaderData() (pages.md), then wrap it';
  }
  if (fn.parameters.length > 0) {
    if (builder === 'error') return 'reads its props (error, reset): use useRouteError() (pages.md), then wrap it';
    if (builder === 'layout')
      return 'reads props other than children: read params with useParams() (pages.md#layouts), then wrap it';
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
