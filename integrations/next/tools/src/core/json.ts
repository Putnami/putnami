// Edits of a JSON file that keep its comments and its layout, at the positions
// of its syntax tree.
import { property, ts } from './ast';
import type { Editor } from './edits';

/** The value of a member of a JSON object, undefined when it has none. */
export function member(of: ts.Node | undefined, name: string): ts.Expression | undefined {
  return of && ts.isObjectLiteralExpression(of) ? property(of, name)?.initializer : undefined;
}

/** Adds a member, or an item, written as `value`, at the end of a JSON object
 * or array; false for another value. */
export function addMember(editor: Editor, json: ts.JsonSourceFile, to: ts.Expression, value: string): boolean {
  if (!ts.isObjectLiteralExpression(to) && !ts.isArrayLiteralExpression(to)) return false;
  const items = ts.isObjectLiteralExpression(to) ? to.properties : to.elements;
  const last = items[items.length - 1];
  if (last) editor.insert(last.getEnd(), `, ${value}`);
  else editor.insert(to.getStart(json) + 1, ` ${value} `);
  return true;
}
