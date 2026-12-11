import { describe, expect, it } from 'bun:test';
import {
  AA_SERVER,
  aaBand,
  cpuPlacement,
  cpuRoundOrder,
  cpuRows,
  cpuStealTicks,
  type CpuWindow,
  gapRead,
  parseWrk,
  processTicks,
  quantile,
  scenarioDriver,
  spread,
  wrkRefusal,
  wrkScript,
  wrkThreads,
} from '../cpu-mode';
import { CPU_MODE_ROUNDS, CPU_MODE_SCENARIOS, parseOptions } from '../request-cpu';

describe('cpuPlacement', () => {
  it('gives the server, the database and the load a CPU each on four CPUs', () => {
    expect(cpuPlacement([0, 1, 2, 3], true, true)).toEqual({ server: '0', database: '1', load: '2,3', notes: [] });
  });

  it('puts the database on the load CPU with two CPUs, and says so', () => {
    const placement = cpuPlacement([4, 5], true, true);
    expect(placement).toMatchObject({ server: '4', database: '5', load: '5' });
    expect(placement.notes[0]).toContain('shares the load');
  });

  it('leaves a database it does not own unpinned and gives the load every other CPU', () => {
    const placement = cpuPlacement([0, 1, 2], true, false);
    expect(placement).toMatchObject({ server: '0', load: '1,2' });
    expect(placement.database).toBeUndefined();
    expect(placement.notes[0]).toContain('--database-url');
  });

  it('pins nothing on one CPU or without taskset, and says why', () => {
    expect(cpuPlacement([0], true, true)).toEqual({
      notes: ['this process may run on 1 CPU: the server, the database and the load run unpinned'],
    });
    expect(cpuPlacement([0, 1, 2, 3], false, true).server).toBeUndefined();
  });
});

describe('wrk', () => {
  const get = { method: 'GET', path: '/health', expectStatus: 200 };

  it('drives one GET or a fixed body, and refuses a mix, a unique body or a status it cannot tell', () => {
    expect(wrkRefusal([get])).toBeUndefined();
    expect(wrkRefusal([{ method: 'POST', path: '/check', body: 'fixed', expectStatus: 200 }])).toBeUndefined();
    expect(wrkRefusal([get, get])).toBe('a mix of routes');
    expect(wrkRefusal([{ method: 'POST', path: '/users', body: 'unique', expectStatus: 201 }])).toBe(
      'a body made unique per request',
    );
    expect(wrkRefusal([{ method: 'PUT', path: '/users/1', expectStatus: 405 }])).toBe('the method PUT');
    expect(wrkRefusal([{ method: 'HEAD', path: '/users/1', expectStatus: 200 }])).toBe('the method HEAD');
    expect(wrkRefusal([{ method: 'GET', path: '/missing', expectStatus: 404 }])).toBe('an expected status of 404');
  });

  it('chooses one driver per scenario, for every server', () => {
    const head = { method: 'HEAD', path: '/users/1', expectStatus: 200 };
    const notFound = { method: 'GET', path: '/users/1', expectStatus: 404 };
    expect(scenarioDriver([[get], [get]], true)).toEqual({ driver: 'wrk' });
    expect(scenarioDriver([[get], [notFound]], true)).toEqual({ driver: 'bun', why: 'an expected status of 404' });
    expect(scenarioDriver([[head], [head]], true)).toEqual({ driver: 'bun', why: 'the method HEAD' });
    expect(scenarioDriver([[get]], false)).toEqual({ driver: 'bun', why: 'wrk is not installed' });
  });

  it('writes the method, and the body with its content type', () => {
    expect(wrkScript(get, undefined)).toBe('wrk.method = "GET"\n');
    expect(wrkScript({ method: 'POST', path: '/check', expectStatus: 200 }, '{"a":1}')).toBe(
      'wrk.method = "POST"\nwrk.body = "{\\"a\\":1}"\nwrk.headers["Content-Type"] = "application/json"\n',
    );
  });

  it('reads the requests, the answers out of 2xx and 3xx, and the socket errors', () => {
    const clean = 'Running 10s test @ http://127.0.0.1:1/health\n  1047861 requests in 10.00s, 148.90MB read\n';
    expect(parseWrk(clean)).toEqual({ requests: 1_047_861, errors: 0 });
    const failed = `${clean}  Socket errors: connect 0, read 2, write 0, timeout 3\n  Non-2xx or 3xx responses: 4\n`;
    expect(parseWrk(failed)).toEqual({ requests: 1_047_861, errors: 9 });
    expect(() => parseWrk('unable to connect')).toThrow('no request count');
  });

  it('runs one thread per load CPU, from 1 to 4', () => {
    expect(wrkThreads('2,3', 4)).toBe(2);
    expect(wrkThreads(undefined, 1)).toBe(1);
    expect(wrkThreads('1,2,3,4,5,6', 8)).toBe(4);
  });
});

describe('proc', () => {
  it('reads the user and system ticks of a process, past a name with spaces', () => {
    const stat = '42 (bun a) R 1 2 3 4 5 6 7 8 9 10 111 22 0 0';
    expect(processTicks(stat)).toEqual({ user: 111, system: 22 });
  });

  it('reads the steal of one CPU or of all', () => {
    const stat = 'cpu  10 0 10 70 0 0 0 10 5 0\ncpu0 1 0 1 7 0 0 0 1 0 0\n';
    expect(cpuStealTicks(stat, undefined)).toEqual({ steal: 10, total: 100 });
    expect(cpuStealTicks(stat, '0')).toEqual({ steal: 1, total: 10 });
    expect(() => cpuStealTicks(stat, '7')).toThrow('cpu7');
  });
});

describe('statistics', () => {
  it('rotates each round and reverses every other', () => {
    expect(cpuRoundOrder(['a', 'b', 'c'], 0)).toEqual(['a', 'b', 'c']);
    expect(cpuRoundOrder(['a', 'b', 'c'], 1)).toEqual(['a', 'c', 'b']);
    expect(cpuRoundOrder(['a', 'b', 'c'], 2)).toEqual(['c', 'a', 'b']);
  });

  it('interpolates quantiles between ranks', () => {
    expect(quantile([4, 1, 3, 2], 0.5)).toBe(2.5);
    expect(quantile([1, 2, 3, 4, 5], 0.25)).toBe(2);
    expect(spread([1, 2, 3, 4, 5])).toEqual({
      median: 3,
      q1: 2,
      q3: 4,
      min: 1,
      max: 5,
      medianInterval: (1.58 * 2) / Math.sqrt(5),
    });
  });

  const window = (round: number, server: string, cpuUs: number): CpuWindow => ({
    round,
    server,
    scenario: 'health',
    requests: 1000,
    cpuUs,
    userUs: cpuUs / 2,
    systemUs: cpuUs / 2,
    busy: 1,
    stealPercent: 0,
    driver: 'wrk',
  });

  it('pairs each round against the mean of its two plain servers, and plain-aa against plain', () => {
    const windows = [
      window(0, 'bare', 11),
      window(0, 'plain', 10),
      window(0, AA_SERVER, 10),
      window(1, 'bare', 22),
      window(1, 'plain', 19),
      window(1, AA_SERVER, 21),
    ];
    const rows = cpuRows(windows);
    const bare = rows.find((row) => row.server === 'bare');
    expect(bare?.cpuUs.median).toBe(16.5);
    expect(bare?.gapPercent?.median).toBeCloseTo(10, 6);
    expect(rows.find((row) => row.server === 'plain')?.gapPercent).toBeUndefined();
    const aa = rows.find((row) => row.server === AA_SERVER)?.gapPercent;
    expect(aa?.min).toBeCloseTo(0, 6);
    expect(aa?.max).toBeCloseTo((21 / 19 - 1) * 100, 6);
    expect(aaBand(rows, 'health')).toBeCloseTo(Math.abs(aa?.median ?? 0) + (aa?.medianInterval ?? 0), 6);
    expect(aaBand(rows, 'get')).toBeUndefined();
  });

  it('narrows the median interval as the rounds grow', () => {
    const noise = [-3, -1, 0, 1, 3, -2, 2, 0.5];
    const many = Array.from({ length: 16 }, () => noise).flat();
    expect(spread(many).medianInterval).toBeLessThan(spread(noise).medianInterval / 3);
  });

  it('reads a gap outside the A/A band whose own interval excludes none', () => {
    const gap = (median: number, medianInterval: number) => ({ ...spread([median]), medianInterval });
    expect(gapRead(gap(8, 2), 3)).toBe(true);
    expect(gapRead(gap(-8, 2), 3)).toBe(true);
    expect(gapRead(gap(2.5, 1), 3)).toBe(false);
    expect(gapRead(gap(8, 9), 3)).toBe(false);
  });
});

describe('parseOptions --cpu', () => {
  it('defaults to health and get over more rounds', () => {
    const options = parseOptions(['--cpu']);
    expect(options.cpu).toBe(true);
    expect(options.rounds).toBe(CPU_MODE_ROUNDS);
    expect(options.scenarios).toEqual([...CPU_MODE_SCENARIOS]);
  });

  it('keeps the rounds and scenarios given', () => {
    const options = parseOptions(['--rounds', '5', '--cpu', '--scenarios', 'list']);
    expect(options.rounds).toBe(5);
    expect(options.scenarios).toEqual(['list']);
  });

  it('refuses the flags of a baseline or of the budgets', () => {
    expect(() => parseOptions(['--cpu', '--write-baseline'])).toThrow('--write-baseline');
    expect(() => parseOptions(['--cpu', '--check-budgets'])).toThrow('--check-budgets');
    expect(() => parseOptions(['--cpu', '--max-regression-percent', '5'])).toThrow('--max-regression-percent');
    expect(() => parseOptions(['--cpu', '--budgets', 'b.json'])).toThrow('--budgets');
    expect(() => parseOptions(['--cpu', '--alloc-seconds', '2'])).toThrow('--alloc-seconds');
  });

  it('takes 3 rounds or more, for the quartiles of the interval', () => {
    expect(() => parseOptions(['--cpu', '--rounds', '2'])).toThrow('3 rounds');
  });

  it('takes whole seconds, as wrk does', () => {
    expect(() => parseOptions(['--cpu', '--seconds', '2.5'])).toThrow('whole seconds');
    expect(() => parseOptions(['--cpu', '--warmup', '0.5'])).toThrow('whole seconds');
  });
});
