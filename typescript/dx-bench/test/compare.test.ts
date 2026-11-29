import { describe, expect, it } from 'bun:test';
import { compareResults, delta, incomparable, successDelta } from '../src/compare';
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
  it('calls one run flipping inconclusive and a larger difference real', () => {
    expect(successDelta('s', { successes: 2, decided: 3 }, { successes: 3, decided: 3 }).verdict).toBe('inconclusive');
    expect(successDelta('s', { successes: 1, decided: 3 }, { successes: 3, decided: 3 }).verdict).toBe('real');
    expect(successDelta('s', { successes: 3, decided: 3 }, { successes: 3, decided: 3 }).verdict).toBe(
      'within the spread',
    );
  });

  it('gives no verdict on different or too few decided runs', () => {
    expect(successDelta('s', { successes: 0, decided: 3 }, { successes: 2, decided: 2 }).verdict).toBe('inconclusive');
    expect(successDelta('s', { successes: 0, decided: 2 }, { successes: 2, decided: 2 }).verdict).toBe('inconclusive');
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
});

describe('compareResults', () => {
  it('compares the metrics two dev results share', () => {
    const [d] = compareResults(dev([100, 110, 120]), dev([60, 62, 64]));
    expect(d).toEqual({ name: 'typescript-server build', base: 110, head: 62, change: -0.436, verdict: 'real' });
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
