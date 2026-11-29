import {
  type FrameworkMistake,
  FrameworkMistakeException,
  frameworkDocs,
  isSchemaDescriptor,
  shouldExposeErrorStack,
} from '@putnami/runtime';

/** Where an endpoint was declared, as the builder records it. */
interface DeclarationSite {
  readonly path: string;
  readonly line?: number;
}

/**
 * Raised outside production when an endpoint slot declares a native schema
 * field that is not a schema type (`'string'`, `Date`, `[String]`, an import
 * that resolved to `undefined`). Without it the field accepts any value.
 */
export class InvalidSchemaFieldError extends FrameworkMistakeException {
  constructor(
    readonly field: string,
    readonly received: string,
    fix: string,
    site: DeclarationSite | undefined,
  ) {
    const mistake: FrameworkMistake = {
      code: 'application.invalid-schema-field',
      message: `endpoint schema field ${field} is ${received}, which is not a schema type, so it accepts any value`,
      fix,
      docs: frameworkDocs('schema', 'primitives'),
      ...(site && site.path !== 'unknown' ? { file: site.path, ...(site.line ? { line: site.line } : {}) } : {}),
    };
    super(mistake);
    this.name = 'InvalidSchemaFieldError';
  }
}

const SCHEMA_TYPES =
  'String, Number, Boolean, a descriptor (Optional, ArrayOf, Uuid, Int, …) or a nested object of those';

/** Open route generations: each checks the schema fields whatever the host's environment. */
let generations = 0;

/**
 * Runs a route generation with the schema field check on, whatever the
 * runtime production predicate says, so a build fails on an invalid field on
 * every host. The endpoints a generation imports run their check while it is open.
 */
export async function checkingSchemaFields<T>(run: () => Promise<T>): Promise<T> {
  generations++;
  try {
    return await run();
  } finally {
    generations--;
  }
}

/**
 * Checks the native schema of each declared slot once, when the endpoint is
 * declared, and throws the first invalid field. Runs during a route
 * generation, and at runtime only where the framework shows error stacks (not
 * in production nor on a Cloud Run service): a served request never runs it.
 */
export function assertNativeSchemas(slots: Readonly<Record<string, unknown>>, site: DeclarationSite | undefined): void {
  // The framework's own production predicate (NODE_ENV production or prod, a
  // Cloud Run service), the one that hides error stacks.
  if (generations === 0 && !shouldExposeErrorStack()) return;
  for (const [slot, schema] of Object.entries(slots)) {
    if (schema === undefined) continue;
    checkObject(schema, slot, site);
  }
}

function checkObject(schema: unknown, path: string, site: DeclarationSite | undefined): void {
  if (typeof schema !== 'object' || schema === null || Array.isArray(schema)) {
    throw invalid(path, schema, site);
  }
  for (const [key, value] of Object.entries(schema)) {
    checkField(value, `${path}.${key}`, site);
  }
}

function checkField(value: unknown, path: string, site: DeclarationSite | undefined): void {
  if (value === String || value === Number || value === Boolean) return;
  if (isSchemaDescriptor(value)) {
    if (value.items !== undefined) checkField(value.items, `${path}[]`, site);
    if (value.mapValue !== undefined) checkField(value.mapValue, `${path}{}`, site);
    if (value.schema !== undefined) checkObject(value.schema, path, site);
    return;
  }
  if (typeof value === 'object' && value !== null && !Array.isArray(value)) {
    checkObject(value, path, site);
    return;
  }
  throw invalid(path, value, site);
}

function invalid(path: string, value: unknown, site: DeclarationSite | undefined): InvalidSchemaFieldError {
  return new InvalidSchemaFieldError(path, describe(value), fixFor(value), site);
}

function describe(value: unknown): string {
  if (value === undefined) return 'undefined';
  if (value === null) return 'null';
  if (typeof value === 'string') return `the string '${value}'`;
  if (typeof value === 'function') return value.name ? `the class ${value.name}` : 'a function';
  if (Array.isArray(value)) return 'an array';
  return `a ${typeof value}`;
}

function fixFor(value: unknown): string {
  if (typeof value === 'string') {
    const lower = value.toLowerCase();
    if (lower === 'string' || lower === 'number' || lower === 'boolean') {
      return `write the constructor ${lower[0]?.toUpperCase()}${lower.slice(1)} instead of the string '${value}'`;
    }
    if (lower === 'date') return `write DateIso instead of the string '${value}'`;
  }
  if (value === Date) return 'write DateIso: a date travels as an ISO 8601 string';
  if (Array.isArray(value)) {
    return value.length === 1
      ? 'write ArrayOf(<item type>) instead of an array literal'
      : 'write ArrayOf(<item type>) or OneOf(...values) instead of an array literal';
  }
  if (value === undefined) {
    return `check the import of this field's type: it resolved to undefined; use ${SCHEMA_TYPES}`;
  }
  return `use ${SCHEMA_TYPES}, or a Standard Schema validator for the whole slot`;
}
