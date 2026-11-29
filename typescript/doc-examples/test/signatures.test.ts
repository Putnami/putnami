import { describe, expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { check } from '../src/check';
import { signatureBlock, signatures } from '../src/markdown';

const project = join(import.meta.dir, '..');

describe('signatures', () => {
  test('reads the inline handler signatures outside fenced blocks', () => {
    const markdown = readFileSync(join(import.meta.dir, 'fixtures/signatures.md'), 'utf8');
    expect(signatures(markdown).map(({ line, checked }) => [line, checked])).toEqual([
      [4, true],
      [7, true],
      [9, true],
      [12, true],
      [14, false],
      [20, true],
      [22, true],
      [24, true],
      [26, true],
      [28, true],
      [30, true],
      [34, true],
      [36, true],
      [38, true],
    ]);
  });

  test(
    'reports a signature the code does not accept',
    () => {
      const markdown = readFileSync(join(import.meta.dir, 'fixtures/signatures.md'), 'utf8');
      const examples = signatures(markdown)
        .filter((signature) => signature.checked)
        .map((signature) => ({ doc: 'signatures.md', block: signatureBlock(signature) }));
      const findings = check(examples, project);
      const lines = findings.map((finding) => finding.line);
      // One case per line: each correct case is proven accepted too.
      expect([...new Set(lines)]).toEqual([7, 12, 22, 26, 30, 34, 36]);
    },
    { timeout: 120_000 },
  );
});
