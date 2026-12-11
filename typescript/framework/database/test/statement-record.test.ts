import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { TelemetryCollector, setCollector } from '@putnami/application';
import { drainMetrics } from '@putnami/application/testing';
import {
  currentLogLevel,
  type LogLevel,
  Logger,
  observeLogRecords,
  resetDefaultLogger,
  setLogLevel,
  setRootLogger,
} from '@putnami/runtime';
import { MemoryLogger, MemorySink } from '@putnami/runtime/testing';
import type { QueryMetrics } from '../src/observability';
import { recordStatement } from '../src/observability/statement-record';

/** A find that read one row, whose duration nothing has read yet. */
const unread = (): QueryMetrics => ({ operation: 'find', table: 'users', duration: 0, rowCount: 1 });

/** A start 5 ms before now: a duration read from the clock is at least 5. */
const fiveMsAgo = (): number => performance.now() - 5;

/** The `database` group of a record. */
function databaseGroup(entry: { data?: unknown[] } | undefined): Record<string, unknown> | undefined {
  return (entry?.data?.[0] as Record<string, unknown> | undefined)?.['database'] as Record<string, unknown> | undefined;
}

describe('the record of a statement', () => {
  let level: LogLevel;
  let seen: string[];
  let stopObserving: () => void;

  beforeEach(() => {
    level = currentLogLevel();
    setLogLevel('info');
    seen = [];
    stopObserving = observeLogRecords((recordLevel, outcome) => {
      seen.push(`${recordLevel}:${outcome}`);
    });
  });

  afterEach(() => {
    stopObserving();
    setLogLevel(level);
    setCollector(undefined);
    resetDefaultLogger();
  });

  it('reads no clock when nothing reads its duration, and its dropped DEBUG record is still counted', () => {
    setRootLogger(new Logger([]));
    const metrics = unread();

    recordStatement(metrics, fiveMsAgo(), 0, undefined);

    expect(metrics.duration).toBe(0);
    expect(seen).toEqual(['debug:dropped']);
  });

  it('records its metrics with the duration it reads under a collector', () => {
    setRootLogger(new Logger([]));
    const collector = new TelemetryCollector();
    setCollector(collector);
    const metrics = unread();

    recordStatement(metrics, fiveMsAgo(), 0, undefined);

    expect(metrics.duration).toBeGreaterThanOrEqual(5);
    const bucket = drainMetrics(collector);
    expect(bucket.counters['sql.find.users']).toBe(1);
    expect(bucket.histograms['sql.find.users.duration']?.sum).toBe(metrics.duration);
    expect(bucket.histograms['sql.query.duration']?.sum).toBe(metrics.duration);
    expect(seen).toEqual(['debug:dropped']);
  });

  it('writes the duration it reads in its DEBUG record when the logger writes DEBUG records', () => {
    const logger = new MemoryLogger();
    setRootLogger(logger);
    const metrics = unread();

    recordStatement(metrics, fiveMsAgo(), 0, undefined);

    expect(metrics.duration).toBeGreaterThanOrEqual(5);
    expect(logger.entries).toHaveLength(1);
    expect(logger.entries[0]?.message).toBe('query executed');
    expect(databaseGroup(logger.entries[0])?.['durationMs']).toBe(Math.round(metrics.duration));
  });

  it('reads its duration for a slow-query threshold, and records the slow query past it', () => {
    const logger = new MemoryLogger();
    setRootLogger(logger);
    const metrics = unread();

    recordStatement(metrics, fiveMsAgo(), 1, undefined);

    expect(metrics.duration).toBeGreaterThanOrEqual(5);
    expect(logger.entries.map((entry) => entry.message)).toEqual(['query executed', 'slow query']);
  });

  it('reads its duration for a slow-query threshold alone, with no collector and no DEBUG record written', () => {
    const sink = new MemorySink();
    setRootLogger(new Logger([sink]));
    const metrics = unread();

    recordStatement(metrics, fiveMsAgo(), 1, undefined);

    expect(metrics.duration).toBeGreaterThanOrEqual(5);
    expect(sink.entries.map((entry) => entry.message)).toEqual(['slow query']);
    expect(seen).toEqual(['debug:dropped', 'warn:emitted']);
  });
});
