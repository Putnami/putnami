/**
 * Five-field cron expressions and their occurrences in an IANA time zone.
 *
 * Fields: minute (0-59), hour (0-23), day of month (1-31), month (1-12 or
 * JAN-DEC) and day of week (0-7 or SUN-SAT, 0 and 7 both Sunday). Each field
 * is a comma list of `*`, a value, a range `a-b`, or either with a `/step`;
 * `a/step` runs from `a` to the end of the field. When the day of month and
 * the day of week are both restricted (neither starts with `*`), a day matching
 * either one matches.
 */

/** A cron expression or a time zone that cannot be scheduled. */
export class CronExpressionError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'CronExpressionError';
  }
}

interface FieldSpec {
  readonly name: string;
  readonly min: number;
  readonly max: number;
  readonly names?: readonly string[];
}

const MONTH_NAMES = ['JAN', 'FEB', 'MAR', 'APR', 'MAY', 'JUN', 'JUL', 'AUG', 'SEP', 'OCT', 'NOV', 'DEC'];
const DAY_NAMES = ['SUN', 'MON', 'TUE', 'WED', 'THU', 'FRI', 'SAT'];

const FIELDS: readonly FieldSpec[] = [
  { name: 'minute', min: 0, max: 59 },
  { name: 'hour', min: 0, max: 23 },
  { name: 'day-of-month', min: 1, max: 31 },
  { name: 'month', min: 1, max: 12, names: MONTH_NAMES },
  { name: 'day-of-week', min: 0, max: 7, names: DAY_NAMES },
];

const MACROS: Readonly<Record<string, string>> = {
  '@yearly': '0 0 1 1 *',
  '@annually': '0 0 1 1 *',
  '@monthly': '0 0 1 * *',
  '@weekly': '0 0 * * 0',
  '@daily': '0 0 * * *',
  '@midnight': '0 0 * * *',
  '@hourly': '0 * * * *',
};

/** The longest day of each month, February counted in a leap year. */
const MONTH_MAX_DAYS = [31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];

/** The farthest the occurrence search looks ahead, in days: beyond eight years, which a February 29 needs. */
const SEARCH_HORIZON_DAYS = 366 * 9;

const MINUTE_MS = 60_000;

/** A parsed five-field cron expression. */
export interface CronSchedule {
  /** The expression as declared. */
  readonly expression: string;
  readonly minutes: ReadonlySet<number>;
  readonly hours: ReadonlySet<number>;
  readonly daysOfMonth: ReadonlySet<number>;
  readonly months: ReadonlySet<number>;
  /** 0 to 6, Sunday 0. */
  readonly daysOfWeek: ReadonlySet<number>;
  readonly dayOfMonthRestricted: boolean;
  readonly dayOfWeekRestricted: boolean;
}

function parseValue(text: string, spec: FieldSpec, expression: string): number {
  if (/^\d+$/.test(text)) {
    const value = Number(text);
    if (value < spec.min || value > spec.max) {
      throw fieldError(expression, spec, text, `is outside ${spec.min}-${spec.max}`);
    }
    return value;
  }
  const index = spec.names?.indexOf(text.toUpperCase()) ?? -1;
  if (index < 0) throw fieldError(expression, spec, text, 'is not a value');
  return spec.name === 'month' ? index + 1 : index;
}

function fieldError(expression: string, spec: FieldSpec, text: string, reason: string): CronExpressionError {
  return new CronExpressionError(`invalid cron expression "${expression}": ${spec.name} field "${text}" ${reason}`);
}

function parseStep(item: string, stepText: string | undefined, spec: FieldSpec, expression: string): number {
  if (stepText === undefined) return 1;
  if (!/^\d+$/.test(stepText) || Number(stepText) === 0) {
    throw fieldError(expression, spec, item, 'has a step that is not a positive integer');
  }
  return Number(stepText);
}

/** The bounds of one list item: `*`, a value, a range, or a value a step runs from. */
function parseBounds(
  item: string,
  range: string,
  stepped: boolean,
  spec: FieldSpec,
  expression: string,
): [number, number] {
  if (range === '*') return [spec.min, spec.max];
  const [lowText, highText, ...extra] = range.split('-');
  if (extra.length > 0 || lowText === '' || lowText === undefined || highText === '') {
    throw fieldError(expression, spec, item, 'is not a value or a range');
  }
  const low = parseValue(lowText, spec, expression);
  if (highText === undefined) return [low, stepped ? spec.max : low];
  const high = parseValue(highText, spec, expression);
  if (low > high) throw fieldError(expression, spec, item, 'is a range whose start is after its end');
  return [low, high];
}

function parseItem(item: string, values: Set<number>, spec: FieldSpec, expression: string): void {
  const [range = '', stepText, ...extra] = item.split('/');
  if (extra.length > 0) throw fieldError(expression, spec, item, 'has more than one step');
  const step = parseStep(item, stepText, spec, expression);
  const [low, high] = parseBounds(item, range, stepText !== undefined, spec, expression);
  for (let value = low; value <= high; value += step) values.add(value);
}

function parseField(text: string, spec: FieldSpec, expression: string): Set<number> {
  const values = new Set<number>();
  for (const item of text.split(',')) {
    if (item === '') throw fieldError(expression, spec, text, 'has an empty list item');
    parseItem(item, values, spec, expression);
  }
  return values;
}

/**
 * Refuse an expression that never occurs. Only a day of month the declared
 * months never reach makes one: a restricted day of week, which a restricted
 * day of month widens, matches a day of every month.
 */
function assertOccurs(schedule: CronSchedule): void {
  if (schedule.dayOfWeekRestricted && schedule.dayOfMonthRestricted) return;
  const reachable = [...schedule.months].some((month) =>
    [...schedule.daysOfMonth].some((day) => day <= (MONTH_MAX_DAYS[month - 1] ?? 0)),
  );
  if (!reachable) {
    throw new CronExpressionError(
      `invalid cron expression "${schedule.expression}": no declared month has the declared day of month, so it never occurs`,
    );
  }
}

/**
 * Parse a five-field cron expression or one of the macros `@yearly`,
 * `@annually`, `@monthly`, `@weekly`, `@daily`, `@midnight` and `@hourly`.
 *
 * @throws {CronExpressionError} naming the expression, and the field and the
 *   text it refused, when the expression cannot be parsed or never occurs
 */
export function parseCron(expression: string): CronSchedule {
  const trimmed = expression.trim();
  const source = MACROS[trimmed.toLowerCase()] ?? trimmed;
  const parts = source.split(/\s+/);
  if (parts.length !== FIELDS.length || source === '') {
    throw new CronExpressionError(
      `invalid cron expression "${expression}": it has ${source === '' ? 0 : parts.length} fields, a cron expression has 5 (minute hour day-of-month month day-of-week)`,
    );
  }
  const [minutes, hours, daysOfMonth, months, rawDaysOfWeek] = FIELDS.map((spec, index) =>
    parseField(parts[index] ?? '', spec, expression),
  ) as [Set<number>, Set<number>, Set<number>, Set<number>, Set<number>];
  const schedule: CronSchedule = {
    expression,
    minutes,
    hours,
    daysOfMonth,
    months,
    daysOfWeek: new Set([...rawDaysOfWeek].map((day) => day % 7)),
    dayOfMonthRestricted: !parts[2]?.startsWith('*'),
    dayOfWeekRestricted: !parts[4]?.startsWith('*'),
  };
  assertOccurs(schedule);
  return schedule;
}

interface WallTime {
  year: number;
  month: number;
  day: number;
  hour: number;
  minute: number;
}

const formatters = new Map<string, Intl.DateTimeFormat>();

function formatterFor(timeZone: string): Intl.DateTimeFormat {
  let formatter = formatters.get(timeZone);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat('en-US', {
      timeZone,
      hourCycle: 'h23',
      year: 'numeric',
      month: 'numeric',
      day: 'numeric',
      hour: 'numeric',
      minute: 'numeric',
    });
    formatters.set(timeZone, formatter);
  }
  return formatter;
}

/**
 * Check that the runtime knows an IANA time zone.
 *
 * @throws {CronExpressionError} naming the time zone when it is unknown
 */
export function assertTimeZone(timeZone: string): void {
  try {
    formatterFor(timeZone);
  } catch {
    throw new CronExpressionError(`unknown time zone "${timeZone}": declare an IANA time zone such as "Europe/Paris"`);
  }
}

function wallTimeOf(instant: number, timeZone: string): WallTime {
  const wall: WallTime = { year: 0, month: 0, day: 0, hour: 0, minute: 0 };
  for (const part of formatterFor(timeZone).formatToParts(instant)) {
    if (part.type in wall) wall[part.type as keyof WallTime] = Number(part.value);
  }
  return wall;
}

function wallAsUtc(wall: WallTime): number {
  return Date.UTC(wall.year, wall.month - 1, wall.day, wall.hour, wall.minute);
}

/** The offset of the time zone at an instant, in milliseconds east of UTC, to the minute. */
function offsetAt(instant: number, timeZone: string): number {
  return wallAsUtc(wallTimeOf(instant, timeZone)) - Math.floor(instant / MINUTE_MS) * MINUTE_MS;
}

/**
 * The first instant whose wall-clock time in the time zone is `wall`, or
 * undefined when a daylight-saving change skips it.
 */
function instantOf(wall: WallTime, timeZone: string): number | undefined {
  const asUtc = wallAsUtc(wall);
  // The two offsets around the wall time cover both sides of a transition.
  const candidates = [
    asUtc - offsetAt(asUtc - 86_400_000, timeZone),
    asUtc - offsetAt(asUtc + 86_400_000, timeZone),
  ].sort((a, b) => a - b);
  for (const candidate of candidates) {
    if (wallAsUtc(wallTimeOf(candidate, timeZone)) === asUtc) return candidate;
  }
  return undefined;
}

function dayMatches(schedule: CronSchedule, year: number, month: number, day: number): boolean {
  if (!schedule.months.has(month)) return false;
  const dayOfMonth = schedule.daysOfMonth.has(day);
  const dayOfWeek = schedule.daysOfWeek.has(new Date(Date.UTC(year, month - 1, day)).getUTCDay());
  if (schedule.dayOfMonthRestricted && schedule.dayOfWeekRestricted) return dayOfMonth || dayOfWeek;
  return dayOfMonth && dayOfWeek;
}

/**
 * The next occurrence of the schedule after `after`: the first wall-clock
 * minute after the one `after` falls in that matches the schedule in the time
 * zone. A local time a daylight-saving change skips does not occur; a local
 * time it repeats occurs once, at its first instant.
 */
export function nextOccurrence(schedule: CronSchedule, after: Date, timeZone = 'UTC'): Date {
  const afterMs = after.getTime();
  const start = wallTimeOf(afterMs, timeZone);
  const hours = [...schedule.hours].sort((a, b) => a - b);
  const minutes = [...schedule.minutes].sort((a, b) => a - b);
  for (let offset = 0; offset <= SEARCH_HORIZON_DAYS; offset++) {
    const date = new Date(Date.UTC(start.year, start.month - 1, start.day + offset));
    const day = { year: date.getUTCFullYear(), month: date.getUTCMonth() + 1, day: date.getUTCDate() };
    if (!dayMatches(schedule, day.year, day.month, day.day)) continue;
    // On the day of `after`, only the minutes after its own run.
    const floor = offset === 0 ? start.hour * 60 + start.minute : -1;
    const found = firstInstantOfDay(day, hours, minutes, floor, afterMs, timeZone);
    if (found !== undefined) return new Date(found);
  }
  throw new CronExpressionError(`cron expression "${schedule.expression}" has no occurrence within nine years`);
}

/** The first matching instant of a day after `afterMs`, over the minutes of the day past `floor`. */
function firstInstantOfDay(
  day: { year: number; month: number; day: number },
  hours: readonly number[],
  minutes: readonly number[],
  floor: number,
  afterMs: number,
  timeZone: string,
): number | undefined {
  for (const hour of hours) {
    for (const minute of minutes) {
      if (hour * 60 + minute <= floor) continue;
      const instant = instantOf({ ...day, hour, minute }, timeZone);
      if (instant !== undefined && instant > afterMs) return instant;
    }
  }
  return undefined;
}
