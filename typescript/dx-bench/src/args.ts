import { existsSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';

/**
 * The version of the dev metrics a result records. It changes when what a
 * metric times changes: two results of different versions do not compare.
 */
export const DEV_BENCHMARK_VERSION = 2;

/**
 * The version of the agent benchmark a result records. It changes when how a
 * task is prepared, run or checked changes: two results of different versions
 * do not compare.
 */
export const AGENT_BENCHMARK_VERSION = 3;

/** Returns the nearest directory at or above `start` that holds putnami.workspace.json. */
export function findWorkspaceRoot(start: string): string {
  let dir = resolve(start);
  for (;;) {
    if (existsSync(join(dir, 'putnami.workspace.json'))) {
      return dir;
    }
    const parent = dirname(dir);
    if (parent === dir) {
      throw new Error(`no putnami.workspace.json above ${start}`);
    }
    dir = parent;
  }
}

/** Parses a flag value that must be a whole number above zero. */
export function positiveInteger(flag: string, value: string | undefined): number {
  const parsed = Number(value);
  if (!Number.isInteger(parsed) || parsed < 1) {
    throw new Error(`${flag} takes a whole number above zero, not ${JSON.stringify(value)}`);
  }
  return parsed;
}

/** A UTC timestamp that sorts and fits a file name: 20261129T091500Z. */
export function timestamp(date = new Date()): string {
  return date
    .toISOString()
    .replace(/[-:]/g, '')
    .replace(/\.\d+Z$/, 'Z');
}
