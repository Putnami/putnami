import { useLogger } from '../logger';
import type { Container, DiDebugLogger } from './container';
import type { Provider, ResolveFn, Token, TraceSink } from './inject.type';
import { createTracingProxy } from './proxy';
import { tokenName } from './token';

const IS_PRODUCTION = process.env.NODE_ENV === 'production';

/**
 * Creates a debug logger for DI events. One-time-per-token-pair dedup for scope proxy logs.
 * Returns undefined in production or when debug is disabled.
 * @internal
 */
export function createDiDebugLogger(debug?: boolean): DiDebugLogger | undefined {
  if (!debug || IS_PRODUCTION) return undefined;

  const logger = useLogger('putnami:di');
  const loggedScopeProxies = new Set<string>();

  return {
    onResolve(token, container, cached) {
      const label = cached ? 'cached' : 'new';
      logger.debug(`[resolve] ${tokenName(token)} (${label}) from '${container}'`);
    },
    onScopeProxy(singletonToken, scopedToken) {
      const key = `${tokenName(singletonToken)}->${tokenName(scopedToken)}`;
      if (loggedScopeProxies.has(key)) return;
      loggedScopeProxies.add(key);
      logger.debug(
        `[scope-proxy] Singleton ${tokenName(singletonToken)} depends on scoped ${tokenName(scopedToken)}. ` +
          'A scope proxy will delegate to the current scope at access time.',
      );
    },
    onScopeCreate() {
      logger.debug('[scope] Created new scope');
    },
    onScopeClose() {
      logger.debug('[scope] Scope closed');
    },
  };
}

/**
 * Apply tracing proxy to all providers in a container.
 * Wraps resolved instances with a proxy that reports method calls to the trace sink.
 * @internal
 */
export function applyTracing(container: Container, sink: TraceSink, moduleName?: string): void {
  for (const [token] of container.getProviders()) {
    const provider = container.findProvider(token);
    if (!provider) continue;

    const providerProxy = provider.proxy;
    if (providerProxy === false) continue;
    const providerTracing =
      typeof providerProxy === 'object' ? providerProxy.tracing : providerProxy === true || undefined;
    if (providerTracing === false) continue;

    const instance = container.getInstance(token);
    if (instance && typeof instance === 'object') {
      const wrapped = createTracingProxy(instance as object, { token: tokenName(token), module: moduleName }, sink);
      container.setInstance(token, wrapped);
    }
  }
}

/**
 * Collect scoped providers from the root and all module containers.
 * Computed once at start() to avoid O(M×P) iteration on every scope() call.
 *
 * Every scoped provider lives in the request scope, whose parent is the root.
 * A module's scoped provider still resolves in its module, exactly as the
 * module's validation at start() checked: a dependency its module sees as
 * scoped comes from the request scope, any other from the module container,
 * which sees the module's private providers and the root.
 * @internal
 */
export function collectScopedProviders(root: Container, moduleContainers: Container[]): Array<{ provider: Provider }> {
  const cache: Array<{ provider: Provider }> = [];

  for (const [, provider] of root.getProviders()) {
    if (provider.scope === 'scoped') {
      cache.push({ provider });
    }
  }

  for (const container of moduleContainers) {
    for (const [, provider] of container.getProviders()) {
      if (provider.scope === 'scoped') {
        cache.push({ provider: resolvedInModule(provider, container) });
      }
    }
  }

  return cache;
}

/**
 * The scoped provider of a module, with a factory that resolves a dependency
 * its module sees as scoped from the request scope, and any other from its
 * module. Which one a token is, is read once per token.
 */
function resolvedInModule(provider: Provider, home: Container): Provider {
  const factory = provider.factory as (resolve: ResolveFn) => unknown;
  const fromScope = new Map<Token, boolean>();
  const isScoped = (dep: Token): boolean => {
    let scoped = fromScope.get(dep);
    if (scoped === undefined) {
      scoped = home.findVisibleProvider(dep)?.scope === 'scoped';
      fromScope.set(dep, scoped);
    }
    return scoped;
  };
  return {
    ...provider,
    factory: (resolve: ResolveFn) => {
      const inModule: ResolveFn = Object.assign(
        <D>(dep: Token<D>): D => (isScoped(dep) ? resolve(dep) : home.get(dep)),
        {
          all: resolve.all,
        },
      );
      return factory(inModule);
    },
  } as Provider;
}
