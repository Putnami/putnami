import { afterEach, describe, expect, it, spyOn } from 'bun:test';
import { startTelemetrySpan, type TelemetryTraceContext } from '../../src/telemetry/client-telemetry';
import { TelemetryCollector } from '../../src/telemetry/telemetry.collector';
import { clearCollector, setCollector } from '../../src/telemetry/telemetry.utils';

/** A sampled parent: its child records without asking a trace sampler. */
const SAMPLED_PARENT = { traceId: '4bf92f3577b34da6a3ce929d0e0e4736', spanId: '00f067aa0ba902b7', traceFlags: '01' };

describe('span IDs and timestamps', () => {
  let collector: TelemetryCollector | undefined;

  afterEach(() => {
    if (collector) clearCollector(collector);
    collector = undefined;
  });

  it('gives each span a trace ID of 32 and a span ID of 16 lowercase hex digits, none twice', () => {
    const traceIds = new Set<string>();
    const spanIds = new Set<string>();
    // 2000 root spans draw 48000 random bytes: many batches of the pool.
    for (let i = 0; i < 2000; i++) {
      const { context } = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true });
      expect(context.traceId).toMatch(/^[0-9a-f]{32}$/);
      expect(context.spanId).toMatch(/^[0-9a-f]{16}$/);
      traceIds.add(context.traceId);
      spanIds.add(context.spanId);
    }
    expect(traceIds.size).toBe(2000);
    expect(spanIds.size).toBe(2000);
    // Every hex digit appears in both positions of a byte: the IDs carry random bytes.
    const digits = [...traceIds].join('');
    for (const digit of '0123456789abcdef') expect(digits.includes(digit)).toBe(true);
  });

  it('hands out consecutive, non-overlapping windows of the random pool and refills it exactly at its end', () => {
    // Each fill writes byte i as (i + 7 * fill number) mod 256, so a window of the pool names its offset and its fill.
    let fills = 0;
    const random = spyOn(crypto, 'getRandomValues').mockImplementation(((target: Uint8Array) => {
      const shift = 7 * fills++;
      for (let i = 0; i < target.length; i++) target[i] = (i + shift) & 0xff;
      return target;
    }) as never);
    const window = (fill: number, start: number, length: number): string =>
      Array.from({ length }, (_, i) => ((start + i + 7 * fill) & 0xff).toString(16).padStart(2, '0')).join('');
    try {
      // A root span draws 16 bytes for its trace ID, then 8 for its span ID. The pool is shared by every test of this
      // process, so its offset depends on what ran before. Reach a known state: draw roots until a refill happens
      // inside a trace ID. A refill can also happen inside a span ID, when a root starts 16 bytes before the end of the
      // pool; the roots after it then reach a refill inside a trace ID within one more pool.
      let first: TelemetryTraceContext | undefined;
      for (let i = 0; i < 3 * 171 && !first; i++) {
        const before = random.mock.calls.length;
        const { context } = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true });
        if (random.mock.calls.length > before && context.traceId === window(before, 0, 16)) first = context;
      }
      if (!first) throw new Error('no refill happened inside a trace ID');
      const fill = random.mock.calls.length - 1;
      expect(random.mock.calls[fill][0]).toHaveLength(4096);
      expect(first.spanId).toBe(window(fill, 16, 8));

      // Roots 2 to 170 take the windows 24 bytes apart, and none of them refills the pool.
      for (let root = 1; root < 170; root++) {
        const { context } = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true });
        expect(context.traceId).toBe(window(fill, root * 24, 16));
        expect(context.spanId).toBe(window(fill, root * 24 + 16, 8));
      }
      expect(random.mock.calls.length).toBe(fill + 1);

      // The 171st root starts at byte 4080: its trace ID takes the last 16 bytes, its span ID needs 8 more and refills.
      const last = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true }).context;
      expect(random.mock.calls.length).toBe(fill + 2);
      expect(last.traceId).toBe(window(fill, 4080, 16));
      expect(last.spanId).toBe(window(fill + 1, 0, 8));

      // The next root continues right after the span ID, in the new fill.
      const next = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true }).context;
      expect(random.mock.calls.length).toBe(fill + 2);
      expect(next.traceId).toBe(window(fill + 1, 8, 16));
      expect(next.spanId).toBe(window(fill + 1, 24, 8));
    } finally {
      random.mockRestore();
      // The pool still holds the deterministic fill, whose bytes repeat every 256: draw roots until a real refill, so
      // the tests that run after this one in the same process draw random IDs.
      const real = spyOn(crypto, 'getRandomValues');
      try {
        for (let i = 0; i < 171 && real.mock.calls.length === 0; i++) {
          startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true });
        }
        expect(real.mock.calls.length).toBe(1);
      } finally {
        real.mockRestore();
      }
    }
  });

  it('records the start and end of a sampled span in nanoseconds since the epoch', () => {
    collector = new TelemetryCollector();
    setCollector(collector);
    const clock = spyOn(Date, 'now');
    try {
      for (const [start, end] of [
        [1_700_000_000_123, 1_700_000_000_456],
        [0, 1],
        [Number.MAX_SAFE_INTEGER, Number.MAX_SAFE_INTEGER + 1],
      ]) {
        clock.mockReturnValue(start);
        const span = startTelemetrySpan({ name: 'step', kind: 'internal', remoteContext: SAMPLED_PARENT });
        clock.mockReturnValue(end);
        span.finish();
        const [record] = collector.drainSpans();
        expect(record.startTimeUnixNano).toBe((BigInt(start) * 1_000_000n).toString());
        expect(record.endTimeUnixNano).toBe((BigInt(end) * 1_000_000n).toString());
      }
    } finally {
      clock.mockRestore();
    }
  });
});
