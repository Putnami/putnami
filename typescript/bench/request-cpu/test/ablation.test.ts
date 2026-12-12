import { describe, expect, it } from 'bun:test';
import {
  ABLATION_AA,
  ABLATION_CONFIGS,
  ABLATION_SCENARIOS,
  ABLATIONS,
  ablationBand,
  ablationLines,
  ablationPairs,
  costRead,
  pairedCosts,
  type RoundValue,
} from '../ablation';
import { spread } from '../cpu-mode';
import { ABLATION_RUN_CONFIGS, ablationOfRounds, methodRequest, parseOptions, type ScenarioCost } from '../request-cpu';

describe('ABLATIONS', () => {
  it('holds no-op as default under another name: every default on, the request log included', () => {
    expect(ABLATIONS['no-op']).toEqual({ http: {}, logger: true });
  });
});

describe('ablationPairs', () => {
  it('reads each ablation, the A/A band and both totals, under default', () => {
    expect(ablationPairs(['default', 'default-aa', 'no-headers', 'nolog', 'bare', 'plain'])).toEqual([
      ['default', 'default-aa'],
      ['default', 'no-headers'],
      ['default', 'nolog'],
      ['default', 'bare'],
      ['bare', 'plain'],
    ]);
  });

  it('reads nothing without default, and no total whose side is missing', () => {
    expect(ablationPairs(['bare', 'plain'])).toEqual([]);
    expect(ablationPairs(['default', 'no-deadline'])).toEqual([['default', 'no-deadline']]);
  });
});

describe('pairedCosts', () => {
  const value = (round: number, server: string, scenario: string, v: number): RoundValue => ({
    round,
    server,
    scenario,
    value: v,
  });

  it('pairs the rounds, so a load that moves both sides cancels', () => {
    const values = [
      value(0, 'default', 'get', 30),
      value(0, 'no-headers', 'get', 29),
      value(1, 'default', 'get', 40),
      value(1, 'no-headers', 'get', 39),
      value(2, 'default', 'get', 50),
      value(2, 'no-headers', 'get', 49),
    ];
    const [cost] = pairedCosts(values, [['default', 'no-headers']]);
    expect(cost?.difference.median).toBe(1);
    expect(cost?.difference.medianInterval).toBe(0);
    expect(cost?.percent.median).toBeCloseTo((40 / 39 - 1) * 100, 6);
  });

  it('counts only the rounds that measured both sides, and skips a pair with none', () => {
    const values = [
      value(0, 'default', 'health', 10),
      value(1, 'default', 'health', 12),
      value(1, 'nolog', 'health', 11),
    ];
    expect(pairedCosts(values, [['default', 'nolog']])[0]?.difference.median).toBe(1);
    expect(pairedCosts(values, [['default', 'bare']])).toEqual([]);
  });
});

describe('ablationBand and costRead', () => {
  it('takes the band from default over its twin, and reads a cost outside it', () => {
    const costs = pairedCosts(
      [0, 1, 2].flatMap((round) => [
        { round, server: 'default', scenario: 'get', value: 100 + round },
        { round, server: ABLATION_AA, scenario: 'get', value: 99.5 + round },
        { round, server: 'nolog', scenario: 'get', value: 95 + round },
      ]),
      [
        ['default', ABLATION_AA],
        ['default', 'nolog'],
      ],
    );
    const band = ablationBand(costs, 'get') as number;
    expect(band).toBeCloseTo(0.5, 6);
    expect(costRead(spread([5, 5, 5]), band)).toBe(true);
    expect(costRead(spread([0.4, 0.4, 0.4]), band)).toBe(false);
    // A median outside the band but inside its own interval is not read.
    expect(costRead(spread([-3, 1, 5]), band)).toBe(false);
    expect(ablationBand(costs, 'health')).toBeUndefined();
  });

  it('prints each cost with its verdict', () => {
    const costs = pairedCosts(
      [0, 1, 2].flatMap((round) => [
        { round, server: 'default', scenario: 'get', value: 1000 },
        { round, server: ABLATION_AA, scenario: 'get', value: 1000 + round },
        { round, server: 'nolog', scenario: 'get', value: 900 },
        { round, server: 'no-headers', scenario: 'get', value: 999 },
        { round, server: 'bare', scenario: 'get', value: 999 },
      ]),
      [
        ['default', ABLATION_AA],
        ['default', 'nolog'],
        ['default', 'no-headers'],
        ['default', 'bare'],
      ],
    );
    const lines = ablationLines(costs, 'B', 0);
    // Inside the band, an option's cost is within noise; a total is read against its own interval alone.
    expect(lines.find((line) => line.includes('over no-headers'))).toEndWith('within noise');
    expect(lines.find((line) => line.includes('over bare'))).toEndWith('read');
    expect(lines[0]).toStartWith('get: A/A band');
    expect(lines.find((line) => line.startsWith('  default over default-aa'))).toEndWith('A/A');
    expect(lines.find((line) => line.includes('over nolog'))).toContain('+100 B');
    expect(lines.find((line) => line.includes('over nolog'))).toEndWith('read');
  });
});

describe('ablationOfRounds', () => {
  it('pairs the full bench samples by their round', () => {
    const cost = (bytes: number, cpuUs: number): ScenarioCost => ({
      cpuUs,
      bytes,
      edenPer100k: 0,
      fullPer100k: 0,
      unlogged: 0,
    });
    const samples = new Map([
      ['default' as const, { health: [cost(1000, 10), cost(1010, 11)] }],
      ['no-headers' as const, { health: [cost(900, 9), cost(905, 10)] }],
    ]);
    const { bytes, cpu } = ablationOfRounds(samples);
    expect(bytes[0]?.difference.median).toBe(102.5);
    expect(cpu[0]?.difference.median).toBe(1);
  });
});

describe('parseOptions --ablation', () => {
  it('runs default, its twin, every ablation, bare and plain on the four shapes', () => {
    const options = parseOptions(['--ablation']);
    expect(options.configs).toEqual([...ABLATION_RUN_CONFIGS]);
    expect(options.configs).toContain('plain');
    for (const config of ABLATION_CONFIGS) expect(options.configs).toContain(config);
    expect(options.scenarios).toEqual([...ABLATION_SCENARIOS]);
  });

  it('runs the A/A twin halfway round from default', () => {
    expect(ABLATION_RUN_CONFIGS[0]).toBe('default');
    expect(ABLATION_RUN_CONFIGS.indexOf('default-aa')).toBe(Math.floor(ABLATION_RUN_CONFIGS.length / 2));
  });

  it('keeps the CPU mode and the scenarios given', () => {
    const options = parseOptions(['--ablation', '--cpu', '--scenarios', 'health']);
    expect(options.cpu).toBe(true);
    expect(options.scenarios).toEqual(['health']);
  });

  it('refuses its own configurations named, a baseline or the budgets', () => {
    expect(() => parseOptions(['--ablation', '--configs', 'default'])).toThrow('--configs');
    expect(() => parseOptions(['--ablation', '--write-baseline'])).toThrow('--write-baseline');
    expect(() => parseOptions(['--ablation', '--check-budgets'])).toThrow('--check-budgets');
    expect(() => parseOptions(['--ablation', '--write-budgets'])).toThrow('--write-budgets');
    expect(() => parseOptions(['--ablation', '--max-regression-percent', '5'])).toThrow('--max-regression-percent');
    expect(() => parseOptions(['--ablation', '--max-bytes-regression-percent', '5'])).toThrow(
      '--max-bytes-regression-percent',
    );
    expect(() => parseOptions(['--ablation', '--baseline', 'x.json'])).toThrow('--baseline');
    expect(() => parseOptions(['--ablation', '--equal-cadence'])).toThrow('--equal-cadence');
  });

  it('refuses the method scenarios, which plain does not answer', () => {
    expect(() => parseOptions(['--ablation', '--scenarios', 'head'])).toThrow('--ablation measures plain');
  });
});

describe('methodRequest on the ablated configurations', () => {
  it('answers HEAD and OPTIONS unless the ablation switches the method handling off', () => {
    expect(methodRequest('head', 'no-headers', '/users/1').expectStatus).toBe(200);
    expect(methodRequest('options', 'nolog', '/users/1').expectStatus).toBe(204);
    expect(methodRequest('head', 'no-methods', '/users/1').expectStatus).toBe(404);
    expect(methodRequest('wrong', 'no-methods', '/users/1').expectStatus).toBe(405);
  });

  it('keeps the answers of the other configurations', () => {
    expect(methodRequest('head', 'default', '/users/1').expectStatus).toBe(200);
    expect(methodRequest('head', 'matched', '/users/1').expectStatus).toBe(200);
    expect(methodRequest('head', 'bare', '/users/1').expectStatus).toBe(404);
    expect(methodRequest('head', 'off', '/users/1').expectStatus).toBe(404);
    expect(methodRequest('wrong', 'default', '/users/1').expectStatus).toBe(405);
  });
});
