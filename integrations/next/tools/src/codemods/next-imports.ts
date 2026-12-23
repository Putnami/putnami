// next-imports: the next/* components with a counterpart. `Link` of next/link
// becomes `Link` of @putnami/web, its props renamed, or, where the module
// passes the component or its props on, the project's link module, which takes
// the props of next/link; next/image an
// `<img>`; next/form a `<form>`; next/script `Script` of @putnami/web; the
// hooks of next/navigation, the project's navigation module over the router
// of @putnami/web. A module that calls history.pushState or replaceState
// itself imports the project's history module, which makes the router follow
// it. The imports the codemod cannot port, next/font and the
// other exports of next/navigation, are left with a note naming their
// reference.
import { imports, ts, walk } from '../core/ast';
import { Editor, ensureNamedImport, insertImportLine, quoteOf, semiOf } from '../core/edits';
import type { CodemodContext } from './context';

/** The exports of next/navigation the project's navigation module ports. */
const NAVIGATION = new Set(['useRouter', 'usePathname', 'useSearchParams', 'useParams']);

/** next/link props `Link` of @putnami/web has no use for. */
const LINK_ONLY_PROPS = ['passHref', 'shallow'];

/** next/link props with no counterpart. */
const LINK_LOST_PROPS = ['as', 'legacyBehavior', 'locale', 'onNavigate'];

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
    if (!/\.(test|spec)\.[^.]+$/.test(path)) followHistory(ctx, path);
    const text = ctx.read(path);
    if (!text.includes('next/')) continue;
    for (const n of transformNextImports(ctx, path)) ctx.note(`${path}: ${n}`);
  }
}

/** Imports the history module in a module that calls history.pushState or
 * replaceState. */
function followHistory(ctx: CodemodContext, path: string) {
  const text = ctx.read(path);
  if (!/\.(push|replace)State\b/.test(text)) return;
  const sf = ctx.parse(path);
  let calls = false;
  walk(sf, (node) => {
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      ['pushState', 'replaceState'].includes(node.expression.name.text) &&
      /^((window|globalThis|self)\.)?history$/.test(node.expression.expression.getText(sf))
    )
      calls = true;
  });
  const specifier = ctx.moduleImport('lib/history.ts');
  if (!calls || imports(sf).some((i) => i.specifier === specifier)) return;
  const editor = new Editor(text);
  const q = quoteOf(sf);
  insertImportLine(editor, sf, `import ${q}${specifier}${q}${semiOf(sf)}\n`);
  ctx.write(path, editor.apply());
  ctx.ensureTemplate('lib/history.ts', 'lib/history.ts');
  ctx.note(
    `${path}: calls history.pushState or replaceState, which the router now follows as a back or forward step: it runs the loaders again, scrolls to the top, and reaches the popstate listeners of the app. Where one of these shows, navigate with useNavigate() in place of the call: mapping.md#nextnavigation-nextlink-and-friends`,
  );
}

/** Whether every use of `Link` of next/link in a module is a JSX element
 * whose props `Link` of @putnami/web takes, renamed: false when the module
 * passes the component, its type or a spread of its props on, or gives it an
 * `href` that may be an object, since `to` drops the query of one. */
function rendersLink(sf: ts.SourceFile, local: string): boolean {
  let only = true;
  walk(sf, (node) => {
    if (!ts.isIdentifier(node) || node.text !== local) return;
    const parent = node.parent;
    if (ts.isImportClause(parent) || ts.isJsxClosingElement(parent)) return;
    if ((ts.isPropertyAccessExpression(parent) || ts.isJsxAttribute(parent)) && parent.name === node) return;
    if (ts.isPropertyAssignment(parent) && parent.name === node) return;
    if (!ts.isJsxOpeningElement(parent) && !ts.isJsxSelfClosingElement(parent)) {
      only = false;
      return;
    }
    for (const attr of parent.attributes.properties) {
      if (!ts.isJsxAttribute(attr)) {
        only = false;
        continue;
      }
      const value = attrValue(attr);
      if (attr.name.getText(sf) === 'href' && value && !isText(value)) only = false;
    }
  });
  return only;
}

/** Whether an expression is a string by its form alone. */
function isText(node: ts.Expression): boolean {
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node) || ts.isTemplateExpression(node))
    return true;
  if (ts.isParenthesizedExpression(node)) return isText(node.expression);
  if (ts.isConditionalExpression(node)) return isText(node.whenTrue) && isText(node.whenFalse);
  return (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind === ts.SyntaxKind.PlusToken &&
    (isText(node.left) || isText(node.right))
  );
}

/** The expression of a JSX attribute, undefined for one written alone. */
function attrValue(attr: ts.JsxAttribute): ts.Expression | undefined {
  const value = attr.initializer;
  return value && ts.isJsxExpression(value) ? value.expression : value;
}

/** Writes a prop of next/link as `Link` of @putnami/web takes it. */
function renameLinkProp(sf: ts.SourceFile, editor: Editor, attr: ts.JsxAttribute, name: string) {
  const value = attrValue(attr);
  const isFalse = value?.kind === ts.SyntaxKind.FalseKeyword;
  const literal =
    value === undefined ||
    isFalse ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    ts.isStringLiteral(value);
  if (name === 'href') editor.replaceNode(sf, attr.name, 'to');
  else if (name === 'prefetch' && (value?.kind === ts.SyntaxKind.NullKeyword || (value && ts.isStringLiteral(value))))
    editor.replace(attr.getFullStart(), attr.getEnd(), '');
  else if (name === 'prefetch')
    editor.replaceNode(
      sf,
      attr,
      literal
        ? `prefetch="${isFalse ? 'none' : 'intent'}"`
        : `prefetch={(${value.getText(sf)}) === false ? "none" : "intent"}`,
    );
  else if (name === 'scroll') {
    if (!literal) editor.replaceNode(sf, attr, `preventScrollReset={(${value.getText(sf)}) === false}`);
    else if (isFalse) editor.replaceNode(sf, attr, 'preventScrollReset');
    else editor.replace(attr.getFullStart(), attr.getEnd(), '');
  }
}

export function transformNextImports(ctx: CodemodContext, path: string): string[] {
  const notes: string[] = [];
  const text = ctx.read(path);
  const sf = ctx.parse(path);
  const editor = new Editor(text);
  const tags = new Map<string, string>(); // local component name → its replacement tag
  const webImports: { name: string; alias: string }[] = [];
  const links = new Set<string>(); // local names of next/link that become Link of @putnami/web
  let link: string | undefined; // the local name of next/link
  const strip = new Map<string, string[]>();
  const toModule = (literal: ts.StringLiteral, module: 'lib/link.tsx' | 'lib/navigation.ts') => {
    const quote = literal.getText(sf)[0];
    editor.replaceNode(sf, literal, `${quote}${ctx.moduleImport(module)}${quote}`);
    ctx.ensureTemplate(module, module);
  };
  for (const imp of imports(sf)) {
    if (!ts.isImportDeclaration(imp.node)) {
      if (imp.specifier === 'next/link' && ts.isExportDeclaration(imp.node)) toModule(imp.literal, 'lib/link.tsx');
      else if (imp.mock && imp.specifier === 'next/navigation') toModule(imp.literal, 'lib/navigation.ts');
      else if (imp.mock && imp.specifier.startsWith('next/'))
        notes.push(
          `mocks ${imp.specifier} at line ${imp.line}, which the migrated code no longer imports: mock what it imports: tooling.md#the-projects-own-tests`,
        );
      continue;
    }
    const local = imp.defaultName;
    switch (imp.specifier) {
      case 'next/link':
        link = local;
        if (imp.named.some((n) => n.name === 'useLinkStatus')) {
          notes.push(
            'imports useLinkStatus of next/link, whose import stays: port Link by hand and read useNavigation() of @putnami/web: mapping.md#nextnavigation-nextlink-and-friends',
          );
        } else if (local && imp.named.length === 0 && !imp.namespaceName && rendersLink(sf, local)) {
          webImports.push({ name: 'Link', alias: local });
          links.add(local);
          strip.set(local, LINK_ONLY_PROPS);
          editor.removeStatement(sf, imp.node);
        } else toModule(imp.literal, 'lib/link.tsx');
        break;
      case 'next/image':
        if (local) {
          tags.set(local, 'img');
          strip.set(local, IMAGE_ONLY_PROPS);
          editor.removeStatement(sf, imp.node);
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
      case 'next/navigation': {
        const left = imp.named.filter((n) => !NAVIGATION.has(n.name)).map((n) => n.name);
        if (imp.defaultName || imp.namespaceName || imp.named.length === 0 || left.length) {
          notes.push(
            `imports ${left.length ? left.join(', ') : 'next/navigation as a module'} of next/navigation: mapping.md#nextnavigation-nextlink-and-friends`,
          );
          break;
        }
        toModule(imp.literal, 'lib/navigation.ts');
        break;
      }
      case 'next/font/google':
      case 'next/font/local':
        notes.push(`imports ${imp.specifier}: services.md`);
        break;
      default:
        if (imp.specifier.startsWith('next/experimental/testing'))
          notes.push(
            `imports ${imp.specifier}: it tests next.config: test the Putnami app in its place, or drop it: tooling.md#the-projects-own-tests`,
          );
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
      if (name === link && LINK_LOST_PROPS.includes(attrName))
        notes.push(
          `the ${attrName} prop of next/link at line ${sf.getLineAndCharacterOfPosition(attr.getStart(sf)).line + 1} has no counterpart: mapping.md#nextnavigation-nextlink-and-friends`,
        );
      if (links.has(name)) renameLinkProp(sf, editor, attr, attrName);
      if (tag === 'img' && attrName === 'fill')
        notes.push(
          `a fill image at line ${sf.getLineAndCharacterOfPosition(attr.getStart(sf)).line + 1} became <img>: give it its own positioning`,
        );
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
