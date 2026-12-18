import {
  ConfigService,
  ContainerContext,
  type ContainerContextOptions,
  getRegisteredConfigDefinitions,
  provide,
  provideConfig,
  type Registration,
  RequirementNotMetError,
} from '@putnami/runtime';
import { SessionStoreService, setActiveStoreService } from '../session/session.store';
import type { Module } from './module';

/**
 * Build the application's {@link ContainerContext} from its registrations and
 * modules, wiring the framework-owned services (ConfigService, SessionStoreService)
 * and every tokenized config provider.
 *
 * Extracted from Application so the DI assembly is isolated from lifecycle code.
 */
export function buildAppContainerContext(
  contextOptions: ContainerContextOptions,
  registrations: readonly Registration[],
  modules: Module[],
): ContainerContext {
  const ctx = new ContainerContext('app', contextOptions);

  // Auto-register ConfigService for DI-aware config resolution.
  // This makes useConfig() delegate to ConfigService when inside the DI context,
  // providing instance-scoped caching and config.describe() support.
  ctx.register(
    provide(ConfigService, () => new ConfigService(), {
      onClose: (svc) => svc.close(),
    }),
  );

  // Auto-register SessionStoreService for DI-managed session store instances.
  // When active, getRegisteredStore() delegates to this service.
  ctx.register(
    provide(
      SessionStoreService,
      () => {
        const service = new SessionStoreService();
        setActiveStoreService(service);
        return service;
      },
      { onClose: (svc) => svc.close() },
    ),
  );

  // Auto-register providers for all configs that have been tokenized via configToken().
  // This ensures that resolve(configToken(X)) works when inside a DI scope.
  for (const config of getRegisteredConfigDefinitions()) {
    ctx.register(provideConfig(config));
  }

  // Register app-level providers
  for (const registration of registrations) {
    ctx.register(registration);
  }

  assertRequirementsMet(ctx, modules);

  // Mount all modules (depth-first order)
  for (const mod of modules) {
    ctx.mount(mod, mod.name);
  }

  return ctx;
}

/**
 * Fails on the first `require()` the root does not satisfy, naming every
 * other module that exposes the token and that the requiring module can be
 * composed with: a module reaches a sibling's provider only when the two are
 * composed with `composeModules`.
 * `ContainerContext.mount()` checks the same, but sees only the modules
 * mounted before.
 */
function assertRequirementsMet(ctx: ContainerContext, modules: readonly Module[]): void {
  const root = ctx.getRoot();
  for (const mod of modules) {
    for (const token of mod.getRequirements()) {
      if (root.hasPublic(token)) continue;
      const providedBy = modules
        .filter(
          (other) =>
            other !== mod &&
            // A module nested in the other, or around it, cannot be composed
            // with it: composeModules() of the two would mount one twice.
            !other.collectModules().includes(mod) &&
            !mod.collectModules().includes(other) &&
            other
              .getRegistrations()
              .some(({ provider }) => provider.token === token && provider.visibility !== 'private'),
        )
        .map((other) => other.name);
      // The nearest enclosing module that provides it: the innermost one
      // holds the fewest modules.
      const enclosing = modules
        .filter(
          (other) =>
            other.collectModules().includes(mod) &&
            other
              .getRegistrations()
              .some(({ provider }) => provider.token === token && provider.visibility !== 'private'),
        )
        .sort((a, b) => a.collectModules().length - b.collectModules().length)[0];
      throw new RequirementNotMetError(token, mod.name, providedBy, enclosing?.name);
    }
  }
}
