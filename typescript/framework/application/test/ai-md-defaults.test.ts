// The defaults AI.md states are the ones the code applies: the HTTP port and
// the routes platform() mounts. An agent takes them from AI.md, without
// reading the source, so a changed default fails here until AI.md follows.
import { describe, expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { PutnamiConfig } from '../src/application/putnami.config';
import { PATH_HEALTHZ, PATH_LIVEZ, PATH_READYZ, PATH_VERSION } from '../src/platform';

/** AI.md on one line, so a re-wrap of its prose never fails a match. */
const text = readFileSync(join(import.meta.dir, '..', 'AI.md'), 'utf8').replace(/\s+/g, ' ');

function stated(pattern: RegExp): string {
  const value = pattern.exec(text)?.[1];
  if (value === undefined) throw new Error(`AI.md states nothing that matches ${pattern}`);
  return value;
}

describe('the defaults AI.md states', () => {
  test('the HTTP port is the default of putnami.port', () => {
    const port = PutnamiConfig.schema.port as { default?: unknown };
    expect(Number(stated(/`putnami\.port`, (\d+) by default/))).toBe(port.default as number);
  });

  test('the health routes are the ones platform() mounts', () => {
    const named = [...stated(/`platform\(\)` adds ([^;]*?), in JSON/).matchAll(/`([^`]+)`/g)].map((m) => m[1]);
    expect(named.sort()).toEqual([PATH_HEALTHZ, PATH_LIVEZ, PATH_READYZ, PATH_VERSION].sort());
  });
});
