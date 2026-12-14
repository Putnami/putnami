import { describe, expect, test } from 'bun:test';
import { parseColor, toneStateTarget, toneStateVars } from '../../src/theme/tones';
import { createTheme } from '../../src/theme/default';

describe('tone states', () => {
  test('reads hex, rgb() and named colors, and nothing else', () => {
    expect(parseColor('#0f8')).toEqual([0, 255, 136]);
    expect(parseColor('#0f8c')).toEqual([0, 255, 136]);
    expect(parseColor('#14B8A6')).toEqual([20, 184, 166]);
    expect(parseColor('#14b8a680')).toEqual([20, 184, 166]);
    expect(parseColor('rgb(1, 2, 3)')).toEqual([1, 2, 3]);
    expect(parseColor('rgba(1,2,3,0.5)')).toEqual([1, 2, 3]);
    expect(parseColor('rgb(10 20 30 / 50%)')).toEqual([10, 20, 30]);
    expect(parseColor('rgb(100% 0% 50%)')).toEqual([255, 0, 127.5]);
    expect(parseColor(' White ')).toEqual([255, 255, 255]);
    expect(parseColor('black')).toEqual([0, 0, 0]);
    expect(parseColor('oklch(0.7 0.1 180)')).toBeUndefined();
    expect(parseColor('constructor')).toBeUndefined();
    expect(parseColor('rgb(1, 2)')).toBeUndefined();
    expect(parseColor('#12345')).toBeUndefined();
  });

  test('moves a tone away from the text on it: toward white under dark text, toward black under light text', () => {
    expect(toneStateTarget('#14b8a6', '#042f2e')).toBe('#ffffff');
    expect(toneStateTarget('#0f766e', '#ffffff')).toBe('#000000');
    expect(toneStateTarget('#404040', 'white')).toBe('#000000');
    // A color it does not read leaves the tone mixed with the page text.
    expect(toneStateTarget('var(--brand)', '#ffffff')).toBe('var(--color-text)');
  });

  test('declares the hover and active background of every tone of a palette', () => {
    const css = toneStateVars(createTheme('dark').colors);
    const [white, black] = ['#ffffff', '#000000'];
    expect(css).toContain(`--color-primary-hover: color-mix(in srgb, var(--color-primary) 85%, ${white});`);
    expect(css).toContain(`--color-secondary-active: color-mix(in srgb, var(--color-secondary) 75%, ${black});`);
  });
});
