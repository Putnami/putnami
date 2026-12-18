import { type FrameworkMistake, type FrameworkMistakeError, formatMistake, frameworkDocs } from '../mistake';
import type { Token, ValidationIssue } from './inject.type';
import { tokenName } from './token';

/** The dependency injection page, where each DI mistake is explained. */
const DI_PAGE = 'dependency-injection';

/**
 * Base error for all DI-related errors.
 */
export class DiError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'DiError';
  }
}

/**
 * Formats a resolution chain for inclusion in error messages.
 * Shows the path of dependencies that led to the error.
 *
 * @internal
 */
function formatResolutionChain(chain: Token[]): string {
  if (chain.length === 0) return '';
  return `\n  Resolution chain: ${chain.map(tokenName).join(' → ')}`;
}

/**
 * Thrown when a token is not found in the container hierarchy.
 *
 * When resolution spans several containers (e.g. a root plus mounted modules),
 * pass `searchedContainers` so the message lists every container that was
 * checked. This keeps the hint actionable instead of naming only the root.
 */
export class NotRegisteredError extends DiError implements FrameworkMistakeError {
  readonly mistake: FrameworkMistake;

  constructor(
    public readonly token: Token,
    public readonly containerName: string,
    public readonly resolutionChain: Token[] = [],
    public readonly searchedContainers: string[] = [],
  ) {
    const chainInfo = formatResolutionChain(resolutionChain);
    const searchedInfo =
      searchedContainers.length > 0 ? `\n  Searched containers: ${searchedContainers.join(', ')}` : '';
    const name = tokenName(token);
    const mistake: FrameworkMistake = {
      code: 'di.not-registered',
      message: `${name} is not registered in container '${containerName}' or its parents.${searchedInfo}${chainInfo}`,
      fix: `add .provide(${name}) to your application or to the module that resolves it`,
      docs: frameworkDocs(DI_PAGE, 'provider-registration'),
    };
    super(formatMistake(mistake));
    this.mistake = mistake;
    this.name = 'NotRegisteredError';
  }
}

/**
 * Thrown when a circular dependency is detected.
 * Includes the full chain for debugging.
 */
export class CircularDependencyError extends DiError implements FrameworkMistakeError {
  readonly mistake: FrameworkMistake;

  constructor(public readonly chain: Token[]) {
    const names = chain.map(tokenName);
    const mistake: FrameworkMistake = {
      code: 'di.circular-dependency',
      message: `Circular dependency detected: ${names.join(' → ')}`,
      fix: 'break the cycle by extracting shared logic into a separate service, or use a factory with lazy resolution',
      docs: frameworkDocs(DI_PAGE, 'validation'),
    };
    super(formatMistake(mistake));
    this.mistake = mistake;
    this.name = 'CircularDependencyError';
  }
}

/**
 * Thrown when a singleton provider depends on a scoped provider
 * and proxy support is not available.
 */
export class ScopeViolationError extends DiError {
  constructor(
    public readonly singletonToken: Token,
    public readonly scopedToken: Token,
  ) {
    super(
      `Scope violation: singleton ${tokenName(singletonToken)} depends on scoped ${tokenName(scopedToken)}. ` +
        'The scoped dependency will be auto-proxied to resolve from the current scope.',
    );
    this.name = 'ScopeViolationError';
  }
}

/**
 * Thrown when validation fails during `start()`.
 * Contains all validation issues.
 */
export class ContainerValidationError extends DiError implements FrameworkMistakeError {
  /** The first issue that blocks the start, with its fix: the one to correct first. */
  readonly mistake: FrameworkMistake;

  constructor(public readonly issues: ValidationIssue[]) {
    const summary = issues
      .map((i) => `  - [${i.type}] ${i.message}${issueFix(i) ? ` (fix: ${issueFix(i)})` : ''}`)
      .join('\n');
    const first = issues.find((i) => issueFix(i)) ?? issues[0];
    const docs = frameworkDocs(DI_PAGE, 'validation');
    super(`Container validation failed with ${issues.length} issue(s):\n${summary}\n  Docs: ${docs}`);
    this.mistake = {
      code: `di.${first?.type ?? 'invalid-container'}`,
      message: first?.message ?? 'Container validation failed',
      fix: (first && issueFix(first)) ?? 'correct each issue the message lists',
      docs,
    };
    this.name = 'ContainerValidationError';
  }
}

/** The change that fixes a validation issue, when the issue names one. */
function issueFix(issue: ValidationIssue): string | undefined {
  if (issue.type === 'missing-dependency' && issue.tokens.length >= 2) {
    const [owner, dependency] = issue.tokens as [Token, Token];
    return `add .provide(${tokenName(dependency)}) to your application or to the module that registers ${tokenName(owner)}, or remove it from the deps of ${tokenName(owner)}`;
  }
  if (issue.type === 'circular-dependency') {
    return 'break the cycle by extracting shared logic into a separate service, or use a factory with lazy resolution';
  }
  return undefined;
}

/**
 * Thrown when `get()` is called on a closed container.
 */
export class ContainerClosedError extends DiError {
  constructor(public readonly containerName: string) {
    super(`Container '${containerName}' is closed`);
    this.name = 'ContainerClosedError';
  }
}

/**
 * Thrown when the same token is registered twice in the same container.
 */
export class DuplicateProviderError extends DiError implements FrameworkMistakeError {
  readonly mistake: FrameworkMistake;

  constructor(
    public readonly token: Token,
    public readonly containerName: string,
  ) {
    const mistake: FrameworkMistake = {
      code: 'di.duplicate-provider',
      message: `Duplicate provider for ${tokenName(token)} in container '${containerName}'.`,
      fix: 'register each token once per container; move the second registration to another module or container',
      docs: frameworkDocs(DI_PAGE, 'provider-registration'),
    };
    super(formatMistake(mistake));
    this.mistake = mistake;
    this.name = 'DuplicateProviderError';
  }
}

/**
 * Thrown when a module's `require()` dependency is not satisfied by its parent.
 */
export class RequirementNotMetError extends DiError implements FrameworkMistakeError {
  readonly mistake: FrameworkMistake;

  /**
   * @param providedBy - The sibling modules that expose the token: a module
   *   reaches a sibling's provider only when the two are composed, so the fix
   *   then names `composeModules`.
   * @param enclosedBy - The module the requiring module is nested in, when it
   *   provides the token: a nested module reaches only the application's
   *   providers, so the fix composes it with a module that holds the token.
   */
  constructor(
    public readonly token: Token,
    public readonly moduleName: string,
    public readonly providedBy: readonly string[] = [],
    public readonly enclosedBy?: string,
  ) {
    const name = tokenName(token);
    const mistake: FrameworkMistake = {
      code: 'di.requirement-not-met',
      message: enclosedBy
        ? `Module '${moduleName}' requires ${name}, which module '${enclosedBy}' around it provides, but a nested module reaches only the application's providers.`
        : providedBy.length > 0
          ? `Module '${moduleName}' requires ${name}, which module '${providedBy[0]}' provides, but the two are not composed.`
          : `Module '${moduleName}' requires ${name} but it is not available in the parent container.`,
      fix: enclosedBy
        ? `move .provide(${name}) from ${enclosedBy} to your application before .use(${enclosedBy}), or, when ${enclosedBy} itself does not use ${name}, move it into a module of its own composed with ${moduleName}, as ${enclosedBy}.use(composeModules([<module that provides ${name}>, ${moduleName}]))`
        : providedBy.length > 0
          ? `compose them with composeModules([${providedBy[0]}, ${moduleName}]) and .use() the result, or add .provide(${name}) to your application before .use(${moduleName})`
          : `add .provide(${name}) to your application before .use(${moduleName}), or compose ${moduleName} with the module that provides ${name} using composeModules()`,
      docs: frameworkDocs(DI_PAGE, 'module-requirements'),
    };
    super(formatMistake(mistake));
    this.mistake = mistake;
    this.name = 'RequirementNotMetError';
  }
}
