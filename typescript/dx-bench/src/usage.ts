/**
 * What an agent run spent, as its harness reports it.
 *
 * The harness is a run-time parameter, so the benchmark reads its usage
 * through one of two contracts, chosen with `--usage`:
 *
 * - `file` (the default): the harness writes a JSON object to the path in
 *   `DX_BENCH_USAGE_FILE`:
 *   `{ "inputTokens", "outputTokens", "cacheReadTokens"?, "cacheWriteTokens"?, "iterations" }`;
 * - `result-json`: the harness prints on its standard output a result with
 *   `num_turns` and a `usage` object of
 *   `input_tokens`, `output_tokens`, `cache_read_input_tokens` and
 *   `cache_creation_input_tokens`, the shape headless coding-agent CLIs
 *   commonly print. In a stream of JSON lines it is the last line whose
 *   `type` is `result`, wherever it stands, since other lines may follow it;
 *   otherwise the last JSON object of the output.
 *
 * A harness that reports nothing leaves the run's tokens and iterations
 * unknown, never zero.
 */
import { existsSync, readFileSync } from 'node:fs';

export const USAGE_READERS = ['file', 'result-json'] as const;
export type UsageReader = (typeof USAGE_READERS)[number];

export interface Tokens {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  total: number;
}

export interface Usage {
  tokens: Tokens | null;
  iterations: number | null;
}

export const NO_USAGE: Usage = { tokens: null, iterations: null };

export function readUsage(reader: UsageReader, stdout: string, usageFile: string): Usage {
  if (reader === 'file') {
    if (!existsSync(usageFile)) {
      return NO_USAGE;
    }
    const value = parseObject(readFileSync(usageFile, 'utf8'));
    return value ? fromFile(value) : NO_USAGE;
  }
  return fromResult(lastResultLine(stdout) ?? lastJsonObject(stdout));
}

/** The last line of `text` that parses as a JSON object whose `type` is `result`. */
export function lastResultLine(text: string): Record<string, unknown> | undefined {
  const lines = text.split('\n');
  for (let i = lines.length - 1; i >= 0; i--) {
    const value = parseObject(lines[i] ?? '');
    if (value?.['type'] === 'result') {
      return value;
    }
  }
  return undefined;
}

function fromFile(value: Record<string, unknown>): Usage {
  const input = count(value['inputTokens']);
  const output = count(value['outputTokens']);
  return {
    tokens:
      input === null || output === null
        ? null
        : tokens(input, output, count(value['cacheReadTokens']) ?? 0, count(value['cacheWriteTokens']) ?? 0),
    iterations: count(value['iterations']),
  };
}

function fromResult(value: Record<string, unknown> | undefined): Usage {
  if (!value) {
    return NO_USAGE;
  }
  const usage = (typeof value['usage'] === 'object' && value['usage'] !== null ? value['usage'] : {}) as Record<
    string,
    unknown
  >;
  const input = count(usage['input_tokens']);
  const output = count(usage['output_tokens']);
  return {
    tokens:
      input === null || output === null
        ? null
        : tokens(
            input,
            output,
            count(usage['cache_read_input_tokens']) ?? 0,
            count(usage['cache_creation_input_tokens']) ?? 0,
          ),
    iterations: count(value['num_turns']),
  };
}

function tokens(input: number, output: number, cacheRead: number, cacheWrite: number): Tokens {
  return { input, output, cacheRead, cacheWrite, total: input + output + cacheRead + cacheWrite };
}

/** The last line of `text` that parses as a JSON object, or the whole text when it is one. */
export function lastJsonObject(text: string): Record<string, unknown> | undefined {
  const whole = parseObject(text);
  if (whole) {
    return whole;
  }
  const lines = text.split('\n');
  for (let i = lines.length - 1; i >= 0; i--) {
    const value = parseObject(lines[i] ?? '');
    if (value) {
      return value;
    }
  }
  return undefined;
}

function parseObject(text: string): Record<string, unknown> | undefined {
  const trimmed = text.trim();
  if (!trimmed.startsWith('{')) {
    return undefined;
  }
  try {
    const value = JSON.parse(trimmed) as unknown;
    return typeof value === 'object' && value !== null && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : undefined;
  } catch {
    return undefined;
  }
}

function count(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : null;
}
