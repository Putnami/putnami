import { describe, expect, test } from 'bun:test';
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import * as ui from '../../src';

const ROOT = join(import.meta.dir, '../..');
const SOURCES = join(ROOT, 'src');

/** Emotion in any spelling: its packages, its helpers, its JSX runtime, its `data-emotion` style tags. */
const EMOTION = /emotion/i;

/** Every file under `src/`, by path, whatever its kind: code, styles and declarations. */
function sourceFiles(): string[] {
  return readdirSync(SOURCES, { recursive: true, encoding: 'utf8' })
    .filter((file) => statSync(join(SOURCES, file)).isFile())
    .sort((a, b) => a.localeCompare(b));
}

describe('the package', () => {
  test('mentions Emotion in none of its sources', () => {
    const files = sourceFiles();
    // The theme, the layout and every component are covered, none left to a list that goes stale.
    for (const dir of ['theme/', 'layout/', 'components/', 'hooks/'])
      expect(files.some((file) => file.startsWith(dir))).toBe(true);
    expect(files).toContain('components/tabs.tsx');
    expect(files).toContain('theme/provider.tsx');
    for (const file of files) {
      const source = readFileSync(join(SOURCES, file), 'utf8');
      expect({ file, emotion: source.match(EMOTION)?.[0] }).toEqual({ file, emotion: undefined });
    }
  });

  test('mentions Emotion nowhere in its manifest and depends on no @emotion package', () => {
    const manifest = readFileSync(join(ROOT, 'package.json'), 'utf8');
    expect(manifest.match(EMOTION)?.[0]).toBeUndefined();
    expect(manifest).not.toContain('@emotion');
  });

  test('no longer ships the Emotion re-export or exports its helpers', () => {
    expect(existsSync(join(SOURCES, 'emotion'))).toBe(false);
    const entry = readFileSync(join(SOURCES, 'index.ts'), 'utf8');
    expect(entry).not.toMatch(/emotion/i);
    for (const name of ['styled', 'css', 'keyframes', 'Global']) expect(Object.keys(ui)).not.toContain(name);
  });
});
