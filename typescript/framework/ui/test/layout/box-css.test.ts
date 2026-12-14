import { describe, expect, test } from 'bun:test';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { BOX_CSS_PATH, boxStylesheet } from '../../scripts/box-css';
import { BREAKPOINTS, RESPONSIVE_PROPERTIES } from '../../src/layout/style-props';
import { defaultTheme } from '../../src/theme/default';

const update = process.env['PUTNAMI_UPDATE_GOLDEN'] === '1';

describe('box.module.css', () => {
  test('is what scripts/box-css.ts generates', () => {
    if (update) writeFileSync(BOX_CSS_PATH, boxStylesheet());
    expect(existsSync(BOX_CSS_PATH)).toBe(true);
    expect(readFileSync(BOX_CSS_PATH, 'utf8')).toBe(boxStylesheet());
  });

  test('holds, per property and in order, the base rule then one rule per default breakpoint', () => {
    const css = boxStylesheet();
    let cursor = 0;
    for (const property of RESPONSIVE_PROPERTIES) {
      const base = css.indexOf(`.pui-box[data-ui-${property}] {\n\t${property}: var(--ui-${property});\n}`, cursor);
      expect({ property, base: base > cursor }).toEqual({ property, base: true });
      cursor = base;
      for (const [breakpoint, width] of BREAKPOINTS) {
        const flag = `data-ui-${property}-${breakpoint}`;
        const rule = `@media (min-width: ${width}px) {\n\t.pui-box[${flag}] {\n\t\t${property}: var(--ui-${property}-${breakpoint});`;
        const at = css.indexOf(rule, cursor);
        expect({ property, breakpoint, after: at > cursor }).toEqual({ property, breakpoint, after: true });
        cursor = at;
      }
    }
  });

  test("follows the default theme's breakpoints", () => {
    expect(Object.fromEntries(BREAKPOINTS)).toEqual(defaultTheme.breakpoints);
  });
});
