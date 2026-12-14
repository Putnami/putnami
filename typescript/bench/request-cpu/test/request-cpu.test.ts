import { describe, expect, it } from 'bun:test';
import { spawnSync } from 'bun';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  ALLOC_PASS_ENV,
  EQUAL_CADENCE_ENV,
  EQUAL_CADENCE_MIN_ALLOC_SECONDS,
  allocModeOf,
  benchEnv,
  BUDGET_BAND_PERCENT,
  BUDGET_CONFIGS,
  BUDGET_SHAPES,
  type BudgetRun,
  budgetRoutes,
  budgetsDigest,
  budgetsRefusal,
  type Baseline,
  type BudgetRow,
  type Budgets,
  type BudgetShape,
  budgetFailure,
  budgetOf,
  baselineRoutes,
  routesMismatch,
  bytesMismatch,
  checkBudgets,
  correctedBytes,
  CONFIGS,
  type ConfigResult,
  compare,
  GcLog,
  measuredTreeDirty,
  parseOptions,
  readBudgets,
  hostPinning,
  parseCpuList,
  retryUnlogged,
  UnloggedWindow,
  processCpuUs,
  readBaseline,
  roundOrder,
  servesGeneratedRoutes,
  SCENARIOS,
  type ScenarioCost,
  summarize,
  windowCost,
} from '../request-cpu';

const cost = (cpuUs: number, bytes: number): ScenarioCost => ({
  cpuUs,
  bytes,
  edenPer100k: 10,
  fullPer100k: 1,
  unlogged: 0,
});

const result = (cpuUs: number, bytes: number): ConfigResult => ({
  scenarios: Object.fromEntries(
    SCENARIOS.map((scenario) => [scenario, cost(cpuUs, bytes)]),
  ) as ConfigResult['scenarios'],
  liveHeap: { bytes: 5_000_000, objects: 37_000 },
});

describe('request CPU bench', () => {
  it('reads user and system time from a /proc stat line whose command holds spaces', () => {
    // Fields after the command: state, ppid, pgrp, session, tty, tpgid, flags,
    // minflt, cminflt, majflt, cmajflt, utime (14th), stime (15th).
    const stat = '4242 (bun run x) S 1 4242 4242 0 -1 4194560 100 0 0 0 250 30 0 0 20 0 8 0';
    expect(processCpuUs(stat)).toBe((250 + 30) * 10_000);
  });

  it('rotates the order each round', () => {
    const routes = ['health', 'get', 'list', 'insert', 'mixed'];
    expect(roundOrder(routes, 0)).toEqual(routes);
    expect(roundOrder(routes, 1)).toEqual(['get', 'list', 'insert', 'mixed', 'health']);
    expect(roundOrder(routes, 5)).toEqual(routes);
  });

  describe('the collection log', () => {
    it('runs the allocation pass with the collection timers of Bun and JavaScriptCore off', () => {
      expect(ALLOC_PASS_ENV).toEqual({
        BUN_GC_TIMER_DISABLE: '1',
        BUN_JSC_percentCPUPerMBForEdenTimer: '0.000000001',
        BUN_JSC_percentCPUPerMBForFullTimer: '0.000000001',
        BUN_JSC_collectionTimerMaxPercentCPU: '0.000000001',
      });
    });

    it('collects at one threshold for every configuration with --equal-cadence, with options this Bun honours', () => {
      expect(EQUAL_CADENCE_ENV).toEqual({
        BUN_JSC_smallHeapGrowthFactor: '1',
        BUN_JSC_mediumHeapGrowthFactor: '1',
        BUN_JSC_largeHeapGrowthFactor: '1',
        BUN_JSC_smallHeapSize: '67108864',
        BUN_JSC_mediumHeapSize: '67108864',
        BUN_JSC_largeHeapSize: '67108864',
      });
      const dump = spawnSync([process.execPath, '-e', '0'], {
        env: { ...EQUAL_CADENCE_ENV, BUN_JSC_dumpOptions: '1' },
        stderr: 'pipe',
        stdout: 'pipe',
      });
      const out = `${dump.stdout.toString()}${dump.stderr.toString()}`;
      for (const [name, value] of Object.entries(EQUAL_CADENCE_ENV)) {
        expect(out).toContain(`${name.replace('BUN_JSC_', '')}=${value} (default: `);
      }
    });

    it('reads the bytes of a collection an allocation started, from the line before it', () => {
      const log = new GcLog();
      const lines = [
        '[GC<0x1>: starting 0.04ms]',
        'Requesting GC because bytes allocated this cycle: 1057821 exceed bytes allowed: 1048576 normal bytes: 1057821 oversized bytes: 0 last oversized: 0',
        '[GC<0x1>: START M 1824kb => EdenCollection, a=0kb hf=0.000 mu=0.600 v=0kb (C:0 M:0) o=0 b=0 i#1:N<CsMsrShDMsm(0)SrbBcs> 442+0 p=0.9ms...]',
        '[GC<0x1>: M a=6kb hf=0.014 mu=0.592 v=64kb (C:64 M:0) o=0 b=0 0+0 p=0.34ms (max 0.99)...]',
        'GC END!',
        '[GC<0x1>: epilogue 0.02ms]',
        'Requesting GC because bytes allocated this cycle: 2000000 exceed bytes allowed: 1469869 normal bytes: 2000000 oversized bytes: 0 last oversized: 0',
        '[GC<0x1>: START M 3264kb => FullCollection, a=0kb hf=0.000 mu=0.600 v=0kb (C:0 M:0) o=0 b=2204 => 900kb, p=1ms END]',
      ];
      expect(lines.map((line) => log.read(line))).toEqual(lines.map(() => true));
      expect(log.totals).toEqual({ bytes: 3_057_821, eden: 1, full: 1, unmeasured: 0 });
    });

    it('reads the bytes of a concurrent collection from its ca= field', () => {
      const log = new GcLog();
      log.read(
        '[GC<0x2>: START M 1600kb => EdenCollection, ca=1033.353516kb h=516.676758kb a=0kb hf=0.000 mu=0.700 v=0kb => 147kb, p=1.4ms END]',
      );
      expect(log.totals.bytes).toBeCloseTo(1033.353_516 * 1024, 3);
      expect(log.totals.eden).toBe(1);
    });

    it('counts a collection that logs no bytes apart, and does not reuse the bytes of an earlier one', () => {
      const log = new GcLog();
      log.read(
        'Requesting GC because bytes allocated this cycle: 1000 exceed bytes allowed: 900 normal bytes: 1000 oversized bytes: 0',
      );
      log.read('[GC<0x3>: START M 10kb => EdenCollection, a=0kb]');
      log.read('[GC<0x3>: START M 12kb => FullCollection, a=0kb]');
      expect(log.totals).toEqual({ bytes: 1000, eden: 1, full: 1, unmeasured: 1 });
    });

    // Real logs of Bun 1.4.5 for the same program: on one CPU, and on four, where it collects concurrently.
    it('reads a real one-CPU log and a real concurrent log alike', () => {
      const totals = (name: string) => {
        const log = new GcLog();
        for (const line of readFileSync(join(import.meta.dir, 'fixtures', name), 'utf8').split('\n')) log.read(line);
        return log.totals;
      };
      const oneCpu = totals('gc-log-one-cpu.txt');
      const concurrent = totals('gc-log-concurrent.txt');
      expect(oneCpu).toEqual({ bytes: 10_543_194, eden: 10, full: 0, unmeasured: 0 });
      expect(concurrent).toMatchObject({ eden: 10, full: 0, unmeasured: 0 });
      expect(concurrent.bytes).toBeCloseTo(10_568_074, 0);
      // The same allocations, read from two formats, agree within 0.3 %.
      expect(Math.abs(concurrent.bytes - oneCpu.bytes) / oneCpu.bytes).toBeLessThan(0.003);
    });

    it('leaves the server output that is not the collection log', () => {
      const log = new GcLog();
      expect(log.read('{"severity":"INFO","message":"ready"}')).toBe(false);
      expect(log.read('request-cpu-heap {"heapSize":1,"objectCount":2}')).toBe(false);
      expect(log.totals).toEqual({ bytes: 0, eden: 0, full: 0, unmeasured: 0 });
    });
  });

  it('divides a window by the requests it served', () => {
    const before = { bytes: 1000, eden: 2, full: 1, unmeasured: 0 };
    const after = { bytes: 2_001_000, eden: 42, full: 3, unmeasured: 1 };
    expect(windowCost(1_000_000, 12_000_000, before, after)).toEqual({
      cpuUs: 12,
      bytes: 2,
      edenPer100k: 4,
      fullPer100k: 0.2,
      unlogged: 1,
    });
  });

  it('keeps the median of each measure over the rounds', () => {
    const samples = Object.fromEntries(
      SCENARIOS.map((scenario) => [scenario, [cost(11, 1800), cost(10, 1750.4), cost(30, 1760)]]),
    ) as Record<(typeof SCENARIOS)[number], ScenarioCost[]>;
    const summary = summarize(samples, [
      { bytes: 5_000_000, objects: 37_000 },
      { bytes: 5_200_000, objects: 37_100 },
      { bytes: 5_100_000, objects: 36_900 },
    ]);
    expect(summary.scenarios.health).toEqual({ cpuUs: 11, bytes: 1760, edenPer100k: 10, fullPer100k: 1, unlogged: 0 });
    expect(summary.liveHeap).toEqual({ bytes: 5_100_000, objects: 37_000 });
  });

  it('compares each configuration and scenario with the baseline, CPU and bytes apart', () => {
    const rows = compare({ bare: result(11, 1800) }, { bare: result(10, 2000), matched: result(10, 2000) });
    expect(rows).toHaveLength(SCENARIOS.length);
    expect(rows[0]).toMatchObject({ config: 'bare', scenario: 'probe', cpuDeltaPercent: 10, bytesDeltaPercent: -10 });
    expect(compare({ matched: result(11, 1800) }, undefined)[0]?.cpuDeltaPercent).toBeUndefined();
  });

  describe('the baseline', () => {
    const valid = (): Baseline => ({
      version: 3,
      method: 'test',
      recorded: {
        commit: 'abc',
        date: '2026-12-10',
        bun: '1.4.5',
        postgres: '16',
        cpus: 4,
        cpuModel: 'x',
        pinned: true,
        load1: 1,
      },
      settings: { rounds: 3, seconds: 10, allocSeconds: 5, warmup: 3, connections: 64 },
      allocMode: 'pinned-1-cpu',
      configs: { bare: result(10, 2000), matched: result(11, 2500) },
    });

    it('reads a baseline that has every configuration the run measures', () => {
      expect(readBaseline(JSON.stringify(valid()), ['bare', 'matched'])).toMatchObject({ version: 3 });
    });

    it('says why it cannot compare: missing, another version, another shape, or a configuration it lacks', () => {
      expect(readBaseline(undefined, ['bare'])).toBe('no baseline file');
      expect(readBaseline('{', ['bare'])).toBe('the baseline is not JSON');
      expect(readBaseline(JSON.stringify({ ...valid(), version: 2 }), ['bare'])).toMatch(/version 2, not 3/);
      expect(readBaseline(JSON.stringify(valid()), ['bare', 'off'])).toBe('the baseline has no off configuration');
      const { allocMode: _, ...noMode } = valid();
      expect(readBaseline(JSON.stringify(noMode), ['bare'])).toBe('the baseline records no allocation mode');
      const broken = valid();
      (broken.configs.bare as ConfigResult).scenarios.get = { cpuUs: 1 } as ScenarioCost;
      expect(readBaseline(JSON.stringify(broken), ['bare'])).toBe("the baseline's bare get is not a measure");
    });

    it('compares bytes only with a run of the same allocation mode and Bun', () => {
      expect(allocModeOf(true, 4)).toBe('pinned-1-cpu');
      expect(allocModeOf(false, 4)).toBe('unpinned-4-cpus');
      expect(allocModeOf(true, 4, true)).toBe('pinned-1-cpu-equal-cadence');
      expect(allocModeOf(false, 4, true)).toBe('unpinned-4-cpus-equal-cadence');
      // Bytes at another cadence are other bytes: never compared with the baseline.
      expect(bytesMismatch(valid(), 'pinned-1-cpu-equal-cadence', '1.4.5')).toMatch(
        /ran pinned-1-cpu, this one pinned-1-cpu-equal-cadence/,
      );
      expect(bytesMismatch(valid(), 'pinned-1-cpu', '1.4.5')).toBeUndefined();
      expect(bytesMismatch(valid(), 'unpinned-4-cpus', '1.4.5')).toMatch(/ran pinned-1-cpu, this one unpinned-4-cpus/);
      expect(bytesMismatch(valid(), 'pinned-1-cpu', '1.4.6')).toMatch(/Bun 1.4.5, this run Bun 1.4.6/);
      const rows = compare({ bare: result(11, 1800) }, valid().configs, false);
      expect(rows[0]?.cpuDeltaPercent).toBeCloseTo(10, 6);
      expect(rows[0]?.bytesDeltaPercent).toBeUndefined();
    });
  });

  it("counts a change to the bench's subject as a change of the measured code, and not one to its tooling", () => {
    const root = mkdtempSync(join(tmpdir(), 'request-cpu-dirty-'));
    try {
      const git = (...args: string[]) => {
        const run = spawnSync(['git', '-c', 'user.email=bench@example.com', '-c', 'user.name=bench', ...args], {
          cwd: root,
        });
        if (run.exitCode !== 0) throw new Error(run.stderr.toString());
      };
      const write = (path: string, text: string) => {
        mkdirSync(join(root, path, '..'), { recursive: true });
        writeFileSync(join(root, path), text);
      };
      git('init', '-q');
      write('typescript/framework/a.ts', '1');
      write('typescript/bench/request-cpu/request-cpu.ts', '1');
      write('typescript/bench/request-cpu/subject/users.ts', '1');
      git('add', '-A');
      git('commit', '-q', '-m', 'init');
      expect(measuredTreeDirty(root)).toBe(false);
      write('typescript/bench/request-cpu/request-cpu.ts', '2');
      expect(measuredTreeDirty(root)).toBe(false);
      write('typescript/bench/request-cpu/subject/users.ts', '2');
      expect(measuredTreeDirty(root)).toBe(true);
      git('checkout', '-q', '--', 'typescript/bench/request-cpu/subject/users.ts');
      write('typescript/framework/a.ts', '2');
      expect(measuredTreeDirty(root)).toBe(true);
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('runs bare, matched and the plain Bun floor unless told otherwise, and refuses an unknown configuration', () => {
    expect(parseOptions([]).configs).toEqual(['bare', 'matched', 'plain']);
    expect(parseOptions([]).allocSeconds).toBe(5);
    expect(parseOptions(['--configs', 'default,off,off']).configs).toEqual(['default', 'off']);
    expect(() => parseOptions(['--configs', 'fast'])).toThrow(/--configs/);
    expect(parseOptions([]).scenarios).toEqual([...SCENARIOS]);
    expect(parseOptions(['--configs', 'bare,matched', '--scenarios', 'wrong,head,head']).scenarios).toEqual([
      'head',
      'wrong',
    ]);
    expect(() => parseOptions(['--scenarios', 'head'])).toThrow(/without plain/);
    // The DI request scope is measured on demand, on plain too.
    expect(parseOptions(['--scenarios', 'inject,health']).scenarios).toEqual(['health', 'inject']);
    expect(() => parseOptions(['--scenarios', 'trace'])).toThrow(/--scenarios/);
    // The default run measures what a built application serves by default: its generated routes.
    expect(parseOptions([]).routes).toBe('generated');
    expect(parseOptions(['--routes', 'compiled']).routes).toBe('compiled');
    // A baseline records the routes it served; one that names none served the compiled routes.
    expect(baselineRoutes({ routes: 'generated' })).toBe('generated');
    expect(baselineRoutes({})).toBe('compiled');
    // A regression limit compares a run with a baseline of the same routes only.
    expect(routesMismatch({}, 'compiled')).toBeUndefined();
    expect(routesMismatch({ routes: 'generated' }, 'generated')).toBeUndefined();
    expect(routesMismatch({}, 'generated')).toBe(
      'the baseline was measured on the compiled routes and this run serves the generated routes: pass --routes compiled',
    );
    expect(() => parseOptions(['--routes', 'cached'])).toThrow(/--routes/);
    // plain serves its own handler: only a framework configuration serves generated routes.
    expect(servesGeneratedRoutes('generated', 'bare')).toBe(true);
    expect(servesGeneratedRoutes('generated', 'matched')).toBe(true);
    expect(servesGeneratedRoutes('generated', 'plain')).toBe(false);
    expect(servesGeneratedRoutes('compiled', 'bare')).toBe(false);
  });

  it('commits a machine-readable baseline for every scenario of bare, matched and plain', () => {
    const baseline = JSON.parse(
      readFileSync(join(import.meta.dir, '..', 'request-cpu.baseline.json'), 'utf8'),
    ) as Baseline;
    expect(readBaseline(JSON.stringify(baseline), ['bare', 'matched', 'plain'])).toEqual(baseline);
    expect(baseline.allocMode).toBe('pinned-1-cpu');
    for (const config of ['bare', 'matched', 'plain'] as const) {
      expect(CONFIGS).toContain(config);
      const measured = baseline.configs[config] as ConfigResult;
      for (const scenario of SCENARIOS) {
        expect(measured.scenarios[scenario].cpuUs).toBeGreaterThan(0);
        expect(measured.scenarios[scenario].bytes).toBeGreaterThan(0);
      }
      expect(measured.liveHeap.bytes).toBeGreaterThan(0);
    }
    expect(baseline.recorded.cpus).toBeGreaterThan(0);
  });

  it("runs its servers without the runner's Putnami variables, collector options or database binding", () => {
    expect(
      benchEnv({
        PATH: '/bin',
        BUN_OPTIONS: '--smol',
        BUN_JSC_numberOfGCMarkers: '4',
        PUTNAMI_RUNTIME_EVENTS: '2',
        DATABASE_BINDINGS: '{}',
      }),
    ).toEqual({ PATH: '/bin', BUN_OPTIONS: '--smol' });
  });

  describe('the allocation budgets', () => {
    const shapes = (bytes: number) =>
      Object.fromEntries(BUDGET_SHAPES.map((shape) => [shape, bytes])) as Record<BudgetShape, number>;
    const run = (bare: number, matched: number): BudgetRun => ({
      bytes: { bare: shapes(bare), matched: shapes(matched) },
      windows: { bare: {}, matched: {} } as BudgetRun['windows'],
    });
    const valid = (): Budgets => ({
      version: 1,
      method: 'test',
      bandPercent: 2,
      allocMode: 'pinned-1-cpu',
      bun: '1.4.5',
      hostClass: 'linux x64, 4 CPUs (x)',
      recorded: { commit: 'abc', date: '2026-12-10', cpus: 4, cpuModel: 'x', load1: 1 },
      settings: { rounds: 3, allocSeconds: 5, warmup: 3, connections: 64, maxUnloggedShare: 0.06 },
      runs: [run(990, 1200), run(1000, 1190)],
      measured: { bare: shapes(1000), matched: shapes(1200) },
      budgets: { bare: shapes(1020), matched: shapes(1224) },
      budgetsDigest: budgetsDigest({ bare: shapes(1020), matched: shapes(1224) }),
    });

    it('digests the budgets in a fixed order, so a raised budget changes the digest', () => {
      const budgets = { bare: shapes(1020), matched: shapes(1224) };
      expect(budgetsDigest(budgets)).toMatch(/^sha256:[0-9a-f]{64}$/);
      expect(budgetsDigest({ matched: shapes(1224), bare: shapes(1020) })).toBe(budgetsDigest(budgets));
      expect(budgetsDigest({ ...budgets, bare: { ...shapes(1020), get: 1021 } })).not.toBe(budgetsDigest(budgets));
      expect(readBudgets(JSON.stringify({ ...valid(), budgets: { ...budgets, bare: shapes(1100) } }))).toBe(
        'the budgets file records another digest than its budgets',
      );
    });

    it('sets a budget at the measured value plus the band, rounded up to the byte', () => {
      expect(budgetOf(1000, 2)).toBe(1020);
      expect(budgetOf(1351, 2)).toBe(1379);
      expect(budgetOf(1351, 0)).toBe(1351);
    });

    it('reads budgets that cover every shape of bare and matched, and says why it cannot otherwise', () => {
      expect(readBudgets(JSON.stringify(valid()))).toEqual(valid());
      expect(readBudgets(undefined)).toBe('no budgets file');
      expect(readBudgets('{')).toBe('the budgets file is not JSON');
      expect(readBudgets(JSON.stringify({ ...valid(), version: 2 }))).toMatch(/version 2, not 1/);
      const { bandPercent: _, ...noBand } = valid();
      expect(readBudgets(JSON.stringify(noBand))).toBe('the budgets file has no band');
      expect(readBudgets(JSON.stringify({ ...valid(), runs: [] }))).toBe(
        'the budgets file records no host class or runs',
      );
      const missing = valid();
      delete (missing.budgets.matched as Partial<Record<BudgetShape, number>>).check;
      expect(readBudgets(JSON.stringify(missing))).toBe('the budgets file has no matched check budget');
      expect(readBudgets(JSON.stringify({ ...valid(), routes: 'native' }))).toBe(
        'the budgets file records routes native, not compiled or generated',
      );
    });

    it('fails a shape over its budget with the measured value and the budget, and passes one at it', () => {
      const measured = { bare: shapes(1020), matched: { ...shapes(1200), get: 1300 } };
      const rows = checkBudgets(valid(), measured);
      expect(rows).toHaveLength(BUDGET_CONFIGS.length * BUDGET_SHAPES.length);
      const over = rows.filter((row) => row.over);
      expect(over).toEqual([{ config: 'matched', shape: 'get', bytes: 1300, budget: 1224, over: true }]);
      expect(budgetFailure(over[0] as BudgetRow)).toBe(
        'matched get: 1300 B allocated per request, over its budget of 1224 B (+6.2 %)',
      );
    });

    it('commits budgets for every shape of bare and matched, each the highest of 5 runs plus the 8 % band', () => {
      const committed = readBudgets(
        readFileSync(join(import.meta.dir, '..', 'request-cpu.budgets.baseline.json'), 'utf8'),
      ) as Budgets;
      expect(typeof committed).toBe('object');
      expect(committed.bandPercent).toBe(BUDGET_BAND_PERCENT);
      expect(BUDGET_BAND_PERCENT).toBe(8);
      expect(committed.runs).toHaveLength(5);
      expect(committed.budgetsDigest).toBe(budgetsDigest(committed.budgets));
      // The budgets hold the routes a built application serves by default.
      expect(budgetRoutes(committed)).toBe('generated');
      const decision = JSON.parse(
        readFileSync(
          join(import.meta.dir, '..', '..', '..', '..', 'decisions', 'request-allocation-budgets.json'),
          'utf8',
        ),
      ) as { check: { files: string[]; pointer: string; value: string } };
      expect(decision.check).toMatchObject({
        files: ['typescript/bench/request-cpu/request-cpu.budgets.baseline.json'],
        pointer: '/budgetsDigest',
        value: committed.budgetsDigest,
      });
      for (const config of BUDGET_CONFIGS) {
        for (const shape of BUDGET_SHAPES) {
          for (const each of committed.runs) {
            const windows = each.windows[config][shape];
            expect(windows).toHaveLength(committed.settings.rounds);
            for (const window of windows) {
              expect(window.unlogged).toBeLessThanOrEqual(committed.settings.maxUnloggedShare * window.collections);
            }
          }
          expect(committed.measured[config][shape]).toBe(
            Math.max(...committed.runs.map((each) => each.bytes[config][shape])),
          );
          expect(committed.budgets[config][shape]).toBe(
            budgetOf(committed.measured[config][shape], committed.bandPercent),
          );
        }
      }
    });

    it('compares a run with budgets measured in its allocation mode, on its Bun and on its routes only', () => {
      const run = { allocMode: 'pinned-1-cpu', bun: '1.4.5', routes: 'generated' } as const;
      const budgets = { allocMode: 'pinned-1-cpu', bun: '1.4.5', routes: 'generated' } as const;
      expect(budgetsRefusal(budgets, run)).toBeUndefined();
      expect(budgetsRefusal({ ...budgets, allocMode: 'unpinned-4-cpus' }, run)).toBe(
        'the budgets were measured unpinned-4-cpus, this host runs pinned-1-cpu',
      );
      expect(budgetsRefusal({ ...budgets, bun: '1.4.4' }, run)).toBe(
        'the budgets were measured on Bun 1.4.4, this is Bun 1.4.5',
      );
      // Budgets that name no routes were measured on the compiled routes.
      expect(budgetRoutes({})).toBe('compiled');
      expect(budgetsRefusal({ allocMode: 'pinned-1-cpu', bun: '1.4.5' }, run)).toBe(
        'the budgets were measured on the compiled routes, this run serves the generated routes',
      );
    });

    it('measures a window again when too many of its collections logged no bytes, a bounded number of times', async () => {
      let calls = 0;
      const retried: string[] = [];
      const flaky = async () => {
        calls++;
        if (calls < 3) throw new UnloggedWindow(`window ${calls}`);
        return 42;
      };
      expect(await retryUnlogged(flaky, 3, (error) => retried.push(error.message))).toBe(42);
      expect(retried).toEqual(['window 1', 'window 2']);
      calls = 0;
      const always = async () => {
        calls++;
        throw new UnloggedWindow('again');
      };
      await expect(retryUnlogged(always, 2, () => {})).rejects.toThrow('again');
      expect(calls).toBe(3);
      await expect(
        retryUnlogged(
          async () => {
            throw new Error('other');
          },
          3,
          () => {},
        ),
      ).rejects.toThrow('other');
    });

    it('pins the servers to the first CPU this process may run on and the load to the others, or says why not', () => {
      expect(parseCpuList('0-2,5')).toEqual([0, 1, 2, 5]);
      expect(parseCpuList('3')).toEqual([3]);
      expect(hostPinning('Name:\tbun\nCpus_allowed_list:\t2-4\n', 8, true)).toEqual({
        allowed: [2, 3, 4],
        canPin: true,
        serverCpu: '2',
        loadCpus: '3,4',
      });
      expect(hostPinning('', 2, true)).toMatchObject({ allowed: [0, 1], serverCpu: '0', loadCpus: '1' });
      expect(hostPinning('Cpus_allowed_list:\t1\n', 4, true)).toMatchObject({
        canPin: false,
        why: 'this process may run on 1 CPU, and pinning the server apart from its load needs 2',
      });
      expect(hostPinning('', 4, false)).toMatchObject({ canPin: false, why: 'taskset is not installed' });
    });

    it('counts a collection that logged no bytes at half the average cycle of the others', () => {
      expect(correctedBytes(1000, 10, 0)).toBe(1000);
      expect(correctedBytes(900, 10, 1)).toBe(950);
      expect(correctedBytes(900, 1, 1)).toBe(900);
    });

    it('takes the budget flags', () => {
      expect(parseOptions([]).budgetRuns).toBe(5);
      expect(parseOptions(['--budget-runs', '2']).budgetRuns).toBe(2);
      expect(parseOptions([]).maxUnloggedShare).toBe(0.05);
      expect(() => parseOptions(['--check-budgets', '--write-budgets'])).toThrow(/pass one/);
      // A budget run serves the generated routes, as a built application does, unless --routes says otherwise.
      expect(parseOptions(['--write-budgets'])).toMatchObject({ routes: 'generated', routesGiven: false });
      expect(parseOptions(['--check-budgets', '--routes', 'compiled'])).toMatchObject({
        routes: 'compiled',
        routesGiven: true,
      });
      expect(parseOptions(['--max-unlogged-share', '0.2']).maxUnloggedShare).toBe(0.2);
      expect(() => parseOptions(['--max-unlogged-share', '1'])).toThrow(/under 1/);
      expect(parseOptions(['--check-budgets']).checkBudgets).toBe(true);
      expect(parseOptions(['--write-budgets', '--budgets', 'b.json'])).toMatchObject({
        writeBudgets: true,
        budgets: 'b.json',
      });
      expect(() => parseOptions(['--budgets'])).toThrow(/--budgets needs a path/);
    });
  });
});

describe('--equal-cadence', () => {
  it('measures the allocation pass over 60 s windows unless told longer', () => {
    expect(parseOptions(['--equal-cadence']).allocSeconds).toBe(EQUAL_CADENCE_MIN_ALLOC_SECONDS);
    expect(parseOptions(['--equal-cadence', '--alloc-seconds', '90']).allocSeconds).toBe(90);
    expect(() => parseOptions(['--equal-cadence', '--alloc-seconds', '5'])).toThrow('60 or more');
  });

  it('refuses the baseline, the budgets and the CPU mode, measured at the default cadence', () => {
    for (const flag of ['--write-baseline', '--check-budgets', '--write-budgets', '--cpu']) {
      expect(() => parseOptions(['--equal-cadence', flag])).toThrow(flag);
    }
    expect(() => parseOptions(['--equal-cadence', '--max-bytes-regression-percent', '3'])).toThrow(
      '--max-bytes-regression-percent',
    );
  });
});
