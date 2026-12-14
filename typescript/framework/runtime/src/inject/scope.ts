import { tryContext } from '../context';
import { NotRegisteredError } from './errors';
import type { FilterOptions, ResolvedMap, ScopeContext, TagSelector, Token } from './inject.type';
import { isFilterOptions, isTagSelector, tokenName } from './token';

/**
 * Shared symbol for storing the scoped container in async context.
 * Uses `Symbol.for` so it's identical across module instances.
 */
export const SCOPE_CONTAINER_KEY = Symbol.for('__di_scope_container__');

/**
 * Returns the current scoped DI container from async context.
 *
 * @internal This is a low-level escape hatch. No semver guarantees.
 * Prefer `.inject()` on endpoint/loader/action builders for handler-level DI,
 * or `context.get()` / `scope.get()` for app-level resolution.
 *
 * @throws {Error} if called outside of a scope
 */
export function useContainer(): ScopeContext {
  const ctx = tryContext<Record<symbol, unknown>>();
  const scope = ctx?.[SCOPE_CONTAINER_KEY];
  if (!scope) {
    throw new Error(
      'No active DI scope. ' +
        'resolve() / useContainer() can only be called inside a scope. ' +
        'Make sure your handler is wrapped in a scope (the HTTP framework does this automatically).',
    );
  }
  return scope as ScopeContext;
}

/**
 * Resolves a single dependency from the current scoped container.
 *
 * @internal This is a low-level escape hatch. No semver guarantees.
 * Prefer `.inject()` on endpoint/loader/action builders for handler-level DI.
 *
 * @throws {Error} if called outside of a scope
 */
export function resolve<T>(token: Token<T>): T {
  return useContainer().get(token);
}

/**
 * Resolves a map of tokens from a scope context.
 *
 * @internal Used by endpoint/loader/action `.inject()` wrappers.
 * No semver guarantees. Application code should use `.inject()` instead.
 */
export function resolveInjection<M extends Record<string, Token | TagSelector | FilterOptions>>(
  tokens: M,
  scope: ScopeContext,
): ResolvedMap<M> {
  return injectionResolver(tokens)(scope);
}

/** How {@link injectionResolver} resolves one entry of an injection map. */
const BY_TOKEN = 0;
const BY_TAGS = 1;
const BY_FILTER = 2;

/**
 * The resolver of an injection map, prepared once: its entries and how each
 * resolves are read when it is built, so a wrapper that resolves the map per
 * call (per request, for an endpoint) reads no entry list and tests no token
 * kind again. It resolves as {@link resolveInjection} does. The map is read
 * when the resolver is built: an entry added to it later is not resolved.
 *
 * @internal Used by endpoint/loader/action `.inject()` wrappers.
 * No semver guarantees. Application code should use `.inject()` instead.
 */
export function injectionResolver<M extends Record<string, Token | TagSelector | FilterOptions>>(
  tokens: M,
): (scope: ScopeContext) => ResolvedMap<M> {
  const keys = Object.keys(tokens);
  const values = keys.map((key) => tokens[key] as Token | TagSelector | FilterOptions);
  const kinds = values.map((token) => (isTagSelector(token) ? BY_TAGS : isFilterOptions(token) ? BY_FILTER : BY_TOKEN));
  const count = keys.length;
  return (scope) => {
    const result: Record<string, unknown> = {};
    for (let i = 0; i < count; i++) {
      const key = keys[i] as string;
      const token = values[i];
      const kind = kinds[i];
      if (kind === BY_TAGS) {
        result[key] = scope.list({ tags: (token as TagSelector).tags });
      } else if (kind === BY_FILTER) {
        result[key] = scope.list(token as FilterOptions);
      } else {
        try {
          result[key] = scope.get(token as Token);
        } catch (err) {
          throw injectionError(err, key, token as Token);
        }
      }
    }
    return result as ResolvedMap<M>;
  };
}

/**
 * The error a failed `inject({ key: token })` throws: a {@link NotRegisteredError}
 * names the injection key, any other error is thrown as is.
 */
function injectionError(err: unknown, key: string, token: Token): unknown {
  // Detect the "not registered" case structurally (instanceof, not by string
  // name) so the actionable enrichment survives renames/subclasses and the
  // rethrown error keeps the NotRegisteredError prototype for downstream
  // instanceof checks.
  if (!(err instanceof NotRegisteredError)) return err;
  // Re-throw a real NotRegisteredError carrying the same resolution
  // metadata, with the injection key prepended so callers can see which
  // inject() token failed. The original error is preserved via `cause`.
  const enriched = new NotRegisteredError(err.token, err.containerName, err.resolutionChain, err.searchedContainers);
  enriched.message = `Failed to resolve inject({ ${key}: ${tokenName(token)} }): ${err.message}`;
  enriched.cause = err;
  return enriched;
}
