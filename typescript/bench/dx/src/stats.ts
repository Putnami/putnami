/** The samples of one metric and their summary, in milliseconds. */
export interface Summary {
  samples: number[];
  median: number;
  min: number;
  max: number;
  /** (max - min) / median: how far the rounds of one host spread. */
  spread: number;
}

/** Summarizes the samples of one metric; it throws on an empty list, which no metric reports. */
export function summarize(samples: readonly number[]): Summary {
  if (samples.length === 0) {
    throw new Error('summarize needs at least one sample');
  }
  const sorted = [...samples].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  const median =
    sorted.length % 2 === 1 ? (sorted[mid] as number) : ((sorted[mid - 1] as number) + (sorted[mid] as number)) / 2;
  const min = sorted[0] as number;
  const max = sorted[sorted.length - 1] as number;
  return {
    samples: [...samples],
    median: round(median),
    min: round(min),
    max: round(max),
    spread: median === 0 ? 0 : round((max - min) / median, 3),
  };
}

/** Rounds to `digits` decimals. */
export function round(value: number, digits = 1): number {
  const factor = 10 ** digits;
  return Math.round(value * factor) / factor;
}
