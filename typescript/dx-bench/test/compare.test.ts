import { describe, expect, it } from 'bun:test';
import { compareResults, delta, incomparable } from '../src/compare';
import { summarize } from '../src/stats';

const host = { cpuModel: 'cpu', cpus: 4 };
const dev = (samples: number[]) => ({
  kind: 'dx-bench/dev',
  version: 2,
  host,
  runner: { runner: 'cli' },
  options: { coldInstall: false },
  templates: { 'typescript-server': { summary: { build: summarize(samples) } } },
});

describe('compare', () => {
  it('calls a change real only when the two ranges are apart', () => {
    expect(delta('m', summarize([100, 110, 120]), summarize([80, 85, 90])).real).toBe(true);
    expect(delta('m', summarize([100, 110, 120]), summarize([95, 105, 115])).real).toBe(false);
    expect(delta('m', summarize([100, 100, 100]), summarize([50, 50, 50])).change).toBe(-0.5);
  });

  it('compares the metrics two dev results share', () => {
    const [d] = compareResults(dev([100, 110, 120]), dev([60, 62, 64]));
    expect(d).toEqual({ name: 'typescript-server build', base: 110, head: 62, change: -0.436, real: true });
  });

  it('refuses results of another version, runner, machine or cache mode', () => {
    expect(incomparable(dev([1]), dev([1]))).toEqual([]);
    const other = { ...dev([1]), version: 3, runner: { runner: 'bun' }, host: { cpuModel: 'x', cpus: 8 } };
    expect(incomparable(dev([1]), other)).toHaveLength(4);
    expect(incomparable(dev([1]), { ...dev([1]), options: { coldInstall: true } })).toHaveLength(1);
  });

  it('refuses agent results of another corpus or mode', () => {
    const agent = (corpus: string, mode: string) => ({
      kind: 'dx-bench/agent',
      version: 3,
      corpus,
      host,
      runner: { runner: 'cli' },
      options: { mode },
      tasks: {},
    });
    expect(incomparable(agent('a', 'cli'), agent('a', 'cli'))).toEqual([]);
    expect(incomparable(agent('a', 'cli'), agent('b', 'bun'))).toHaveLength(2);
  });
});
