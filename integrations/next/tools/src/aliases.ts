// The import aliases of the app in the project's tsconfig.json: migrated code
// keeps them, each naming the same directory under the project's src/.
import { join, posix } from 'node:path';
import type { CodemodContext } from './codemods/context';
import { imports, parse, ts } from './core/ast';
import { Editor } from './core/edits';
import { isSource } from './core/files';

/** Maps in the project's tsconfig.json each alias the written code imports
 * through and the project does not map yet, keeping the rest of the file, or
 * answers the step left when it cannot. */
export function mapAliases(ctx: CodemodContext): string | null {
  const used = new Set<string>();
  for (const [path, text] of ctx.pending) {
    if (text === null || !isSource(path)) continue;
    for (const imp of imports(parse(path, text)))
      for (const prefix of ctx.aliases.keys()) if (imp.specifier.startsWith(prefix)) used.add(prefix);
  }
  const file = posix.join(ctx.project, 'tsconfig.json');
  const wanted = [...ctx.aliases].filter(([prefix]) => used.has(prefix));
  if (wanted.length === 0) return null;
  const entry = ([prefix, dir]: [string, string]) =>
    `${JSON.stringify(`${prefix}*`)}: [${JSON.stringify(`./${posix.relative(ctx.project, dir)}/*`)}]`;
  const byHand = (missing: [string, string][]) =>
    `${file}: map ${missing.map(entry).join(', ')} under compilerOptions.paths: tooling.md#typescript`;
  if (!ctx.exists(file)) return byHand(wanted);
  const text = ctx.read(file);
  const path = join(ctx.root, file);
  const effective = ts.parseJsonConfigFileContent(
    ts.parseConfigFileTextToJson(path, text).config ?? {},
    ts.sys,
    posix.dirname(path),
  ).options.paths;
  const missing = wanted.filter(([prefix]) => !effective?.[`${prefix}*`]);
  if (missing.length === 0) return null;
  const json = ts.parseJsonText(path, text);
  const object = json.statements[0]?.expression;
  const member = (of: ts.Node | undefined, name: string) =>
    of && ts.isObjectLiteralExpression(of)
      ? of.properties.find(
          (p): p is ts.PropertyAssignment =>
            ts.isPropertyAssignment(p) && ts.isStringLiteral(p.name) && p.name.text === name,
        )?.initializer
      : undefined;
  const options = member(object, 'compilerOptions');
  const paths = member(options, 'paths');
  // paths written here would replace those the project inherits
  if (!object || !ts.isObjectLiteralExpression(object) || (effective && !paths)) return byHand(missing);
  const entries = missing.map(entry).join(', ');
  const editor = new Editor(text);
  const add = (to: ts.Expression, value: string) => {
    if (!ts.isObjectLiteralExpression(to)) return false;
    const last = to.properties[to.properties.length - 1];
    if (last) editor.insert(last.getEnd(), `, ${value}`);
    else editor.insert(to.getStart(json) + 1, ` ${value} `);
    return true;
  };
  const written = paths
    ? add(paths, entries)
    : options
      ? add(options, `"paths": { ${entries} }`)
      : add(object, `"compilerOptions": { "paths": { ${entries} } }`);
  if (!written) return byHand(missing);
  ctx.write(file, editor.apply());
  return null;
}
