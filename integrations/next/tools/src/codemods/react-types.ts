// react-types: a Next.js app may type-check against React 18 types while
// running React 19 (Next.js ships the 19 types); the project gets
// @types/react 19, where `useRef<T>()` needs an initial value.
import { ts, walk } from '../core/ast';
import { Editor } from '../core/edits';
import type { CodemodContext } from './context';

export function reactTypes(ctx: CodemodContext) {
  let count = 0;
  for (const path of ctx.sourceFiles()) {
    if (!path.endsWith('x') && !ctx.read(path).includes('useRef')) continue;
    if (!ctx.read(path).includes('useRef')) continue;
    const sf = ctx.parse(path);
    const editor = new Editor(ctx.read(path));
    walk(sf, (node) => {
      if (
        ts.isCallExpression(node) &&
        node.arguments.length === 0 &&
        node.typeArguments?.length === 1 &&
        ((ts.isIdentifier(node.expression) && node.expression.text === 'useRef') ||
          (ts.isPropertyAccessExpression(node.expression) && node.expression.name.text === 'useRef'))
      ) {
        const close = node.getEnd() - 1;
        editor.insert(close, 'undefined');
        count++;
      }
    });
    if (editor.changed) ctx.write(path, editor.apply());
  }
  if (count)
    ctx.note(
      `${count} useRef<T>() call(s) given an initial value; RefObject<T | null> mismatches stay for tsc to list (cast them)`,
    );
}
