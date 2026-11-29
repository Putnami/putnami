import { ClientError, ClientFrameworkError } from './errors';

/** One error response an operation declares: its status and the body its schema types. */
export interface DeclaredErrorResponse {
  readonly status: number;
  readonly body: unknown;
}

/**
 * A caught error narrowed to the error responses an operation declares. It is
 * a union by status, so checking `status` types `responseBody`:
 *
 * ```ts
 * if (isGetAccountError(error) && error.status === 404) error.responseBody.reason;
 * ```
 */
export type ClientStatusError<E extends DeclaredErrorResponse> = E extends DeclaredErrorResponse
  ? ClientError & { readonly status: E['status']; readonly responseBody: E['body'] }
  : never;

/** What a required member of a declared error body must be. */
export type DeclaredMemberKind = 'string' | 'number' | 'boolean' | 'array' | 'object' | 'present';

/**
 * The identity a generated guard checks: the operation, and for each status
 * it declares with a body, the members that body requires and their kinds.
 */
export interface DeclaredErrorStatuses {
  /** `METHOD /path/{param}`, as the generated method sends it. */
  readonly method: string;
  readonly bodies: Readonly<Record<number, Readonly<Record<string, DeclaredMemberKind>>>>;
}

/**
 * Whether `error` is an error response `identity` declares: an HTTP error of
 * that operation, at a declared status, whose body the client read as a JSON
 * object holding every member the declared body requires, each of its kind.
 * A framework refusal at the same status (a validation 400, a guard 401, an
 * unmatched 404) lacks those members and fails the guard, as does a body the
 * client could not read (empty, not JSON, or truncated for its size). The
 * guard checks the required members only; optional ones stay as the provider
 * sent them. A first-party framework error has its own guards.
 */
export function isClientStatusError(error: unknown, identity: DeclaredErrorStatuses): boolean {
  if (!(error instanceof ClientError) || error instanceof ClientFrameworkError) return false;
  if (error.method !== identity.method) return false;
  const required = Object.hasOwn(identity.bodies, error.status) ? identity.bodies[error.status] : undefined;
  const body: unknown = error.responseBody;
  if (required === undefined || typeof body !== 'object' || body === null || Array.isArray(body)) return false;
  for (const [name, kind] of Object.entries(required)) {
    if (!Object.hasOwn(body, name)) return false;
    if (!isKind((body as Record<string, unknown>)[name], kind)) return false;
  }
  return true;
}

function isKind(value: unknown, kind: DeclaredMemberKind): boolean {
  switch (kind) {
    case 'array':
      return Array.isArray(value);
    case 'object':
      return typeof value === 'object' && value !== null && !Array.isArray(value);
    case 'present':
      // Nullable, untyped or a union: its presence is all the guard can tell.
      return true;
    default:
      return typeof value === kind;
  }
}
