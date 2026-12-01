import { describe, expect, it } from 'bun:test';
import { comparedTasks, compareResults, delta, fisherExact, incomparable, successDelta } from '../src/compare';
import { summarize } from '../src/stats';

const host = { cpuModel: 'cpu', cpus: 4 };
const dev = (samples: number[], rounds = samples.length) => ({
  kind: 'dx-bench/dev',
  version: 2,
  host,
  runner: { runner: 'cli' },
  options: { coldInstall: false, rounds },
  templates: { 'typescript-server': { summary: { build: summarize(samples) } } },
});
const agent = (overrides: Record<string, unknown> = {}) => ({
  kind: 'dx-bench/agent',
  version: 3,
  corpus: 'c',
  complete: true,
  host,
  runner: { runner: 'cli' },
  options: { mode: 'cli', runs: 3 },
  tasks: {},
  ...overrides,
});

describe('delta', () => {
  it('calls a change real only when the ranges are apart and the median moved past the larger range', () => {
    expect(delta('m', summarize([100, 110, 120]), summarize([60, 62, 64])).verdict).toBe('real');
    // Apart, but the 15-point move is within the base's 20-point range.
    expect(delta('m', summarize([100, 110, 120]), summarize([93, 95, 97])).verdict).toBe('within the spread');
    expect(delta('m', summarize([100, 110, 120]), summarize([95, 105, 115])).verdict).toBe('within the spread');
  });

  it('gives no verdict on fewer than three samples a side', () => {
    expect(delta('m', summarize([100]), summarize([99])).verdict).toBe('inconclusive');
    expect(delta('m', summarize([100, 101]), summarize([50, 51, 52])).verdict).toBe('inconclusive');
  });
});

describe('successDelta', () => {
  it('computes the two-sided p of the Fisher exact test', () => {
    expect(fisherExact(1, 3, 3, 3)).toBeCloseTo(0.4, 6);
    expect(fisherExact(0, 3, 3, 3)).toBeCloseTo(0.1, 6);
    expect(fisherExact(6, 10, 8, 10)).toBeCloseTo(0.6285, 3);
    expect(fisherExact(0, 5, 5, 5)).toBeCloseTo(0.0079, 3);
    expect(fisherExact(3, 3, 3, 3)).toBe(1);
  });

  it('calls no success change real at 3 runs a side', () => {
    for (const [a, b] of [
      [0, 3],
      [1, 3],
      [2, 3],
    ]) {
      const d = successDelta('s', { successes: a as number, decided: 3 }, { successes: b as number, decided: 3 });
      expect(d.verdict).toBe('inconclusive');
    }
  });

  it('calls a change real only at p < 0.05, whatever the run count', () => {
    expect(successDelta('s', { successes: 6, decided: 10 }, { successes: 8, decided: 10 }).verdict).toBe(
      'inconclusive',
    );
    expect(successDelta('s', { successes: 3, decided: 5 }, { successes: 5, decided: 5 }).verdict).toBe('inconclusive');
    const big = successDelta('s', { successes: 0, decided: 5 }, { successes: 5, decided: 5 });
    expect(big.verdict).toBe('real');
    expect(big.p).toBeLessThan(0.05);
    expect(successDelta('s', { successes: 3, decided: 3 }, { successes: 3, decided: 3 }).verdict).toBe(
      'within the spread',
    );
  });
});

describe('incomparable', () => {
  it('refuses dev results of another version, runner, machine, cache mode or round count', () => {
    expect(incomparable(dev([1, 2, 3]), dev([1, 2, 3]))).toEqual([]);
    const other = { ...dev([1, 2, 3]), version: 3, runner: { runner: 'bun' }, host: { cpuModel: 'x', cpus: 8 } };
    expect(incomparable(dev([1, 2, 3]), other)).toHaveLength(4);
    expect(incomparable(dev([1, 2, 3]), { ...dev([1, 2, 3]), options: { coldInstall: true, rounds: 3 } })).toHaveLength(
      1,
    );
    expect(incomparable(dev([1, 2, 3]), dev([1, 2, 3, 4, 5]))).toEqual(['the round count differs: 3 and 5']);
  });

  it('refuses agent results of another corpus, mode or run count, and incomplete ones', () => {
    expect(incomparable(agent(), agent())).toEqual([]);
    expect(incomparable(agent(), agent({ corpus: 'd', options: { mode: 'bun', runs: 5 } }))).toHaveLength(3);
    expect(incomparable(agent({ complete: false }), agent())).toEqual(['the base result is incomplete']);
  });

  it('compares the tasks of two corpora task by task when both record a digest per task', () => {
    const summary = { runs: 3, successes: 3, tokens: null, iterations: null, wallMs: null };
    const base = agent({
      corpus: 'c',
      taskDigests: { a: '1', b: '2', c: '3' },
      tasks: { a: { summary }, b: { summary }, c: { summary } },
    });
    const head = agent({
      corpus: 'd',
      taskDigests: { a: '1', b: '9', d: '4' },
      tasks: { a: { summary }, b: { summary }, d: { summary } },
    });
    expect(incomparable(base, head)).toEqual([]);
    expect(comparedTasks(base, head)).toEqual({
      compared: ['a'],
      uncompared: [
        { task: 'b', reason: 'its prompt, files or check differ between the two results' },
        { task: 'c', reason: 'only the base ran it' },
        { task: 'd', reason: 'only the head ran it' },
      ],
    });
    expect(compareResults(base, head).map((d) => d.name)).toEqual(['a success']);
    // A result without digests per task compares only with the same whole corpus.
    expect(incomparable(agent({ corpus: 'c' }), head)).toEqual([
      'the corpus differs, and the base result records no digest per task: re-run that side with this corpus (bin/agent.ts on the same tree and options) to compare task by task',
    ]);
  });
});

describe('compareResults', () => {
  it('compares the metrics two dev results share', () => {
    const [d] = compareResults(dev([100, 110, 120]), dev([60, 62, 64]));
    expect(d).toEqual({ name: 'typescript-server build', base: 110, head: 62, change: -0.436, verdict: 'real' });
  });

  it('compares the iterations two dev results share, beside their templates', () => {
    const withIteration = (edit: number[]) => ({
      ...dev([100, 110, 120]),
      iterations: { 'client-add-field': { summary: { edit: summarize(edit), builds: summarize([2, 2, 2]) } } },
    });
    const names = compareResults(withIteration([2500, 2600, 2700]), withIteration([1200, 1250, 1300])).map((d) => [
      d.name,
      d.verdict,
    ]);
    expect(names).toEqual([
      ['typescript-server build', 'within the spread'],
      ['client-add-field edit', 'real'],
      ['client-add-field builds', 'within the spread'],
    ]);
    // A result taken before iterations existed still compares its templates.
    expect(compareResults(dev([100, 110, 120]), withIteration([1, 2, 3])).map((d) => d.name)).toEqual([
      'typescript-server build',
    ]);
  });

  it('compares the success counts and measures of two agent results', () => {
    const summary = (successes: number, tokens: number[]) => ({
      runs: 3,
      unmeasured: 0,
      successes,
      tokens: summarize(tokens),
      iterations: null,
      wallMs: null,
    });
    const deltas = compareResults(
      agent({ tasks: { t: { summary: summary(2, [100, 110, 120]) } } }),
      agent({ tasks: { t: { summary: summary(3, [40, 41, 42]) } } }),
    );
    expect(deltas.map((d) => [d.name, d.verdict])).toEqual([
      ['t success', 'inconclusive'],
      ['t tokens', 'real'],
    ]);
  });
});
