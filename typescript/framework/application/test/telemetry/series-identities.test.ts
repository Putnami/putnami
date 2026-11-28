import { describe, expect, it } from 'bun:test';
import type { TelemetryAttributes } from '../../src/telemetry/telemetry.collector';
import {
  MAX_REMEMBERED_ATTRIBUTE_SETS,
  SeriesIdentities,
  TelemetryCollector,
} from '../../src/telemetry/telemetry.collector';

const NOW = 1_700_000_000_000;

describe('attributed series identities', () => {
  it('records each attribute set into one series per name, value type and kind, with sorted frozen attributes', () => {
    const collector = new TelemetryCollector();
    for (let i = 0; i < 3; i++) {
      collector.incCounterWithAttributes('requests', 1, { route: '/a', method: 'GET', status: 200 }, NOW);
      collector.incCounterWithAttributes('requests', 1, { status: 200, method: 'GET', route: '/a' }, NOW);
      collector.incCounterWithAttributes('requests', 1, { route: '/a', method: 'GET', status: '200' }, NOW);
      collector.incCounterWithAttributes('requests', 1, { flag: true }, NOW);
      collector.incCounterWithAttributes('requests', 1, { flag: 'true' }, NOW);
      collector.incCounterWithAttributes('requests', 1, {}, NOW);
      collector.observeHistogramWithAttributes('requests', 2, { route: '/a', method: 'GET', status: 200 }, NOW);
    }

    const bucket = collector.drainAll()[0];
    const counters = bucket.counterSeries ?? [];
    expect(counters).toHaveLength(5);
    expect(counters).toContainEqual({ name: 'requests', attributes: {}, value: 3 });
    expect(counters).toContainEqual({ name: 'requests', attributes: { flag: 'true' }, value: 3 });
    expect(counters).toContainEqual({ name: 'requests', attributes: { flag: true }, value: 3 });
    expect(counters).toContainEqual({
      name: 'requests',
      attributes: { method: 'GET', route: '/a', status: '200' },
      value: 3,
    });
    expect(counters).toContainEqual({
      name: 'requests',
      attributes: { method: 'GET', route: '/a', status: 200 },
      value: 6,
    });
    for (const series of counters) {
      expect(Object.isFrozen(series.attributes)).toBe(true);
      const keys = Object.keys(series.attributes);
      expect(keys).toEqual([...keys].sort((left, right) => left.localeCompare(right)));
    }
    expect(bucket.histogramSeries).toHaveLength(1);
    expect(bucket.histogramSeries?.[0].attributes).toEqual({ method: 'GET', route: '/a', status: 200 });
    expect(bucket.histogramSeries?.[0].aggregate.count).toBe(3);
  });

  it('records into a new series after a drain of the same second', () => {
    const collector = new TelemetryCollector();
    collector.incCounterWithAttributes('requests', 1, { route: '/a' }, NOW);
    expect(collector.drainAll()[0].counterSeries).toEqual([
      { name: 'requests', attributes: { route: '/a' }, value: 1 },
    ]);

    collector.incCounterWithAttributes('requests', 1, { route: '/a' }, NOW);
    collector.observeHistogramWithAttributes('latency', 4, { route: '/a' }, NOW);
    const bucket = collector.drainAll()[0];
    expect(bucket.counterSeries).toEqual([{ name: 'requests', attributes: { route: '/a' }, value: 1 }]);
    expect(bucket.histogramSeries?.[0].aggregate.count).toBe(1);
  });

  it('gives a series first recorded with -0 the attributes of that record', () => {
    const collector = new TelemetryCollector();
    collector.incCounterWithAttributes('requests', 1, { status: 0 }, NOW);
    collector.drainAll();

    collector.incCounterWithAttributes('requests', 1, { status: -0 }, NOW);
    collector.incCounterWithAttributes('requests', 1, { status: 0 }, NOW);
    const [series] = collector.drainAll()[0].counterSeries ?? [];
    expect(Object.is(series.attributes['status'], -0)).toBe(true);
    expect(series.value).toBe(2);
  });

  it('keys a series by the content of a value that is not a string, number or boolean on each record', () => {
    const collector = new TelemetryCollector();
    const tags = ['a'];
    collector.incCounterWithAttributes('requests', 1, { tags } as never, NOW);
    tags.push('b');
    collector.incCounterWithAttributes('requests', 1, { tags } as never, NOW);

    const series = collector.drainAll()[0].counterSeries ?? [];
    expect(series.map((entry) => entry.value)).toEqual([1, 1]);
  });

  it('keys a series by own attributes only, as an inherited enumerable key is not one', () => {
    const collector = new TelemetryCollector();
    collector.incCounterWithAttributes('requests', 1, { route: '/a' }, NOW);
    const inheriting = Object.assign(Object.create({ inherited: 'x' }) as object, { route: '/a' });
    collector.incCounterWithAttributes('requests', 1, inheriting as never, NOW);
    collector.incCounterWithAttributes('requests', 1, { route: '/a' }, NOW);

    expect(collector.drainAll()[0].counterSeries).toEqual([
      { name: 'requests', attributes: { route: '/a' }, value: 3 },
    ]);
  });

  it('remembers at most its limit of attribute sets and keeps each identity exact past it', () => {
    const identities = new SeriesIdentities('c', 3);
    for (let i = 0; i < 10; i++) {
      const identity = identities.of('requests', { route: `/r${i % 5}`, method: 'GET' });
      expect(identity.key).toBe(`c\0requests\0${JSON.stringify({ method: 'GET', route: `/r${i % 5}` })}`);
      expect(identity.attributes).toEqual({ method: 'GET', route: `/r${i % 5}` });
      expect(identities.size).toBeLessThanOrEqual(3);
    }

    const bounded = new SeriesIdentities('h');
    for (let i = 0; i < MAX_REMEMBERED_ATTRIBUTE_SETS + 10; i++) bounded.of('requests', { route: `/r${i}` });
    expect(bounded.size).toBeLessThanOrEqual(MAX_REMEMBERED_ATTRIBUTE_SETS);
  });

  it('answers a remembered attribute set with the identity it computed first', () => {
    const identities = new SeriesIdentities('c');
    const first = identities.of('requests', { route: '/a', status: 200 });
    expect(identities.of('requests', { route: '/a', status: 200 })).toBe(first);
    expect(identities.of('requests', { route: '/a', status: 201 })).not.toBe(first);
    expect(identities.of('other', { route: '/a', status: 200 })).not.toBe(first);
    expect(identities.size).toBe(3);
  });
});

/** The identity every record computed before the memo: sort and freeze the attributes, then serialize them. */
function computed(kind: string, name: string, attributes: TelemetryAttributes): { attributes: object; key: string } {
  const normalized = Object.freeze(
    Object.fromEntries(Object.entries(attributes).sort(([left], [right]) => left.localeCompare(right))),
  );
  return { attributes: normalized, key: `${kind}\0${name}\0${JSON.stringify(normalized)}` };
}

describe('series identities against the computation they memoize', () => {
  const shared = { a: 1, b: 2 };
  const nullPrototype = Object.assign(Object.create(null) as object, { b: 'x', a: 'y' }) as TelemetryAttributes;
  /** Attribute sets in the order they are recorded: each one follows sets it overlaps with. */
  const sequence: [string, TelemetryAttributes][] = [
    ['prefix then superset: the prefix', { a: 1 }],
    ['prefix then superset: the superset', { a: 1, b: 2 }],
    ['superset then prefix: the superset', { a: 1, b: 2, c: 3 }],
    ['superset then prefix: the prefix', { a: 1, b: 2 }],
    ['the first key alone', { a: 1 }],
    ['the empty set', {}],
    ['NaN', { value: Number.NaN }],
    ['NaN again', { value: Number.NaN }],
    ['Infinity', { value: Number.POSITIVE_INFINITY }],
    ['-Infinity', { value: Number.NEGATIVE_INFINITY }],
    ['Infinity again', { value: Number.POSITIVE_INFINITY }],
    ['a remembered set, first object', shared],
    ['a remembered set, the same object', shared],
    ['a remembered set, a different equal object', { a: 1, b: 2 }],
    ['an undefined value', { a: undefined } as never],
    ['an undefined value next to a defined one', { a: 1, b: undefined } as never],
    ['an undefined value again', { a: undefined } as never],
    ['a null-prototype object', nullPrototype],
    ['a null-prototype object again', nullPrototype],
    ['a null-prototype object, equal, with a prototype', { b: 'x', a: 'y' }],
    ['0', { status: 0 }],
    ['-0', { status: -0 }],
    ['0 after -0', { status: 0 }],
    ['-0 after 0', { status: -0 }],
    ['the same keys in another order', { b: 2, a: 1 }],
    ['the same keys in the first order', { a: 1, b: 2 }],
    ['the same keys in a third order', { c: 3, a: 1, b: 2 }],
    ['a number and its string', { status: 200 }],
    ['a number and its string, the string', { status: '200' }],
    ['a boolean and its string', { flag: true }],
    ['a boolean and its string, the string', { flag: 'true' }],
  ];

  for (const [label, limit] of [
    ['the default limit', undefined],
    ['a limit of 2, which clears the memory along the way', 2],
    ['a limit of 1', 1],
  ] as const) {
    it(`gives the attributes and key the computation gives, with ${label}`, () => {
      for (const name of ['requests', 'other']) {
        const identities = limit === undefined ? new SeriesIdentities('c') : new SeriesIdentities('c', limit);
        // Two rounds: the second one is answered from memory where the set is remembered.
        const answered: unknown[] = [];
        const expected: unknown[] = [];
        for (let round = 0; round < 2; round++) {
          for (const [description, attributes] of sequence) {
            const identity = identities.of(name, attributes);
            const computation = computed('c', name, attributes);
            answered.push([
              `${description}, round ${round}`,
              identity.key,
              identity.attributes,
              Object.keys(identity.attributes),
              Object.isFrozen(identity.attributes),
            ]);
            expected.push([
              `${description}, round ${round}`,
              computation.key,
              computation.attributes,
              Object.keys(computation.attributes),
              true,
            ]);
            if (limit !== undefined) expect(identities.size).toBeLessThanOrEqual(limit);
          }
        }
        expect(answered).toEqual(expected);
      }
    });
  }

  it('keeps the sign of a zero and the type of a value in the attributes it answers', () => {
    const identities = new SeriesIdentities('c');
    identities.of('requests', { status: 0 });
    expect(Object.is(identities.of('requests', { status: -0 }).attributes['status'], -0)).toBe(true);
    expect(Object.is(identities.of('requests', { status: 0 }).attributes['status'], 0)).toBe(true);
    identities.of('requests', { status: 200 });
    expect(identities.of('requests', { status: '200' }).attributes).toEqual({ status: '200' });
    expect(identities.of('requests', { status: 200 }).attributes).toEqual({ status: 200 });
    expect(identities.of('requests', { a: 1 }).key).not.toBe(identities.of('requests', { a: 1, b: 2 }).key);
  });
});
