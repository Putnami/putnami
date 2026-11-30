import { describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { CronExpressionError, nextOccurrence, parseCron } from '../../src/schedule/cron';

const FEATURE = 'typescript/scheduled-jobs';

/** The occurrences after `from`, as ISO strings. */
function occurrences(expression: string, from: string, count: number, timeZone?: string): string[] {
  const schedule = parseCron(expression);
  const out: string[] = [];
  let at = new Date(from);
  for (let index = 0; index < count; index++) {
    at = nextOccurrence(schedule, at, timeZone);
    out.push(at.toISOString());
  }
  return out;
}

function sorted(values: ReadonlySet<number>): number[] {
  return [...values].sort((a, b) => a - b);
}

describe('cron expression', () => {
  specTest(
    'a field accepts wildcards, values, ranges, lists and steps',
    {
      feature: FEATURE,
      requirement: 'cron-expression',
      check: 'a-field-accepts-wildcards-values-ranges-lists-and-steps',
    },
    () => {
      const schedule = parseCron('*/15 1-3,22 10/10 * 1-5/2');
      expect(sorted(schedule.minutes)).toEqual([0, 15, 30, 45]);
      expect(sorted(schedule.hours)).toEqual([1, 2, 3, 22]);
      expect(sorted(schedule.daysOfMonth)).toEqual([10, 20, 30]);
      expect(schedule.months.size).toBe(12);
      expect(sorted(schedule.daysOfWeek)).toEqual([1, 3, 5]);
      expect(occurrences('5 * * * *', '2026-03-01T10:05:00Z', 2)).toEqual([
        '2026-03-01T11:05:00.000Z',
        '2026-03-01T12:05:00.000Z',
      ]);
    },
  );

  specTest(
    'month and weekday names and Sunday as seven are accepted',
    {
      feature: FEATURE,
      requirement: 'cron-expression',
      check: 'month-and-weekday-names-and-sunday-as-seven-are-accepted',
    },
    () => {
      const schedule = parseCron('0 0 * jan-Mar,DEC sat-7');
      expect(sorted(schedule.months)).toEqual([1, 2, 3, 12]);
      expect(sorted(schedule.daysOfWeek)).toEqual([0, 6]);
      expect(sorted(parseCron('0 0 * * 7').daysOfWeek)).toEqual([0]);
      // 2026-11-30 is a Monday: the next Sunday is 2026-12-06.
      expect(occurrences('0 9 * * SUN', '2026-11-30T00:00:00Z', 1)).toEqual(['2026-12-06T09:00:00.000Z']);
    },
  );

  specTest(
    'a macro stands for its five fields',
    { feature: FEATURE, requirement: 'cron-expression', check: 'a-macro-stands-for-its-five-fields' },
    () => {
      const from = '2026-11-30T10:30:00Z';
      expect(occurrences('@hourly', from, 1)).toEqual(occurrences('0 * * * *', from, 1));
      expect(occurrences('@daily', from, 1)).toEqual(['2026-12-01T00:00:00.000Z']);
      expect(occurrences('@midnight', from, 1)).toEqual(['2026-12-01T00:00:00.000Z']);
      expect(occurrences('@weekly', from, 1)).toEqual(['2026-12-06T00:00:00.000Z']);
      expect(occurrences('@monthly', from, 1)).toEqual(['2026-12-01T00:00:00.000Z']);
      expect(occurrences('@yearly', from, 1)).toEqual(['2027-01-01T00:00:00.000Z']);
      expect(occurrences('@annually', from, 1)).toEqual(['2027-01-01T00:00:00.000Z']);
    },
  );

  specTest(
    'a restricted day of month or day of week matches',
    { feature: FEATURE, requirement: 'cron-expression', check: 'a-restricted-day-of-month-or-day-of-week-matches' },
    () => {
      // Both restricted: the 13th or any Friday. 2026-12-04 is a Friday.
      expect(occurrences('0 0 13 * FRI', '2026-11-30T00:00:00Z', 3)).toEqual([
        '2026-12-04T00:00:00.000Z',
        '2026-12-11T00:00:00.000Z',
        '2026-12-13T00:00:00.000Z',
      ]);
      // A wildcard day of week leaves the day of month alone.
      expect(occurrences('0 0 13 * *', '2026-11-30T00:00:00Z', 1)).toEqual(['2026-12-13T00:00:00.000Z']);
      // A day of month starting with * keeps the day of week alone.
      expect(occurrences('0 0 */1 * FRI', '2026-11-30T00:00:00Z', 1)).toEqual(['2026-12-04T00:00:00.000Z']);
    },
  );
});

describe('occurrences in a time zone', () => {
  specTest(
    'the next occurrence follows the declared time zone',
    {
      feature: FEATURE,
      requirement: 'time-zone-occurrence',
      check: 'the-next-occurrence-follows-the-declared-time-zone',
    },
    () => {
      // 09:00 in Paris is 08:00 UTC in winter and 07:00 UTC in summer.
      expect(occurrences('0 9 * * *', '2026-12-01T12:00:00Z', 1, 'Europe/Paris')).toEqual(['2026-12-02T08:00:00.000Z']);
      expect(occurrences('0 9 * * *', '2026-07-01T12:00:00Z', 1, 'Europe/Paris')).toEqual(['2026-07-02T07:00:00.000Z']);
      // UTC by default; the occurrence is after the current minute.
      expect(occurrences('* * * * *', '2026-12-01T12:00:30Z', 1)).toEqual(['2026-12-01T12:01:00.000Z']);
      // A half-hour offset.
      expect(occurrences('0 0 * * *', '2026-12-01T00:00:00Z', 1, 'Asia/Kolkata')).toEqual(['2026-12-01T18:30:00.000Z']);
    },
  );

  specTest(
    'a local time skipped by daylight saving does not run',
    {
      feature: FEATURE,
      requirement: 'time-zone-occurrence',
      check: 'a-local-time-skipped-by-daylight-saving-does-not-run',
    },
    () => {
      // Paris skips 02:00-02:59 on 2026-03-29.
      expect(occurrences('30 2 * * *', '2026-03-28T12:00:00Z', 2, 'Europe/Paris')).toEqual([
        '2026-03-30T00:30:00.000Z',
        '2026-03-31T00:30:00.000Z',
      ]);
    },
  );

  specTest(
    'a local time repeated by daylight saving runs once',
    {
      feature: FEATURE,
      requirement: 'time-zone-occurrence',
      check: 'a-local-time-repeated-by-daylight-saving-runs-once',
    },
    () => {
      // Paris repeats 02:00-02:59 on 2026-10-25: 02:30 runs at its first instant only.
      expect(occurrences('30 2 * * *', '2026-10-24T12:00:00Z', 2, 'Europe/Paris')).toEqual([
        '2026-10-25T00:30:00.000Z',
        '2026-10-26T01:30:00.000Z',
      ]);
      // Every 30 minutes through the repeated hour: each local time once.
      expect(occurrences('*/30 * * * *', '2026-10-25T00:00:00Z', 4, 'Europe/Paris')).toEqual([
        '2026-10-25T00:30:00.000Z',
        '2026-10-25T02:00:00.000Z',
        '2026-10-25T02:30:00.000Z',
        '2026-10-25T03:00:00.000Z',
      ]);
    },
  );
});

describe('invalid expressions', () => {
  specTest(
    'an expression that never occurs is refused',
    { feature: FEATURE, requirement: 'invalid-declaration', check: 'an-expression-that-never-occurs-is-refused' },
    () => {
      expect(() => parseCron('0 0 30 2 *')).toThrow(
        'invalid cron expression "0 0 30 2 *": no declared month has the declared day of month, so it never occurs',
      );
      expect(() => parseCron('0 0 31 4,6,9,11 *')).toThrow(CronExpressionError);
      // February 29 occurs in a leap year.
      expect(occurrences('0 0 29 2 *', '2026-12-01T00:00:00Z', 1)).toEqual(['2028-02-29T00:00:00.000Z']);
    },
  );

  const refused: [string, string][] = [
    ['* * * *', 'it has 4 fields, a cron expression has 5'],
    ['', 'it has 0 fields'],
    ['60 * * * *', 'minute field "60" is outside 0-59'],
    ['* 24 * * *', 'hour field "24" is outside 0-23'],
    ['* * 0 * *', 'day-of-month field "0" is outside 1-31'],
    ['* * * FOO *', 'month field "FOO" is not a value'],
    ['* * * * 8', 'day-of-week field "8" is outside 0-7'],
    ['*/0 * * * *', 'minute field "*/0" has a step that is not a positive integer'],
    ['5-1 * * * *', 'minute field "5-1" is a range whose start is after its end'],
    ['1,,2 * * * *', 'minute field "1,,2" has an empty list item'],
    ['1-2-3 * * * *', 'minute field "1-2-3" is not a value or a range'],
    ['1/2/3 * * * *', 'minute field "1/2/3" has more than one step'],
  ];
  for (const [expression, reason] of refused) {
    specTest(
      `refuses "${expression}" and names the field`,
      {
        feature: FEATURE,
        requirement: 'invalid-declaration',
        check: 'an-invalid-expression-names-the-job-the-expression-and-its-field',
      },
      () => {
        expect(() => parseCron(expression)).toThrow(`invalid cron expression "${expression}": ${reason}`);
      },
    );
  }
});
