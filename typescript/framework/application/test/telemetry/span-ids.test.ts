import { afterEach, describe, expect, it, spyOn } from 'bun:test';
import { startTelemetrySpan } from '../../src/telemetry/client-telemetry';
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
      // A root span draws 16 bytes for its trace ID, then 8 for its span ID. Reach a known state: draw roots until the
      // pool refills, which happens inside the trace ID of the last one drawn.
      let first = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true }).context;
      for (let i = 0; i < 171 && random.mock.calls.length === 0; i++) {
        first = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true }).context;
      }
      expect(random.mock.calls.length).toBe(1);
      expect(random.mock.calls[0][0]).toHaveLength(4096);
      const fill = 0;
      expect(first.traceId).toBe(window(fill, 0, 16));
      expect(first.spanId).toBe(window(fill, 16, 8));

      // Roots 2 to 170 take the windows 24 bytes apart, and none of them refills the pool.
      for (let root = 1; root < 170; root++) {
        const { context } = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true });
        expect(context.traceId).toBe(window(fill, root * 24, 16));
        expect(context.spanId).toBe(window(fill, root * 24 + 16, 8));
      }
      expect(random.mock.calls.length).toBe(1);

      // The 171st root starts at byte 4080: its trace ID takes the last 16 bytes, its span ID needs 8 more and refills.
      const last = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true }).context;
      expect(random.mock.calls.length).toBe(2);
      expect(last.traceId).toBe(window(fill, 4080, 16));
      expect(last.spanId).toBe(window(1, 0, 8));

      // The next root continues right after the span ID, in the new fill.
      const next = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true }).context;
      expect(random.mock.calls.length).toBe(2);
      expect(next.traceId).toBe(window(1, 8, 16));
      expect(next.spanId).toBe(window(1, 24, 8));
    } finally {
      random.mockRestore();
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
