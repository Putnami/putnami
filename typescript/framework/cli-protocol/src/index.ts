/**
 * TypeScript binding of the Putnami CLI result-envelope contract.
 *
 * Current builds emit {@link Result} (`protocolVersion: 2`). The types below
 * are the version-1 envelope, read for documents without `protocolVersion`.
 * The field-by-field mapping is in `protocols/cli/doc/02-result-v2.md` §
 * Migrating from version 1.
 *
 * The canonical source of the v1 shape is the JSON schema at
 * `protocols/cli/schemas/result.json` (`$id`
 * `https://putnami.dev/schemas/putnami-cli-result.json`), also implemented in Go
 * as `go.putnami.dev/protocol/cli` (`ResultV1`). Both versions share
 * {@link ResultError}.
 *
 * These types are hand-authored and kept in lock-step with the schema by
 * `test/protocol-conformance.test.ts` — the TypeScript analog of the Go
 * `drift_test.go`.
 */

import { RESULT_ERROR_CODE, type ResultError } from './result-v2';

/**
 * The version 2 machine result contract: the versioned envelope, the typed task
 * identity, the canonical run summary, and `validateDocument`. It is what every
 * CLI surface emits; a document without `protocolVersion` is version 1.
 */
export * from './qualify';
export * from './result-v2';
export * from './session-reporting';
export * from './session-subscribers';

/** The `$id` of the version-1 result-envelope JSON schema. */
export const RESULT_V1_SCHEMA_ID = 'https://putnami.dev/schemas/putnami-cli-result.json' as const;

/** `ResultV1.status` values. */
export const RESULT_STATUS_V1 = {
  success: 'success',
  failure: 'failure',
} as const;

/** A version-1 command's success/failure status. */
export type ResultStatusV1 = (typeof RESULT_STATUS_V1)[keyof typeof RESULT_STATUS_V1];

/**
 * The version-1 envelope for a command's machine-readable output in
 * `--output=json` mode. Current builds emit {@link Result}; this shape reads
 * documents without `protocolVersion`.
 */
export interface ResultV1 {
  /** Full command path, e.g. "build" or "cloud status". */
  command: string;
  /** "success" or "failure". */
  status: ResultStatusV1;
  /** Command-specific payload (a run summary, a list, ...). */
  data?: unknown;
  /** Present, describing the failure, when status is "failure". */
  error?: ResultError;
  /** Process exit code the command returns (see the exit-code taxonomy). */
  exitCode: number;
}

/** Reports whether value conforms to the {@link ResultError} shape. */
export function isResultError(value: unknown): value is ResultError {
  if (typeof value !== 'object' || value === null) {
    return false;
  }
  const obj = value as Record<string, unknown>;
  return (
    typeof obj['code'] === 'string' &&
    (Object.values(RESULT_ERROR_CODE) as string[]).includes(obj['code']) &&
    typeof obj['message'] === 'string' &&
    (obj['next'] === undefined || typeof obj['next'] === 'string')
  );
}

/**
 * Reports whether value conforms to the {@link ResultV1} shape. A document that
 * carries a `protocolVersion` member is not version 1, whatever its value: only
 * its absence marks version 1, as the Go reader rules.
 */
export function isResultV1(value: unknown): value is ResultV1 {
  if (typeof value !== 'object' || value === null) {
    return false;
  }
  const obj = value as Record<string, unknown>;
  if (Object.hasOwn(obj, 'protocolVersion')) {
    return false;
  }
  if (typeof obj['command'] !== 'string') {
    return false;
  }
  if (obj['status'] !== RESULT_STATUS_V1.success && obj['status'] !== RESULT_STATUS_V1.failure) {
    return false;
  }
  if (typeof obj['exitCode'] !== 'number') {
    return false;
  }
  if (obj['error'] !== undefined && !isResultError(obj['error'])) {
    return false;
  }
  return true;
}
