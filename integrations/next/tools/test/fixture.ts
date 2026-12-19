// Unpacks a txtar fixture of testdata/ into a temporary workspace.
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';

export function unpack(name: string, prefix = '.'): string {
  const root = mkdtempSync(join(tmpdir(), 'next-tools-'));
  const text = readFileSync(join(import.meta.dir, '..', 'testdata', name), 'utf8');
  let current: string | null = null;
  let body: string[] = [];
  const flush = () => {
    if (current === null) return;
    const file = join(root, prefix, current);
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, body.join('\n'));
  };
  for (const line of text.split('\n')) {
    const m = /^-- (.+) --$/.exec(line);
    if (m) {
      flush();
      current = m[1] as string;
      body = [];
    } else if (current !== null) {
      body.push(line);
    }
  }
  flush();
  writeFileSync(join(root, 'putnami.workspace.json'), '{"name":"chat","extensions":["@putnami/next"]}\n');
  return root;
}
