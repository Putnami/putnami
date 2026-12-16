import { afterEach, beforeEach, describe, expect } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import {
  Logger,
  type LogLevel,
  resetLoggerConfig,
  setAccessSettings,
  setDirectiveMayAddRecords,
  setLogLevel,
  setNamedLogLevels,
} from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemorySink } from '@putnami/runtime/testing';
import {
  ACCESS_LEVELS,
  type AccessTable,
  accessTableFromConfig,
  DEFAULT_ACCESS_TABLE,
  hasAccessRoutes,
  parseLogAccess,
  requestAccessLevel,
  resolveAccessLevel,
  setAccessDirective,
} from '../../src/http/access-level';
import { DirectiveReceiver, getDirectiveReceiver } from '../../src/telemetry/export-directive';

interface AccessCase {
  name: string;
  status: number;
  route?: Record<string, string>;
  service?: Record<string, string>;
  directive?: string;
  mayAddRecords?: boolean;
  level: string;
}

interface LoweringEvent {
  atSecond: number;
  directive?: string;
  logger?: string;
  record?: LogLevel;
  emitted?: boolean;
}

interface RequestLogsFixture {
  levels: string[];
  defaults: Record<string, string>;
  accessCases: AccessCase[];
  loweringScenarios: Array<{
    name: string;
    level: LogLevel;
    levels: Record<string, string>;
    mayAddRecords: boolean;
    events: LoweringEvent[];
  }>;
}

const fixture = JSON.parse(
  readFileSync(
    join(import.meta.dir, '../../../../../protocols/telemetry/fixtures/conventions/request-logs.json'),
    'utf8',
  ),
) as RequestLogsFixture;

const feature = 'telemetry/request-logs';

/** The `log-access` table of `value`, which a fixture case writes valid. */
function directiveTable(value: string | undefined): AccessTable | undefined {
  if (value === undefined) return undefined;
  const table = parseLogAccess(value);
  if (!table) throw new Error(`the fixture directive ${value} is void`);
  return table;
}

/** A clock a test moves by hand. */
class TestClock {
  constructor(public ms = 0) {}
  readonly now = (): number => this.ms;
}

describe('request logs', () => {
  beforeEach(() => resetLoggerConfig());
  afterEach(() => {
    resetLoggerConfig();
    setAccessDirective(undefined);
  });

  specTest(
    'resolves every fixture access level',
    { feature, requirement: 'access-level-lookup', check: 'the-typescript-runtime-resolves-the-fixture-access-levels' },
    () => {
      expect(fixture.levels).toEqual([...ACCESS_LEVELS]);
      expect(fixture.defaults).toEqual(Object.fromEntries(DEFAULT_ACCESS_TABLE));
      expect(fixture.accessCases.length).toBeGreaterThan(0);
      for (const c of fixture.accessCases) {
        const level = resolveAccessLevel(
          c.status,
          directiveTable(c.directive),
          c.route && accessTableFromConfig(c.route),
          c.service && accessTableFromConfig(c.service),
          c.mayAddRecords ?? false,
        );
        expect<AccessCase>({ ...c, level }).toEqual(c);
      }
      // A config table drops what it cannot read.
      expect(
        Object.fromEntries(accessTableFromConfig({ '4XX': ' Warn ', '600': 'info', '404': 'trace', '2xx': 1 })),
      ).toEqual({
        '4xx': 'warn',
      });
    },
  );

  specTest(
    'a received log-access steers the access level until its ttl',
    {
      feature,
      requirement: 'log-access-directive',
      check: 'the-typescript-runtime-applies-the-fixture-access-directives',
    },
    () => {
      const clock = new TestClock();
      const receiver = new DirectiveReceiver(clock.now);
      expect(getDirectiveReceiver()).toBeDefined();
      for (const c of fixture.accessCases) {
        resetLoggerConfig();
        setAccessDirective(undefined);
        setAccessSettings({
          levels: c.service,
          routes: c.route ? { '/case': c.route } : undefined,
        });
        setDirectiveMayAddRecords(c.mayAddRecords ?? false);
        clock.ms += 1_000_000;
        if (c.directive !== undefined) receiver.receive(`log-access=${c.directive}, ttl=10`);
        expect<AccessCase>({ ...c, level: requestAccessLevel(c.status, '/case') }).toEqual(c);
        expect(hasAccessRoutes()).toBe(c.route !== undefined);
        // Once the ttl ends, the service's tables decide again.
        clock.ms += 10_000;
        const own = resolveAccessLevel(
          c.status,
          undefined,
          c.route && accessTableFromConfig(c.route),
          c.service && accessTableFromConfig(c.service),
          false,
        );
        expect(requestAccessLevel(c.status, '/case')).toBe(own);
      }

      // A void directive leaves the table in force.
      resetLoggerConfig();
      clock.ms += 1_000_000;
      receiver.receive('log-access=4xx:off, ttl=60');
      receiver.receive('log-access=4xx:loud, ttl=60');
      expect(requestAccessLevel(404, '/')).toBe('off');
    },
  );

  specTest(
    'a received log-level-lower follows every fixture scenario',
    {
      feature,
      requirement: 'log-level-lower-directive',
      check: 'the-typescript-runtime-applies-the-fixture-lowering-directives',
    },
    () => {
      expect(fixture.loweringScenarios.length).toBeGreaterThan(0);
      for (const scenario of fixture.loweringScenarios) {
        resetLoggerConfig();
        setLogLevel(scenario.level);
        setNamedLogLevels(scenario.levels);
        setDirectiveMayAddRecords(scenario.mayAddRecords);
        const clock = new TestClock();
        const receiver = new DirectiveReceiver(clock.now);
        const sink = new MemorySink();
        const got = scenario.events.map((event) => {
          clock.ms = event.atSecond * 1000;
          if (event.directive !== undefined) {
            receiver.receive(event.directive);
            return event;
          }
          const before = sink.entries.length;
          new Logger([sink], event.logger || undefined)[event.record ?? 'info']('record');
          return { ...event, emitted: sink.entries.length > before };
        });
        expect({ name: scenario.name, events: got }).toEqual({ name: scenario.name, events: scenario.events });
      }
    },
  );
});
