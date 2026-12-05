import { type SpanShape, storageSpan, transportErrorTypeOf } from '@putnami/application';
import type { StorageBackend } from '../backend/storage.backend';
import type { StorageOperation } from '../client/storage.types';
import { StorageError } from '../errors';

/**
 * The storage operations that record a span: the object operations of the
 * telemetry protocol's storage convention. Signing a URL and building a public
 * one touch no object; a remote signature request records its HTTP span.
 */
export type SpannedStorageOperation = Extract<StorageOperation, 'put' | 'get' | 'delete' | 'list' | 'exists' | 'copy'>;

const SPANNED: ReadonlySet<StorageOperation> = new Set(['put', 'get', 'delete', 'list', 'exists', 'copy']);

/** Whether an operation records a storage span. */
export function isSpannedStorageOperation(operation: StorageOperation): operation is SpannedStorageOperation {
  return SPANNED.has(operation);
}

/** The putnami.storage.system of a backend: its own `storageSystem`, else `other`. */
export function storageSystemOf(backend: StorageBackend): string {
  return backend.storageSystem ?? 'other';
}

/**
 * The error.type of a failed storage operation, from its code or status,
 * never its message: `not_found`, `permission_denied`, `already_exists`,
 * `timeout`, `canceled`, `connection` or `_OTHER`.
 */
export function storageErrorTypeOf(error: unknown): string {
  if (error instanceof StorageError) {
    if (error.code === 'NOT_FOUND') return 'not_found';
    if (error.code === 'TIMEOUT') return 'timeout';
    return '_OTHER';
  }
  const status = (error as { statusCode?: unknown } | undefined)?.statusCode;
  if (typeof status === 'number') {
    if (status === 404) return 'not_found';
    if (status === 401 || status === 403) return 'permission_denied';
    if (status === 409 || status === 412) return 'already_exists';
    if (status === 408 || status === 504) return 'timeout';
    return '_OTHER';
  }
  const code = (error as { code?: unknown } | undefined)?.code;
  if (code === 'NoSuchKey' || code === 'NoSuchBucket') return 'not_found';
  if (code === 'AccessDenied' || code === 'Forbidden') return 'permission_denied';
  return transportErrorTypeOf(error);
}

/** What a storage span records of one operation. */
export interface StorageSpanInput {
  system: string;
  bucket: string;
  operation: SpannedStorageOperation;
  /** The object key; a copy gives its destination, a list none. */
  key?: string;
  /** The size a put sent or a get read, in bytes. */
  size?: number;
  error?: unknown;
  /** The error.type of an outcome that is no thrown error, such as a get that finds no object. */
  errorType?: string;
}

/** The span of a storage operation, as the telemetry protocol's convention shapes it. */
export function storageOperationSpan(input: StorageSpanInput): SpanShape {
  return storageSpan({
    system: input.system,
    bucket: input.bucket,
    operation: input.operation,
    ...(input.key !== undefined ? { key: input.key } : {}),
    ...(input.size !== undefined ? { size: input.size } : {}),
    ...(input.errorType !== undefined
      ? { errorType: input.errorType }
      : input.error !== undefined
        ? { errorType: storageErrorTypeOf(input.error) }
        : {}),
  });
}
