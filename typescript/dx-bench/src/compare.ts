/**
 * Compares two results of the benchmark: a run on `main` and a run on a
 * branch. It refuses two results that do not compare, and calls a difference
 * real only when the ranges of the two runs do not overlap: rounds on one
 * host spread, and a median that moves within that spread is noise.
 */
import type { Summary } from './stats';

/** One compared quantity: the two medians, their difference and whether it is real. */
export interface Delta {
  name: string;
  base: number;
  head: number;
  /** (head - base) / base, as a fraction; 0 when the base is 0. */
  change: number;
  /** Whether the two runs' [min, max] ranges are apart, so the change is not the hosts' spread. */
  real: boolean;
}

interface ResultLike {
  kind?: unknown;
  version?: unknown;
  corpus?: unknown;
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
  }
  if (base.kind === 'dx-bench/agent') {
    same('the corpus', base.corpus, head.corpus);
    same('the mode', base.options?.mode, head.options?.mode);
  }
  return reasons;
}

/** The delta of one summarized quantity. */
export function delta(name: string, base: Summary, head: Summary): Delta {
  const real = head.max < base.min || head.min > base.max;
  return {
    name,
    base: base.median,
    head: head.median,
    change: base.median === 0 ? 0 : Math.round(((head.median - base.median) / base.median) * 1000) / 1000,
    real,
  };
}

interface DevLike extends ResultLike {
  templates: Record<string, { summary: Record<string, Summary> }>;
}

interface AgentLike extends ResultLike {
  tasks: Record<
    string,
    { summary: { successRate: number; tokens: Summary | null; iterations: Summary | null; wallMs: Summary | null } }
  >;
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
  for (const [task, { summary }] of Object.entries(b.tasks)) {
    const other = h.tasks[task]?.summary;
    if (!other) {
      continue;
    }
    deltas.push({
      name: `${task} success rate`,
      base: summary.successRate,
      head: other.successRate,
      change: Math.round((other.successRate - summary.successRate) * 1000) / 1000,
      real: summary.successRate !== other.successRate,
    });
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
