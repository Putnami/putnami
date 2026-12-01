import {
  baseTypeName,
  isNestedSchema,
  isSchemaDescriptor,
  type SchemaConstraint,
  type SchemaDefinition,
  type SchemaDescriptor,
  type SchemaPrimitive,
} from './schema';

export interface ValidationError {
  field: string;
  message: string;
}

export interface ValidateOptions {
  /** Coerce string values to the target type (useful for params / query) */
  coerce?: boolean;
  /** Label used in error messages (e.g. "params", "query", "body") */
  label?: string;
}

export interface ValidateResult {
  data: Record<string, unknown>;
  errors: ValidationError[];
}

/**
 * Validate a plain object against a SchemaDefinition.
 *
 * - Checks required / optional presence
 * - Applies default values from `Default()` descriptors
 * - Validates base types (string, number, boolean)
 * - Coerces string → number/boolean when `coerce: true` (URL params & query)
 * - Runs schema constraints (uuid, email, integer, …)
 * - Validates arrays when using `ArrayOf()`
 * - Validates nested objects
 *
 * The second call with the same schema object compiles its check with
 * {@link compileAcceptedInput} and keeps it for the later calls: a valid input
 * then costs one pass over the compiled fields, with no field path built. An
 * input the compiled check rejects, and a schema it does not cover, go through
 * the generic walk, so the errors stay the same. The compiled check reads the
 * schema once: change no schema object after you validate with it.
 *
 * @returns An object with the validated `data` and any `errors` found
 */
export function validateSchema<S extends SchemaDefinition>(
  schema: S,
  value: unknown,
  options: ValidateOptions = {},
): ValidateResult {
  const accepted = cachedAcceptedInput(schema, options.coerce === true);
  if (accepted !== undefined) {
    const data = accepted(value);
    if (data !== undefined) return { data, errors: [] };
  }
  const errors: ValidationError[] = [];
  const label = options.label ?? 'field';
  const input = asInputObject(value);
  const data = validateObjectFields(schema, input, label, options, errors);
  return { data, errors };
}

/**
 * The check of one schema, compiled once: for an input {@link validateSchema}
 * accepts it returns the `data` `validateSchema` returns, and `undefined` for
 * an input `validateSchema` rejects, whose errors `validateSchema` then reports.
 * It also gives `undefined` for an array with holes, which `validateSchema`
 * accepts: JSON has none, and the caller then validates with `validateSchema`.
 * Like `validateSchema`, it reads a non-object input as an empty object.
 */
export type AcceptedInput = (value: unknown) => Record<string, unknown> | undefined;

/**
 * Compiles the {@link AcceptedInput} of a schema whose values all end in a
 * scalar: `String`, `Number`, `Boolean`, or a descriptor of base type
 * `string`, `number` or `boolean` with its constraints, `Optional` and
 * `Default`; and `ArrayOf`, `MapOf` and nested objects of such values, at any
 * depth. A caller then pays one pass over the compiled fields for a valid
 * input, instead of walking the schema and building the field paths again; an
 * input it does not accept goes to `validateSchema`, so the errors stay those
 * `validateSchema` reports. The constraints of such an input run twice, here
 * and in `validateSchema`; constraints are stateless, so both runs agree.
 * `undefined` for a schema with a value of another base type at any depth, or
 * with a nested schema that holds itself, which keeps `validateSchema` alone.
 */
export function compileAcceptedInput(
  schema: SchemaDefinition,
  options: ValidateOptions = {},
): AcceptedInput | undefined {
  const fields = compileFields(schema, options.coerce === true, new Set());
  if (fields === undefined) return undefined;
  return (value) => fields(asInputObject(value));
}

// ---------------------------------------------------------------------------
// Compiled checks
// ---------------------------------------------------------------------------

/** What {@link validateSchema} knows of a schema object: seen once, compiled, or left to the walk. */
type KnownSchema = AcceptedInput | 'seen-once' | 'walk';

/** The schemas `validateSchema` saw, without and with string coercion. */
const plainSchemas = new WeakMap<SchemaDefinition, KnownSchema>();
const coercingSchemas = new WeakMap<SchemaDefinition, KnownSchema>();

/**
 * The compiled check of a schema, built at its second validation, so a schema
 * built for one call (a partial schema, a literal in a handler) pays no
 * compile. `undefined` at the first validation, and for a schema
 * {@link compileAcceptedInput} does not cover.
 */
function cachedAcceptedInput(schema: SchemaDefinition, coerceStrings: boolean): AcceptedInput | undefined {
  const known = coerceStrings ? coercingSchemas : plainSchemas;
  const state = known.get(schema);
  if (typeof state === 'function') return state;
  if (state === 'walk') return undefined;
  if (state === undefined) {
    known.set(schema, 'seen-once');
    return undefined;
  }
  const compiled = compileAcceptedInput(schema, { coerce: coerceStrings });
  known.set(schema, compiled ?? 'walk');
  return compiled;
}

/** What a compiled check returns for a value `validateSchema` reports an error for. */
const REJECTED: unique symbol = Symbol('rejected');

/** The compiled check of one value: the value `validateSchema` returns for it, or {@link REJECTED}. */
type ValueCheck = (raw: unknown) => unknown;

/** The compiled check of an object's fields: the data `validateSchema` returns, or `undefined`. */
type FieldsCheck = (input: Record<string, unknown>) => Record<string, unknown> | undefined;

/** One field of a compiled object, with what its check needs read once. */
interface CompiledField {
  readonly key: string;
  readonly check: ValueCheck;
  readonly defaultValue: unknown;
  readonly required: boolean;
}

/** The base types a compiled check accepts a scalar of, with their check as `checkBaseType` does it. */
const COMPILED_BASE_TYPES: ReadonlyMap<string, (value: unknown) => boolean> = new Map([
  ['string', (value: unknown) => typeof value === 'string'],
  ['number', (value: unknown) => typeof value === 'number' && !Number.isNaN(value)],
  ['boolean', (value: unknown) => typeof value === 'boolean'],
]);

/**
 * Compiles the fields of an object as `validateObjectFields` checks them:
 * presence, default, then the value. `open` holds the schemas being compiled,
 * so a schema that holds itself stays with the walk.
 */
function compileFields(
  schema: SchemaDefinition,
  coerceStrings: boolean,
  open: Set<SchemaDefinition>,
): FieldsCheck | undefined {
  if (open.has(schema)) return undefined;
  open.add(schema);
  const fields: CompiledField[] = [];
  for (const [key, prop] of Object.entries(schema)) {
    const check = compileValue(prop, coerceStrings, open);
    if (check === undefined) return undefined;
    const descriptor = getDescriptor(prop);
    fields.push({ key, check, defaultValue: descriptor?.default, required: isRequiredField(descriptor) });
  }
  open.delete(schema);
  return (input) => {
    const data: Record<string, unknown> = {};
    for (const field of fields) {
      const raw = input[field.key];
      const value = isMissingValue(raw) ? field.defaultValue : raw;
      if (isMissingValue(value)) {
        if (field.required) return undefined;
        continue;
      }
      const checked = field.check(value);
      if (checked === REJECTED) return undefined;
      data[field.key] = checked;
    }
    return data;
  };
}

/**
 * Compiles the check of one value, in the order of the branches
 * `validatePrimitive` takes: array, map, nested object, then scalar.
 */
function compileValue(
  prop: SchemaPrimitive,
  coerceStrings: boolean,
  open: Set<SchemaDefinition>,
): ValueCheck | undefined {
  const descriptor = getDescriptor(prop);
  if (descriptor?.array && descriptor.items) {
    const item = compileValue(descriptor.items as SchemaPrimitive, coerceStrings, open);
    return item && ((raw) => acceptArray(raw, item));
  }
  if (descriptor?.map && descriptor.mapValue) {
    const entry = compileValue(descriptor.mapValue as SchemaPrimitive, coerceStrings, open);
    return entry && ((raw) => acceptMap(raw, entry));
  }
  const nested = descriptor?.schema ?? (isNestedSchema(prop) ? prop : undefined);
  if (nested) {
    const fields = compileFields(nested as SchemaDefinition, coerceStrings, open);
    return fields && ((raw) => (isObjectRecord(raw) ? (fields(raw) ?? REJECTED) : REJECTED));
  }
  const expectedType = baseTypeName(prop);
  const isBaseType = COMPILED_BASE_TYPES.get(expectedType);
  if (isBaseType === undefined) return undefined;
  return compileScalar(expectedType, isBaseType, descriptor?.constraints ?? [], coerceStrings);
}

/** The check of a scalar as `validateScalar` does it: coercion when asked, the base type, each constraint. */
function compileScalar(
  expectedType: string,
  isBaseType: (value: unknown) => boolean,
  constraints: readonly SchemaConstraint[],
  coerceStrings: boolean,
): ValueCheck {
  if (constraints.length === 0 && !coerceStrings) {
    return (raw) => (isBaseType(raw) ? raw : REJECTED);
  }
  return (raw) => {
    const value = coerceStrings && typeof raw === 'string' ? coerce(raw, expectedType) : raw;
    if (!isBaseType(value)) return REJECTED;
    for (const constraint of constraints) {
      if (!constraint.validate(value)) return REJECTED;
    }
    return value;
  };
}

/** The items of an array, each checked, in a new array, as `validateArray` returns them. */
function acceptArray(raw: unknown, item: ValueCheck): unknown {
  if (!Array.isArray(raw)) return REJECTED;
  const items: unknown[] = [];
  for (let index = 0; index < raw.length; index++) {
    const checked = item(raw[index]);
    if (checked === REJECTED) return REJECTED;
    items.push(checked);
  }
  return items;
}

/** The entries of a map, each checked, in a null-prototype object, as `validateMap` returns them. */
function acceptMap(raw: unknown, entry: ValueCheck): unknown {
  if (!isObjectRecord(raw)) return REJECTED;
  const map: Record<string, unknown> = Object.create(null);
  for (const key of Object.keys(raw)) {
    const checked = entry(raw[key]);
    if (checked === REJECTED) return REJECTED;
    map[key] = checked;
  }
  return map;
}

// ---------------------------------------------------------------------------
// Internal
// ---------------------------------------------------------------------------

interface ValidationBranchResult {
  handled: boolean;
  value: unknown;
}

const UNHANDLED_BRANCH: ValidationBranchResult = { handled: false, value: undefined };

function asInputObject(value: unknown): Record<string, unknown> {
  return (typeof value === 'object' && value !== null ? value : {}) as Record<string, unknown>;
}

function isMissingValue(value: unknown): value is null | undefined {
  return value === undefined || value === null;
}

function isObjectRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function getDescriptor(prop: SchemaPrimitive): SchemaDescriptor | undefined {
  return isSchemaDescriptor(prop) ? prop : undefined;
}

function resolveInputValue(raw: unknown, descriptor: SchemaDescriptor | undefined): unknown {
  if (isMissingValue(raw) && descriptor?.default !== undefined) {
    return descriptor.default;
  }
  return raw;
}

function isRequiredField(descriptor: SchemaDescriptor | undefined): boolean {
  if (!descriptor) {
    return true;
  }
  return descriptor.optional !== true && descriptor.default === undefined;
}

function validateObjectFields(
  schema: SchemaDefinition,
  input: Record<string, unknown>,
  parentPath: string,
  options: ValidateOptions,
  errors: ValidationError[],
): Record<string, unknown> {
  const result: Record<string, unknown> = {};

  for (const [key, prop] of Object.entries(schema)) {
    const fieldPath = `${parentPath}.${key}`;
    const descriptor = getDescriptor(prop);
    const value = resolveInputValue(input[key], descriptor);

    if (isMissingValue(value)) {
      if (isRequiredField(descriptor)) {
        errors.push({ field: fieldPath, message: `${fieldPath} is required` });
      }
      continue;
    }

    const validated = validatePrimitive(prop, value, fieldPath, options, errors);
    if (validated !== undefined) {
      result[key] = validated;
    }
  }

  return result;
}

function validatePrimitive(
  prop: SchemaPrimitive,
  raw: unknown,
  path: string,
  options: ValidateOptions,
  errors: ValidationError[],
): unknown {
  const descriptor = getDescriptor(prop);
  const collection = validateCollection(descriptor, raw, path, options, errors);

  if (collection.handled) {
    return collection.value;
  }

  // `Desc(text, { ... })` wraps a nested object in a descriptor that carries
  // the description metadata. Recurse into descriptor.schema before falling
  // back to the bare nested-schema branch so wrapped and unwrapped nested
  // objects validate identically.
  if (descriptor?.schema) {
    return validateNestedObject(descriptor.schema as SchemaDefinition, raw, path, options, errors);
  }

  if (isNestedSchema(prop)) {
    return validateNestedObject(prop as SchemaDefinition, raw, path, options, errors);
  }

  return validateScalar(prop, descriptor, raw, path, options, errors);
}

function validateCollection(
  descriptor: SchemaDescriptor | undefined,
  raw: unknown,
  path: string,
  options: ValidateOptions,
  errors: ValidationError[],
): ValidationBranchResult {
  const arrayResult = validateArray(descriptor, raw, path, options, errors);
  if (arrayResult.handled) {
    return arrayResult;
  }
  return validateMap(descriptor, raw, path, options, errors);
}

function validateArray(
  descriptor: SchemaDescriptor | undefined,
  raw: unknown,
  path: string,
  options: ValidateOptions,
  errors: ValidationError[],
): ValidationBranchResult {
  if (!descriptor?.array || !descriptor.items) {
    return UNHANDLED_BRANCH;
  }

  if (!Array.isArray(raw)) {
    errors.push({ field: path, message: `${path} must be an array` });
    return { handled: true, value: undefined };
  }

  const items = raw.map((item, index) =>
    validatePrimitive(descriptor.items as SchemaPrimitive, item, `${path}[${index}]`, options, errors),
  );
  return { handled: true, value: items };
}

function validateMap(
  descriptor: SchemaDescriptor | undefined,
  raw: unknown,
  path: string,
  options: ValidateOptions,
  errors: ValidationError[],
): ValidationBranchResult {
  if (!descriptor?.map || !descriptor.mapValue) {
    return UNHANDLED_BRANCH;
  }

  if (!isObjectRecord(raw)) {
    errors.push({ field: path, message: `${path} must be an object (map)` });
    return { handled: true, value: undefined };
  }

  // Null-prototype object so a user-supplied `__proto__` (or `constructor`) key
  // becomes a plain own entry instead of reassigning the result's prototype.
  const mapResult: Record<string, unknown> = Object.create(null);
  for (const [key, value] of Object.entries(raw)) {
    const validated = validatePrimitive(
      descriptor.mapValue as SchemaPrimitive,
      value,
      `${path}[${key}]`,
      options,
      errors,
    );
    if (validated !== undefined) {
      mapResult[key] = validated;
    }
  }

  return { handled: true, value: mapResult };
}

function validateNestedObject(
  schema: SchemaDefinition,
  raw: unknown,
  path: string,
  options: ValidateOptions,
  errors: ValidationError[],
): Record<string, unknown> | undefined {
  if (!isObjectRecord(raw)) {
    errors.push({ field: path, message: `${path} must be an object` });
    return undefined;
  }

  return validateNested(schema, raw, path, options, errors);
}

function validateScalar(
  prop: SchemaPrimitive,
  descriptor: SchemaDescriptor | undefined,
  raw: unknown,
  path: string,
  options: ValidateOptions,
  errors: ValidationError[],
): unknown {
  const expectedType = baseTypeName(prop);
  const value = options.coerce && typeof raw === 'string' ? coerce(raw, expectedType) : raw;

  if (!checkBaseType(value, expectedType)) {
    errors.push({ field: path, message: `${path} must be of type ${expectedType}` });
    return undefined;
  }

  applyConstraints(descriptor, value, path, errors);
  return value;
}

function applyConstraints(
  descriptor: SchemaDescriptor | undefined,
  value: unknown,
  path: string,
  errors: ValidationError[],
): void {
  if (!descriptor?.constraints) {
    return;
  }

  for (const constraint of descriptor.constraints) {
    if (!constraint.validate(value)) {
      errors.push({ field: path, message: `${path} ${constraint.message}` });
    }
  }
}

function checkBaseType(value: unknown, expected: string): boolean {
  if (expected === 'string') return typeof value === 'string';
  if (expected === 'number') return typeof value === 'number' && !Number.isNaN(value);
  if (expected === 'boolean') return typeof value === 'boolean';
  if (expected === 'array') return Array.isArray(value);
  if (expected === 'map') return typeof value === 'object' && value !== null && !Array.isArray(value);
  if (expected === 'file') return typeof Blob !== 'undefined' && value instanceof Blob;
  return true;
}

function coerce(raw: string, expected: string): unknown {
  if (expected === 'number') {
    const n = Number(raw);
    return Number.isNaN(n) ? raw : n;
  }
  if (expected === 'boolean') {
    if (raw === 'true') return true;
    if (raw === 'false') return false;
    return raw;
  }
  return raw;
}

function validateNested(
  schema: SchemaDefinition,
  raw: unknown,
  parentPath: string,
  options: ValidateOptions,
  errors: ValidationError[],
): Record<string, unknown> {
  return validateObjectFields(schema, raw as Record<string, unknown>, parentPath, options, errors);
}
