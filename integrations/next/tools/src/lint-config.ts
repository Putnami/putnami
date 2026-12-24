// The Biome config of the app in the project: its paths, written from the root
// of the app, name the same files there.
import { existsSync } from 'node:fs';
import { join, posix } from 'node:path';
import type { CodemodContext } from './codemods/context';
import { ts } from './core/ast';
import { Editor } from './core/edits';
import { addMember, member } from './core/json';

/** The folders of a Putnami project that a build writes. */
const GENERATED = ['.gen', 'infra', 'schema'];

/** Rewrites the globs of the app's Biome config for the project, leaves out
 * the folders the project's build writes, and drops a preset for Next.js. */
export function carryLintConfig(root: string, app: string, ctx: CodemodContext, file: string) {
  const text = ctx.read(file);
  const json = ts.parseJsonText(file, text);
  const object = json.statements[0]?.expression;
  if (!object || !ts.isObjectLiteralExpression(object)) return;
  const editor = new Editor(text);
  const quoted = JSON.stringify;
  const inProject = (path: string) =>
    ctx.exists(posix.join(ctx.project, path)) ||
    [...ctx.sources.keys()].some((to) => to.startsWith(`${ctx.project}/${path}/`));
  // `components/ui` of an app that keeps its code at its root is
  // `src/components/ui` of the project
  const placed = (glob: string): string => {
    const [, sign = '', path = ''] = /^(!*(?:\.\/)?)(.*)$/.exec(glob) ?? [];
    const fixed = path.split(/\/?[^/]*[*?{[]/)[0] as string;
    if (!fixed || !existsSync(join(root, app, fixed)) || inProject(fixed) || !inProject(`src/${fixed}`)) return glob;
    return `${sign}src/${path}`;
  };
  const visit = (node: ts.Node) => {
    if (
      ts.isPropertyAssignment(node) &&
      ['"includes"', '"include"', '"ignore"'].includes(node.name.getText(json)) &&
      ts.isArrayLiteralExpression(node.initializer)
    ) {
      for (const item of node.initializer.elements)
        if (ts.isStringLiteral(item) && placed(item.text) !== item.text)
          editor.replaceNode(json, item, quoted(placed(item.text)));
      return;
    }
    ts.forEachChild(node, visit);
  };
  visit(object);
  const files = member(object, 'files');
  const includes = member(files, 'includes');
  const left = GENERATED.map((folder) => quoted(`!${folder}`)).join(', ');
  if (includes) addMember(editor, json, includes, left);
  else if (files) addMember(editor, json, files, `"includes": ["**", ${left}]`);
  else addMember(editor, json, object, `"files": { "includes": ["**", ${left}] }`);
  const dropped = dropPreset(editor, json, member(object, 'extends'));
  ctx.write(file, editor.apply());
  ctx.did(`${file}: its paths name the project's files, and leave out ${GENERATED.join(', ')}`);
  for (const preset of dropped) ctx.did(`${file}: dropped ${preset}, whose rules are those of Next.js`);
}

/** Removes the presets for Next.js, such as `ultracite/biome/next`, from the
 * list a config extends, and names them. */
function dropPreset(editor: Editor, json: ts.JsonSourceFile, list: ts.Expression | undefined): string[] {
  if (!list || !ts.isArrayLiteralExpression(list)) return [];
  const dropped: string[] = [];
  list.elements.forEach((item, i) => {
    if (!ts.isStringLiteral(item) || !/(^|\/)next(\.jsonc?)?$/.test(item.text)) return;
    dropped.push(item.text);
    // with the comma that follows it, else the one before
    const next = list.elements[i + 1];
    const from = next ? item.getStart(json) : (list.elements[i - 1]?.getEnd() ?? item.getStart(json));
    editor.replace(from, next ? next.getStart(json) : item.getEnd(), '');
  });
  return dropped;
}
