import type { BuiltCheck } from '@putnami/runtime';
import type { RouteHandler } from './route.type';

/** The source of one input's check, as a generated module writes it. */
export interface RouteCheckSource {
  /** The digest of the check's code: the module of another schema's check is another shape. */
  readonly digest: string;
  /** The check's factory, as TypeScript: `(values) => AcceptedInput`. */
  readonly source: string;
}

/**
 * The input checks of an endpoint's route: the source a generated routes
 * module writes for each input, and the checks such a module installs at
 * start, so the route validates without building a function from source.
 */
export interface RouteInputChecks {
  /** The source of each input's check (`params`, `query`, `headers`, `body`), in that order. */
  sources(): Readonly<Record<string, RouteCheckSource>>;
  /** Installs the checks a generated module holds, by input. */
  install(checks: Readonly<Record<string, BuiltCheck>>): void;
  /** Compiles the checks no build wrote and no module installed: the server calls it at start. */
  prepare(): void;
}

/**
 * The key a route's handler carries its input checks under. `Symbol.for`
 * keeps them readable when generated routes and the root HTTP plugin resolve
 * the framework from two locations.
 */
const INPUT_CHECKS = Symbol.for('putnami.http.inputChecks');

type CheckingHandler = RouteHandler & { [INPUT_CHECKS]?: RouteInputChecks };

/** Records on `handler` the input checks it validates with, and returns it. */
export function withInputChecks<H extends RouteHandler>(handler: H, checks: RouteInputChecks): H {
  (handler as CheckingHandler)[INPUT_CHECKS] = checks;
  return handler;
}

/** The input checks `handler` validates with, or `undefined` when it records none. */
export function inputChecksOf(handler: RouteHandler): RouteInputChecks | undefined {
  return (handler as CheckingHandler)[INPUT_CHECKS];
}
