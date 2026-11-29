import { describe, expect, it } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { type Baseline, compare, processCpuUs, roundOrder } from '../bench/request-cpu';

describe('request CPU bench', () => {
  it('reads user and system time from a /proc stat line whose command holds spaces', () => {
    // Fields after the command: state, ppid, pgrp, session, tty, tpgid, flags,
    // minflt, cminflt, majflt, cmajflt, utime (14th), stime (15th).
    const stat = '4242 (bun run x) S 1 4242 4242 0 -1 4194560 100 0 0 0 250 30 0 0 20 0 8 0';
    expect(processCpuUs(stat)).toBe((250 + 30) * 10_000);
  });

  it('rotates the route order each round', () => {
    const routes = ['health', 'get', 'list', 'insert'];
    expect(roundOrder(routes, 0)).toEqual(['health', 'get', 'list', 'insert']);
    expect(roundOrder(routes, 1)).toEqual(['get', 'list', 'insert', 'health']);
    expect(roundOrder(routes, 4)).toEqual(routes);
  });

  it('compares each route with the baseline', () => {
    const rows = compare(
      { health: 11, get: 44, list: 100, insert: 50 },
      { health: 10, get: 44, list: 125, insert: 50 },
    );
    expect(rows.map((row) => [row.route, row.deltaPercent])).toEqual([
      ['health', 10],
      ['get', 0],
      ['list', -20],
      ['insert', 0],
    ]);
  });

  it('commits a machine-readable baseline for the four routes', () => {
    const baseline = JSON.parse(
      readFileSync(join(import.meta.dir, '..', 'bench', 'request-cpu.baseline.json'), 'utf8'),
    ) as Baseline;
    expect(baseline.version).toBe(1);
    for (const route of ['health', 'get', 'list', 'insert'] as const) {
      expect(baseline.cpuUsPerRequest[route]).toBeGreaterThan(0);
    }
    expect(baseline.recorded.cpus).toBeGreaterThan(0);
  });
});
