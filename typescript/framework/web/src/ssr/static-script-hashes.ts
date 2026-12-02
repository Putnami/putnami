import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { joinPath } from '@putnami/utils';

/**
 * The CSP source that allows an inline script, such as `'sha256-<base64>'`,
 * from the text the page writes between its tags. The browser hashes the text
 * its HTML parser reads, which has each CR and CRLF turned into LF and each
 * NUL into U+FFFD, so the hash is taken from that text.
 */
export function scriptHashSource(text: string): string {
  const parsed = text.replace(/\r\n?/g, '\n').replace(/\0/g, '\uFFFD');
  return `'sha256-${createHash('sha256').update(parsed, 'utf8').digest('base64')}'`;
}

/**
 * Records, beside the prerendered HTML, the CSP hash sources of the inline
 * scripts in the head of each page, by the page's file relative to the static
 * output directory. A prerendered page carries no nonce: the server publishes
 * the hashes of the page it serves on the request context, and the security
 * headers allow those scripts and no other inline script. No page renders to
 * this name: every page file ends in `.html`.
 */
export const STATIC_SCRIPT_HASHES_FILE = '.script-hashes.json';

/** The hash sources of each prerendered page, by its file. */
export type StaticScriptHashes = Readonly<Record<string, readonly string[]>>;

/**
 * Record the hash sources of the pages the build wrote, or remove a stale
 * record when no page has an inline head script.
 */
export function writeStaticScriptHashes(staticDir: string, hashes: StaticScriptHashes): void {
  const recordPath = joinPath(staticDir, STATIC_SCRIPT_HASHES_FILE);
  if (Object.keys(hashes).length === 0) {
    rmSync(recordPath, { force: true });
    return;
  }
  mkdirSync(staticDir, { recursive: true });
  writeFileSync(recordPath, `${JSON.stringify(hashes)}\n`);
}

/**
 * Read the hash sources recorded beside the prerendered HTML. A missing or
 * unreadable record gives none, so the head scripts of the pages stay blocked.
 */
export function readStaticScriptHashes(staticDir: string): StaticScriptHashes {
  const recordPath = joinPath(staticDir, STATIC_SCRIPT_HASHES_FILE);
  if (!existsSync(recordPath)) return {};
  try {
    const record = JSON.parse(readFileSync(recordPath, 'utf8')) as unknown;
    if (record === null || typeof record !== 'object' || Array.isArray(record)) return {};
    const hashes: Record<string, string[]> = {};
    for (const [page, sources] of Object.entries(record)) {
      if (Array.isArray(sources)) {
        hashes[page] = sources.filter((source): source is string => typeof source === 'string');
      }
    }
    return hashes;
  } catch {
    return {};
  }
}
