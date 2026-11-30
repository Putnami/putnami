/**
 * Compares two results of the benchmark: a run on `main` and a run on a
 * branch. It refuses two results that do not compare, and its verdicts are
 * conservative, since later changes quote their gains from them:
 *
 * - a timing, a token or an iteration count is `real` only when each side has
 *   at least `MIN_SAMPLES` samples, the two [min, max] ranges are apart, and
 *   the median moved by more than the larger side's range; with fewer
 *   samples it is `inconclusive`, otherwise `within the spread`;
 * - a task's success is `real` only when Fisher's exact test, two-sided, on
 *   the decided runs of both sides gives p < 0.05; otherwise it is
 *   `inconclusive` when the counts differ and `within the spread` when they
 *   do not. At 3 runs a side no success change can be real (the smallest p
 *   is 0.1), and at 5 only an almost total one is.
 *
 * The activity an agent run records from its transcript is printed side by
 * side and never compared: no verdict rests on it, and a result without one,
 * such as a baseline taken before transcripts were read, still compares.
 */
import type { Summary } from './stats';
import { ACTIVITY_VERSION, type ActivitySummary, activityRows } from './transcript';

/** The fewest samples per side a timing or token verdict rests on. */
export const MIN_SAMPLES = 3;

/** The significance level of a success verdict. */
export const ALPHA = 0.05;

export type Verdict = 'real' | 'within the spread' | 'inconclusive';

/** One compared quantity: the two medians, their difference and the verdict. */
export interface Delta {
  name: string;
  base: number;
  head: number;
  /** (head - base) / base, as a fraction, for a measure; head - base for a success rate. */
  change: number;
  verdict: Verdict;
  /** For a success, the two-sided p-value of Fisher's exact test on the decided runs. */
  p?: number;
}

interface ResultLike {
  kind?: unknown;
  version?: unknown;
  corpus?: unknown;
  taskDigests?: Record<string, string>;
  complete?: unknown;
  host?: { cpuModel?: unknown; cpus?: unknown };
  runner?: { runner?: unknown } | null;
  options?: { mode?: unknown; coldInstall?: unknown; rounds?: unknown; runs?: unknown };
}

/** Why `base` and `head` do not compare, or none when they do. */
export function incomparable(base: ResultLike, head: ResultLike): string[] {
  const reasons: string[] = [];
  const same = (what: string, a: unknown, b: unknown) => {
    if (JSON.stringify(a) !== JSON.stringify(b)) {
      reasons.push(`${what} differs: ${JSON.stringify(a)} and ${JSON.stringify(b)}`);
    }
  };
  same('the kind', base.kind, head.kind);
  same('the benchmark version', base.version, head.version);
  same('the runner', base.runner?.runner ?? null, head.runner?.runner ?? null);
  same('the CPU model', base.host?.cpuModel, head.host?.cpuModel);
  same('the CPU count', base.host?.cpus, head.host?.cpus);
  if (base.kind === 'dx-bench/dev') {
    same('the install cache mode', base.options?.coldInstall, head.options?.coldInstall);
    same('the round count', base.options?.rounds, head.options?.rounds);
  }
  if (base.kind === 'dx-bench/agent') {
    // With a digest per task on both sides, each task compares on its own (comparedTasks); a
    // result without them compares only with a result of the same whole corpus.
    if ((!base.taskDigests || !head.taskDigests) && JSON.stringify(base.corpus) !== JSON.stringify(head.corpus)) {
      const without = !base.taskDigests ? 'base' : 'head';
      reasons.push(
        `the corpus differs, and the ${without} result records no digest per task: re-run that side ` +
          'with this corpus (bin/agent.ts on the same tree and options) to compare task by task',
      );
    }
    same('the mode', base.options?.mode, head.options?.mode);
    same('the run count', base.options?.runs, head.options?.runs);
    for (const [side, result] of [
      ['base', base],
      ['head', head],
    ] as const) {
      if (result.complete !== true) {
        reasons.push(`the ${side} result is incomplete`);
      }
    }
  }
  return reasons;
}

/** A task of either agent result that is not compared, and why. */
export interface UncomparedTask {
  task: string;
  reason: string;
}

/**
 * Which tasks two agent results compare: those both ran, whose task digests
 * agree when both results record them. Every other task is listed with why.
 */
export function comparedTasks(
  base: Pick<AgentLike, 'tasks' | 'taskDigests'>,
  head: Pick<AgentLike, 'tasks' | 'taskDigests'>,
): { compared: string[]; uncompared: UncomparedTask[] } {
  const compared: string[] = [];
  const uncompared: UncomparedTask[] = [];
  const ids = [...new Set([...Object.keys(base.tasks), ...Object.keys(head.tasks)])].sort();
  for (const task of ids) {
    if (!base.tasks[task] || !head.tasks[task]) {
      uncompared.push({ task, reason: `only the ${base.tasks[task] ? 'base' : 'head'} ran it` });
    } else if (base.taskDigests && head.taskDigests && base.taskDigests[task] !== head.taskDigests[task]) {
      uncompared.push({ task, reason: 'its prompt, files or check differ between the two results' });
    } else {
      compared.push(task);
    }
  }
  return { compared, uncompared };
}

/** The delta of one summarized measure. */
export function delta(name: string, base: Summary, head: Summary): Delta {
  const change = base.median === 0 ? 0 : Math.round(((head.median - base.median) / base.median) * 1000) / 1000;
  const result = { name, base: base.median, head: head.median, change };
  if (base.samples.length < MIN_SAMPLES || head.samples.length < MIN_SAMPLES) {
    return { ...result, verdict: 'inconclusive' };
  }
  const apart = head.max < base.min || head.min > base.max;
  const moved = Math.abs(head.median - base.median);
  const spread = Math.max(base.max - base.min, head.max - head.min);
  return { ...result, verdict: apart && moved > spread ? 'real' : 'within the spread' };
}

/**
 * The two-sided p-value of Fisher's exact test on a 2x2 table: `a` successes
 * of `n` runs on one side, `b` of `m` on the other. It sums the probability
 * of every table with the same margins that is no more likely than this one.
 */
export function fisherExact(a: number, n: number, b: number, m: number): number {
  const successes = a + b;
  const logChoose = (k: number, r: number) => logFactorial(k) - logFactorial(r) - logFactorial(k - r);
  const probability = (x: number) =>
    Math.exp(logChoose(n, x) + logChoose(m, successes - x) - logChoose(n + m, successes));
  const observed = probability(a);
  let p = 0;
  for (let x = Math.max(0, successes - m); x <= Math.min(n, successes); x++) {
    const px = probability(x);
    if (px <= observed * (1 + 1e-7)) {
      p += px;
    }
  }
  return Math.min(1, p);
}

function logFactorial(k: number): number {
  let sum = 0;
  for (let i = 2; i <= k; i++) {
    sum += Math.log(i);
  }
  return sum;
}

/** The delta of a task's success: real only when Fisher's exact test rejects no change at ALPHA. */
export function successDelta(
  name: string,
  base: { successes: number; decided: number },
  head: { successes: number; decided: number },
): Delta {
  const rate = (s: { successes: number; decided: number }) => (s.decided === 0 ? 0 : s.successes / s.decided);
  const p = Math.round(fisherExact(base.successes, base.decided, head.successes, head.decided) * 10_000) / 10_000;
  const differ = rate(base) !== rate(head);
  return {
    name,
    base: Math.round(rate(base) * 1000) / 1000,
    head: Math.round(rate(head) * 1000) / 1000,
    change: Math.round((rate(head) - rate(base)) * 1000) / 1000,
    verdict: p < ALPHA ? 'real' : differ ? 'inconclusive' : 'within the spread',
    p,
  };
}

interface DevLike extends ResultLike {
  templates: Record<string, { summary: Record<string, Summary> }>;
  iterations?: Record<string, { summary: Record<string, Summary> }>;
}

interface AgentSummaryLike {
  runs: number;
  unmeasured?: number;
  successes: number;
  tokens: Summary | null;
  iterations: Summary | null;
  wallMs: Summary | null;
  activity?: ActivitySummary;
}

export interface AgentLike extends ResultLike {
  tasks: Record<string, { summary: AgentSummaryLike }>;
}

/** The deltas of every metric two dev results share, or of every agent quantity two agent results share. */
export function compareResults(base: DevLike | AgentLike, head: DevLike | AgentLike): Delta[] {
  const deltas: Delta[] = [];
  if (base.kind === 'dx-bench/dev') {
    const b = base as DevLike;
    const h = head as DevLike;
    const measured = (result: DevLike) => ({ ...result.templates, ...result.iterations });
    const other = measured(h);
    for (const [template, { summary }] of Object.entries(measured(b))) {
      const otherSummary = other[template]?.summary;
      for (const [metric, value] of Object.entries(summary)) {
        const headValue = otherSummary?.[metric];
        if (headValue) {
          deltas.push(delta(`${template} ${metric}`, value, headValue));
        }
      }
    }
    return deltas;
  }
  const b = base as AgentLike;
  const h = head as AgentLike;
  const decided = (s: AgentSummaryLike) => ({ successes: s.successes, decided: s.runs - (s.unmeasured ?? 0) });
  for (const task of comparedTasks(b, h).compared) {
    const summary = b.tasks[task]?.summary;
    const other = h.tasks[task]?.summary;
    if (!summary || !other) {
      continue;
    }
    deltas.push(successDelta(`${task} success`, decided(summary), decided(other)));
    for (const key of ['tokens', 'iterations', 'wallMs'] as const) {
      const a = summary[key];
      const c = other[key];
      if (a && c) {
        deltas.push(delta(`${task} ${key}`, a, c));
      }
    }
  }
  return deltas;
}

/** One row of activity a task's two sides print side by side, with no verdict. */
export interface ActivityRow {
  name: string;
  /** The values of the base's runs, or `none` when the base recorded no activity. */
  base: string;
  head: string;
}

/**
 * The activity rows of every task of the base that either side recorded an
 * activity for, named `<task> <row>`. An activity of another version than
 * this benchmark reads counts other things: such a task prints one row that
 * names the versions.
 */
export function activitySideBySide(base: AgentLike, head: AgentLike): ActivityRow[] {
  const rows: ActivityRow[] = [];
  for (const task of comparedTasks(base, head).compared) {
    const a = base.tasks[task]?.summary.activity;
    const b = head.tasks[task]?.summary.activity;
    if (!a && !b) {
      continue;
    }
    if ((a && a.version !== ACTIVITY_VERSION) || (b && b.version !== ACTIVITY_VERSION)) {
      rows.push({
        name: `${task} activity version`,
        base: a ? String(a.version) : 'none',
        head: b ? String(b.version) : 'none',
      });
      continue;
    }
    const baseRows = a ? new Map(activityRows(a)) : undefined;
    const headRows = b ? new Map(activityRows(b)) : undefined;
    for (const name of (baseRows ?? headRows ?? new Map()).keys()) {
      rows.push({ name: `${task} ${name}`, base: baseRows?.get(name) ?? 'none', head: headRows?.get(name) ?? 'none' });
    }
  }
  return rows;
}
