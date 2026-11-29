/**
 * Compares two results of the benchmark: a run on `main` and a run on a
 * branch. It refuses two results that do not compare, and its verdicts are
 * conservative, since later changes quote their gains from them:
 *
 * - a timing, a token or an iteration count is `real` only when each side has
 *   at least `MIN_SAMPLES` samples, the two [min, max] ranges are apart, and
 *   the median moved by more than the larger side's range; with fewer
 *   samples it is `inconclusive`, otherwise `within the spread`;
 * - a success rate is `real` only when the success counts of two equal run
 *   counts differ by more than one run, which one run flipping cannot
 *   explain; a difference of one run is `inconclusive`.
 */
import type { Summary } from './stats';

/** The fewest samples per side a timing or token verdict rests on. */
export const MIN_SAMPLES = 3;

export type Verdict = 'real' | 'within the spread' | 'inconclusive';

/** One compared quantity: the two medians, their difference and the verdict. */
export interface Delta {
  name: string;
  base: number;
  head: number;
  /** (head - base) / base, as a fraction, for a measure; head - base for a success rate. */
  change: number;
  verdict: Verdict;
}

interface ResultLike {
  kind?: unknown;
  version?: unknown;
  corpus?: unknown;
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
    same('the corpus', base.corpus, head.corpus);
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

/** The delta of a task's success: real only when one run flipping cannot explain it. */
export function successDelta(
  name: string,
  base: { successes: number; decided: number },
  head: { successes: number; decided: number },
): Delta {
  const rate = (s: { successes: number; decided: number }) => (s.decided === 0 ? 0 : s.successes / s.decided);
  const result = {
    name,
    base: Math.round(rate(base) * 1000) / 1000,
    head: Math.round(rate(head) * 1000) / 1000,
    change: Math.round((rate(head) - rate(base)) * 1000) / 1000,
  };
  if (base.decided !== head.decided || base.decided < MIN_SAMPLES) {
    return { ...result, verdict: 'inconclusive' };
  }
  const flipped = Math.abs(head.successes - base.successes);
  return { ...result, verdict: flipped === 0 ? 'within the spread' : flipped > 1 ? 'real' : 'inconclusive' };
}

interface DevLike extends ResultLike {
  templates: Record<string, { summary: Record<string, Summary> }>;
}

interface AgentSummaryLike {
  runs: number;
  unmeasured?: number;
  successes: number;
  tokens: Summary | null;
  iterations: Summary | null;
  wallMs: Summary | null;
}

interface AgentLike extends ResultLike {
  tasks: Record<string, { summary: AgentSummaryLike }>;
}

/** The deltas of every metric two dev results share, or of every agent quantity two agent results share. */
export function compareResults(base: DevLike | AgentLike, head: DevLike | AgentLike): Delta[] {
  const deltas: Delta[] = [];
  if (base.kind === 'dx-bench/dev') {
    const b = base as DevLike;
    const h = head as DevLike;
    for (const [template, { summary }] of Object.entries(b.templates)) {
      const other = h.templates[template]?.summary;
      for (const [metric, value] of Object.entries(summary)) {
        const headValue = other?.[metric];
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
  for (const [task, { summary }] of Object.entries(b.tasks)) {
    const other = h.tasks[task]?.summary;
    if (!other) {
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
