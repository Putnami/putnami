import { describe, expect, test } from 'bun:test';
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';

// A package AI.md is a quick reference an agent reads once: at most 12 KB,
// and its first section holds a method table. Content for framework authors
// lives in the package's doc/contributing/, the rest of the reference in doc/.
const MAX_BYTES = 12 * 1024;
const MAX_PREAMBLE_BYTES = 1024;

function workspaceRoot(): string {
  let dir = join(import.meta.dir, '..');
  while (!existsSync(join(dir, 'putnami.workspace.json'))) {
    const parent = dirname(dir);
    if (parent === dir) throw new Error('no putnami.workspace.json above the project');
    dir = parent;
  }
  return dir;
}

function frameworkAiMds(root: string): string[] {
  const framework = join(root, 'typescript', 'framework');
  return readdirSync(framework, { withFileTypes: true })
    .filter((entry) => entry.isDirectory() && existsSync(join(framework, entry.name, 'AI.md')))
    .map((entry) => `typescript/framework/${entry.name}/AI.md`)
    .sort();
}

/** The first `## ` heading outside fenced blocks. */
function firstHeading(text: string): string | undefined {
  let fence = false;
  for (const line of text.split('\n')) {
    if (/^(```|~~~)/.test(line)) fence = !fence;
    if (!fence && line.startsWith('## ')) return line.trimEnd();
  }
  return undefined;
}

/** The bytes before the first `## ` heading. */
function preambleBytes(text: string): number {
  const match = /^## /m.exec(text);
  return Buffer.byteLength(match ? text.slice(0, match.index) : text);
}

/** The lines of the first `## ` section, outside fenced blocks. */
function firstSection(text: string): string[] {
  const lines: string[] = [];
  let inSection = false;
  let fence = false;
  for (const line of text.split('\n')) {
    if (/^(```|~~~)/.test(line)) fence = !fence;
    if (fence) continue;
    if (line.startsWith('## ')) {
      if (inSection) break;
      inSection = true;
      continue;
    }
    if (inSection) lines.push(line);
  }
  return lines;
}

/** Whether the lines hold a markdown table: a header row and its delimiter row. */
function hasTable(lines: string[]): boolean {
  return lines.some((line, i) => i > 0 && /^\|(\s*:?-+:?\s*\|)+\s*$/.test(line) && lines[i - 1].startsWith('|'));
}

describe('package AI.md quick references', () => {
  const root = workspaceRoot();
  const files = frameworkAiMds(root);

  test('finds the framework packages', () => {
    expect(files.length).toBeGreaterThan(10);
  });

  test('each AI.md is at most 12 KB', () => {
    const over = files
      .map((file) => ({ file, bytes: readFileSync(join(root, file)).byteLength }))
      .filter(({ bytes }) => bytes > MAX_BYTES)
      .map(({ file, bytes }) => `${file}: ${bytes} bytes`);
    expect(over).toEqual([]);
  });

  test('each AI.md starts with its method table', () => {
    const without = files.filter((file) => {
      const text = readFileSync(join(root, file), 'utf8');
      return firstHeading(text) !== '## Methods' || !hasTable(firstSection(text));
    });
    expect(without).toEqual([]);
  });

  test('the text before the method table is a short preamble', () => {
    const long = files
      .map((file) => ({ file, bytes: preambleBytes(readFileSync(join(root, file), 'utf8')) }))
      .filter(({ bytes }) => bytes > MAX_PREAMBLE_BYTES)
      .map(({ file, bytes }) => `${file}: ${bytes} bytes before ## Methods`);
    expect(long).toEqual([]);
  });

  test('a section without a table does not count as a method table', () => {
    expect(hasTable(firstSection('# p\n\n## Setup\n\n```ts\n| a |\n|---|\n```\n\n## Methods\n\n| a |\n|---|\n'))).toBe(
      false,
    );
    expect(hasTable(firstSection('# p\n\n## Methods\n\n| Method | Purpose |\n|---|---|\n| `.a()` | A |\n'))).toBe(true);
  });
});
