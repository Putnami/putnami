import { afterEach, beforeEach, describe, expect } from 'bun:test';
import {
  type LoggerSettings,
  loggerSettingsOf,
  readLocalLoggerSettings,
  watchLoggerSettings,
} from '../../src/logger/log-level';
import { Logger } from '../../src/logger/logger';
import {
  currentAccessSettings,
  currentLogLevel,
  directiveMayAddRecords,
  resetLoggerConfig,
  setDirectiveMayAddRecords,
  setLogLevel,
  setLogLevelCap,
  setLogLevelLimit,
  setNamedLogLevels,
} from '../../src/logger/logger.config';
import type { LogLevel } from '../../src/logger/logger.type';
import { MemorySink } from '../../src/logger/memory.logger';
import { specTest } from '../../src/spectest';

const feature = 'typescript/structured-logging';

/** The messages a logger named `name` writes, one record per level, under the current settings. */
function written(name: string | undefined): LogLevel[] {
  const sink = new MemorySink();
  const logger = new Logger([sink], name);
  for (const level of ['debug', 'info', 'warn', 'error'] as const) logger[level](level);
  return sink.entries.map((entry) => entry.message as LogLevel);
}

const settings = (patch: Partial<LoggerSettings>): LoggerSettings => ({
  level: 'info',
  levels: {},
  directiveMayAddRecords: false,
  access: { levels: {}, routes: {} },
  ...patch,
});

describe('named levels and level lowering', () => {
  let savedConfigData: string | undefined;

  beforeEach(() => {
    savedConfigData = process.env['CONFIG_DATA'];
    delete process.env['CONFIG_DATA'];
    resetLoggerConfig();
  });

  afterEach(() => {
    if (savedConfigData === undefined) delete process.env['CONFIG_DATA'];
    else process.env['CONFIG_DATA'] = savedConfigData;
    resetLoggerConfig();
  });

  specTest(
    'a logger.levels entry sets its logger level over the live level',
    { feature, requirement: 'named-levels', check: 'a-named-level-overrides-the-live-level' },
    () => {
      setLogLevel('warn');
      setNamedLogLevels({ orders: 'debug', http: 'ERROR', broken: 'verbose', other: 3 });
      expect(written('orders')).toEqual(['debug', 'info', 'warn', 'error']);
      expect(written('http')).toEqual(['error']);
      // An unknown level counts as absent: the logger follows the live level.
      expect(written('broken')).toEqual(['warn', 'error']);
      expect(written('other')).toEqual(['warn', 'error']);
      expect(written(undefined)).toEqual(['warn', 'error']);

      // A named child takes the entry of its own name.
      const sink = new MemorySink();
      new Logger([sink], 'root').named('orders').debug('shown');
      expect(sink.entries).toHaveLength(1);
      expect(new Logger([sink], 'orders').isEnabled('debug')).toBe(true);

      // setLogLevel leaves a named logger's level.
      setLogLevel('error');
      expect(written('orders')).toEqual(['debug', 'info', 'warn', 'error']);
      expect(written('root')).toEqual(['error']);

      // The level limit still applies to a named logger.
      setLogLevelLimit(() => 'warn');
      expect(written('orders')).toEqual(['warn', 'error']);
      setLogLevelLimit(undefined);

      setNamedLogLevels(undefined);
      expect(written('orders')).toEqual(['error']);
    },
  );

  specTest(
    'the watcher applies changed logger.levels, the opt-in and the access table',
    { feature, requirement: 'named-levels', check: 'the-watcher-applies-changed-named-levels' },
    async () => {
      let value = settings({ levels: { orders: 'debug' } });
      let reads = 0;
      const read = () => {
        reads++;
        return value;
      };
      const waitReads = async (n: number) => {
        const target = reads + n;
        const deadline = Date.now() + 5000;
        while (reads < target) {
          if (Date.now() > deadline) throw new Error('the watcher stopped reading');
          await Bun.sleep(5);
        }
      };

      setLogLevel('warn');
      const stop = watchLoggerSettings(0.01, read);
      expect(reads).toBe(1);
      await waitReads(3);
      // The first read only records the values.
      expect(written('orders')).toEqual(['warn', 'error']);
      expect(currentLogLevel()).toBe('warn');

      value = settings({
        levels: { orders: 'debug' },
        directiveMayAddRecords: true,
        access: { levels: { '4xx': 'off' }, routes: {} },
      });
      await waitReads(2);
      expect(written('orders')).toEqual(['debug', 'info', 'warn', 'error']);
      expect(directiveMayAddRecords()).toBe(true);
      expect(currentAccessSettings()?.levels).toEqual({ '4xx': 'off' });
      // The level did not change: the level set since start stays.
      expect(currentLogLevel()).toBe('warn');

      value = settings({ level: 'error', levels: { orders: 'debug' }, directiveMayAddRecords: true });
      await waitReads(2);
      expect(currentLogLevel()).toBe('error');

      stop();
      const after = reads;
      await Bun.sleep(50);
      expect(reads).toBe(after);

      // A failed first read applies the next read in whole.
      resetLoggerConfig();
      let fail = true;
      const flaky = () => {
        reads++;
        if (fail) throw new Error('unreadable');
        return settings({ level: 'debug', levels: { orders: 'error' } });
      };
      const stopFlaky = watchLoggerSettings(0.01, flaky);
      await waitReads(2);
      fail = false;
      await waitReads(2);
      stopFlaky();
      expect(currentLogLevel()).toBe('debug');
      expect(written('orders')).toEqual(['error']);

      // A zero interval reads nothing.
      const before = reads;
      watchLoggerSettings(0, read)();
      expect(reads).toBe(before);
    },
  );

  specTest(
    'loggerSettingsOf reads the logger block and drops malformed members',
    { feature, requirement: 'named-levels', check: 'the-watcher-applies-changed-named-levels' },
    () => {
      expect(loggerSettingsOf(undefined)).toEqual(settings({ level: '' }));
      expect(
        loggerSettingsOf({
          level: 'warn',
          levels: { orders: 'debug', bad: 1 },
          directiveMayAddRecords: 'yes',
          access: { levels: { '404': 'off', '5xx': 2 }, routes: { '/health': { '2xx': 'off' }, '/x': 'nope' } },
        }),
      ).toEqual({
        level: 'warn',
        levels: { orders: 'debug' },
        directiveMayAddRecords: false,
        access: { levels: { '404': 'off' }, routes: { '/health': { '2xx': 'off' } } },
      });

      process.env['CONFIG_DATA'] = 'logger:\n  levels:\n    orders: debug\n  directiveMayAddRecords: true\n';
      expect(readLocalLoggerSettings()).toEqual(
        settings({ level: '', levels: { orders: 'debug' }, directiveMayAddRecords: true }),
      );
    },
  );

  specTest(
    'a lowering caps every logger only under the opt-in',
    { feature, requirement: 'level-lowering', check: 'a-lowering-caps-every-logger-under-the-opt-in' },
    () => {
      setLogLevel('warn');
      setNamedLogLevels({ orders: 'error' });
      let cap: LogLevel | undefined = 'debug';
      setLogLevelCap(() => cap);
      setDirectiveMayAddRecords(true);
      expect(written(undefined)).toEqual(['debug', 'info', 'warn', 'error']);
      expect(written('orders')).toEqual(['debug', 'info', 'warn', 'error']);

      // A cap above a logger's level lowers nothing.
      cap = 'error';
      expect(written(undefined)).toEqual(['warn', 'error']);

      // The level limit still tightens on top.
      cap = 'debug';
      setLogLevelLimit(() => 'info');
      expect(written('orders')).toEqual(['info', 'warn', 'error']);
      setLogLevelLimit(undefined);

      // Once the directive ends, its cap returns undefined.
      cap = undefined;
      expect(written(undefined)).toEqual(['warn', 'error']);
      expect(written('orders')).toEqual(['error']);
    },
  );

  specTest(
    'without the opt-in a lowering changes nothing',
    { feature, requirement: 'level-lowering', check: 'a-lowering-without-the-opt-in-changes-nothing' },
    () => {
      setLogLevel('warn');
      setLogLevelCap(() => 'debug');
      expect(directiveMayAddRecords()).toBe(false);
      expect(written(undefined)).toEqual(['warn', 'error']);
      setDirectiveMayAddRecords(true);
      expect(written(undefined)).toEqual(['debug', 'info', 'warn', 'error']);
      setDirectiveMayAddRecords(false);
      expect(written(undefined)).toEqual(['warn', 'error']);
      setLogLevelCap(undefined);
      setDirectiveMayAddRecords(true);
      expect(written(undefined)).toEqual(['warn', 'error']);
    },
  );
});
