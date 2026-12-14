import {
  baseTypeName,
  codePointLength,
  isNestedSchema,
  isSchemaDescriptor,
  type LengthBound,
  lengthBoundOf,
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
  /**
   * `false` validates with the generic walk alone and compiles no check for
   * the schema, as for a schema validated a few times only, such as a
   * configuration's. By default, a schema's check is compiled at its second
   * validation.
   */
  compile?: boolean;
}

export interface ValidateResult {
  data: Record<string, unknown>;
  /**
   * The errors found, empty for a valid input. A valid input gets one shared
   * frozen empty array: copy it before you add an error of your own.
   */
  errors: readonly ValidationError[];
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
 * A valid input gets new `data` and one shared frozen empty `errors` array,
 * which allocates nothing: copy `errors` before you add to it.
 *
 * @returns An object with the validated `data` and any `errors` found
 */
export function validateSchema<S extends SchemaDefinition>(
  schema: S,
  value: unknown,
  options?: ValidateOptions,
): ValidateResult {
  const accepted = options?.compile === false ? undefined : cachedAcceptedInput(schema, options?.coerce === true);
  if (accepted !== undefined) {
    const data = accepted(value);
    if (data !== undefined) return { data, errors: NO_ERRORS };
  }
  const errors: ValidationError[] = [];
  const label = options?.label ?? 'field';
  const input = asInputObject(value);
  const data = validateObjectFields(schema, input, label, options ?? NO_OPTIONS, errors);
  return { data, errors: errors.length === 0 ? NO_ERRORS : errors };
}

/**
 * The options of a call that passes none: one object, which no one changes. A
 * literal, not an `Object.freeze` call, which a bundle that never validates
 * would keep.
 */
const NO_OPTIONS: Readonly<ValidateOptions> = {};

/**
 * The errors of every valid input: one empty array, so a valid input allocates
 * none. {@link cachedAcceptedInput} freezes it at the first validation of each
 * schema, before any call returns it: a literal, not an `Object.freeze` call,
 * which a bundle that never validates would keep.
 */
const NO_ERRORS: readonly ValidationError[] = [];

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
 *
 * On a server runtime that builds functions from source (Bun, Node.js, Deno),
 * the check is one function generated for the schema, with its field names
 * written in its code: about two times faster than a tree of closures, whose
 * shared code reads each field name from a variable. A runtime that refuses it
 * (a Cloudflare worker), and every browser, gets the closure tree: a browser
 * never tries, so its content security policy reports nothing. Both forms
 * accept the same inputs and return the same data.
 */
export function compileAcceptedInput(schema: SchemaDefinition, options?: ValidateOptions): AcceptedInput | undefined {
  const coerceStrings = options?.coerce === true;
  if (generatesFunctions()) {
    const generated = generateAcceptedInput(schema, coerceStrings);
    if (generated !== 'refused') return generated;
  }
  return compileAcceptedInputTree(schema, coerceStrings);
}

/**
 * The {@link AcceptedInput} of a schema as a tree of closures, one per value:
 * the form of a runtime that builds no function from source.
 */
export function compileAcceptedInputTree(schema: SchemaDefinition, coerceStrings: boolean): AcceptedInput | undefined {
  const fields = compileFields(schema, coerceStrings, new Set());
  if (fields === undefined) return undefined;
  return (value) => fields(asInputObject(value));
}

/** A schema compiled once by {@link compileSchema}: its checks, for a service's own data. */
export interface CompiledSchema {
  /** Whether {@link validateSchema} accepts `value`, defaults and coercion applied. */
  check(value: unknown): boolean;
  /**
   * The errors {@link validateSchema} reports for `value`: one shared frozen
   * empty array for a valid value, which you copy before you add to it.
   */
  errors(value: unknown): readonly ValidationError[];
}

/**
 * Compiles a schema once, for a service that validates its own data with the
 * schema it declared, as TypeBox's `TypeCompiler` does: `check(value)` says
 * whether {@link validateSchema} accepts the value, and `errors(value)` lists
 * the errors it reports. A valid value costs one pass over the compiled fields
 * ({@link compileAcceptedInput}); a rejected value, and a schema the compiled
 * check does not cover, go through the walk of `validateSchema`, so the
 * verdict and the errors stay its own. Change no schema object after you
 * compile it.
 *
 * @example
 * ```ts
 * const Task = compileSchema({ title: Constrained(MinLength(1), MaxLength(200)), done: Optional(Boolean) });
 * const valid = items.filter((item) => Task.check(item));
 * ```
 */
export function compileSchema(schema: SchemaDefinition, options?: ValidateOptions): CompiledSchema {
  const accepted = compileAcceptedInput(schema, options);
  const walk = (value: unknown): readonly ValidationError[] => {
    const errors: ValidationError[] = [];
    validateObjectFields(schema, asInputObject(value), options?.label ?? 'field', options ?? NO_OPTIONS, errors);
    if (errors.length > 0) return errors;
    Object.freeze(NO_ERRORS);
    return NO_ERRORS;
  };
  if (accepted === undefined) {
    return { check: (value) => walk(value).length === 0, errors: walk };
  }
  return {
    check: (value) => accepted(value) !== undefined || walk(value).length === 0,
    errors: (value) => {
      if (accepted(value) === undefined) return walk(value);
      Object.freeze(NO_ERRORS);
      return NO_ERRORS;
    },
  };
}

// ---------------------------------------------------------------------------
// Generated checks
// ---------------------------------------------------------------------------

/** Whether this runtime builds functions from source, probed on the first compile. */
let functionsFromSource: boolean | undefined;

/**
 * Whether {@link generateAcceptedInput} may run: only on a server runtime,
 * which `process.versions.node` names (Bun and Deno set it too), and only once
 * a first function built from source ran.
 */
function generatesFunctions(): boolean {
  if (functionsFromSource === undefined) {
    const versions = (globalThis as { process?: { versions?: Record<string, unknown> } }).process?.versions;
    functionsFromSource = typeof versions?.['node'] === 'string' && buildsFromSource();
  }
  return functionsFromSource;
}

function buildsFromSource(): boolean {
  try {
    return new Function('return true')() === true;
  } catch {
    return false;
  }
}

/**
 * The source of one generated check: its lines, and the values its code reads
 * from outside (defaults and constraints), each bound once to a constant `kN`.
 */
class CheckSource {
  constructor(readonly typed: boolean) {}

  readonly lines: string[] = [];
  readonly values: unknown[] = [];
  private count = 0;

  /** A new variable name, unique in the check. */
  name(prefix: string): string {
    return `${prefix}${this.count++}`;
  }

  /** The constant that holds `value` in the check. */
  value(value: unknown): string {
    this.values.push(value);
    return `k${this.values.length - 1}`;
  }
}

/**
 * Generates the {@link AcceptedInput} of a schema as one function, built from
 * the source {@link emitAcceptedInput} writes. `undefined` for a schema the
 * closure tree does not cover either; `'refused'` when the runtime refuses to
 * build the function.
 */
function generateAcceptedInput(
  schema: SchemaDefinition,
  coerceStrings: boolean,
): AcceptedInput | undefined | 'refused' {
  const emitted = emitCheck(schema, coerceStrings, false);
  if (emitted === undefined) return undefined;
  try {
    return (new Function(`return ${emitted.source}`)() as AcceptedInputFactory)(emitted.values);
  } catch {
    return 'refused';
  }
}

/**
 * The check of a schema, as the source of a function that takes the values
 * its code reads from outside (its defaults and constraints, in the order
 * {@link AcceptedInputSource.values} lists them) and returns the
 * {@link AcceptedInput}.
 */
export type AcceptedInputFactory = (values: readonly unknown[]) => AcceptedInput;

/** The source of a schema's check, as {@link emitAcceptedInput} writes it. */
export interface AcceptedInputSource {
  /** An arrow function `(values) => AcceptedInput`: plain JavaScript, or TypeScript with `typed`. */
  readonly source: string;
  /** The values the check reads from outside, which its factory takes. */
  readonly values: readonly unknown[];
  /** The digest of the check's code, the same with or without types: another schema's check has another. */
  readonly digest: string;
}

/**
 * A check written at build for a schema: the digest of its code and its
 * factory. {@link bindAcceptedInput} binds it to the schema's values at start.
 */
export interface BuiltCheck {
  readonly digest: string;
  readonly create: AcceptedInputFactory;
}

/**
 * Writes the {@link AcceptedInput} of a schema as source, which reproduces the
 * closure tree of {@link compileAcceptedInputTree} step by step: the same
 * presence, default, coercion, base type and constraint checks, in the same
 * order, and the same data. Field names enter the code only as JSON string
 * literals, and every other value (a default, a constraint) is read from the
 * values the factory takes, never written in the code. A build writes it in
 * a generated module, so the server builds no function from source. With
 * `typed`, the source is TypeScript. `undefined` for a schema the closure
 * tree does not cover either.
 */
export function emitAcceptedInput(
  schema: SchemaDefinition,
  options?: ValidateOptions & { readonly typed?: boolean },
): AcceptedInputSource | undefined {
  const coerceStrings = options?.coerce === true;
  const plain = emitCheck(schema, coerceStrings, false);
  if (plain === undefined || options?.typed !== true) return plain;
  const typed = emitCheck(schema, coerceStrings, true) as AcceptedInputSource;
  return { source: typed.source, values: typed.values, digest: plain.digest };
}

/**
 * The check of a schema from the {@link BuiltCheck} a build wrote for it,
 * bound to the schema's values, with no function built from source. A check
 * written for another schema (its digest differs) is not used: the schema is
 * compiled with {@link compileAcceptedInput}. {@link validateSchema} then
 * validates with the same check for this schema and coercion, so it builds
 * no function of its own for it. `undefined` for a schema
 * `compileAcceptedInput` does not cover.
 */
export function bindAcceptedInput(
  schema: SchemaDefinition,
  built: BuiltCheck | undefined,
  options?: ValidateOptions,
): AcceptedInput | undefined {
  const coerceStrings = options?.coerce === true;
  const known = coerceStrings ? coercingSchemas : plainSchemas;
  const emitted = emitCheck(schema, coerceStrings, false);
  if (emitted === undefined) {
    // validateSchema walks it too, with no compile to try.
    known.set(schema, 'walk');
    return undefined;
  }
  const accepted =
    built !== undefined && built.digest === emitted.digest
      ? built.create(emitted.values)
      : compileAcceptedInput(schema, options);
  if (accepted !== undefined) {
    Object.freeze(NO_ERRORS);
    known.set(schema, accepted);
  }
  return accepted;
}

/**
 * Why a check builds its checked value per request, named beside the line
 * that builds it: the rules of a generated route's request path allow no
 * literal per request without a named exception.
 */
const CHECKED_VALUE = 'the checked value the handler reads, built per request';

/** The source of a schema's check, plain or typed. */
function emitCheck(schema: SchemaDefinition, coerceStrings: boolean, typed: boolean): AcceptedInputSource | undefined {
  const source = new CheckSource(typed);
  const data = emitFields(source, schema, 'input', coerceStrings, new Set());
  if (data === undefined) return undefined;
  const constants = source.values.map((_, index) => `const k${index} = values[${index}];`);
  const lines = [
    typed ? '(values: readonly any[]) => {' : '(values) => {',
    ...constants,
    // Built once, with the check: an input that is not an object reads as this one.
    'const none = Object.freeze({});',
    typed
      ? 'return function acceptedInput(value: any): Record<string, unknown> | undefined {'
      : 'return function acceptedInput(value) {',
    'const input = typeof value === "object" && value !== null ? value : none;',
    ...source.lines,
    `return ${data};`,
    '};',
    '}',
  ];
  const text = lines.join('\n');
  // The digest reads the plain code: a typed source has the plain one's digest.
  const digest = typed ? '' : digestOf(text);
  return { source: text, values: source.values, digest };
}

/**
 * A digest of `text`: two 32-bit FNV-1a hashes from two offset bases, and its
 * length, in hexadecimal. A stale check passes only on a collision of all three.
 */
function digestOf(text: string): string {
  let first = 0x81_1c_9d_c5;
  let second = 0x05_0c_5d_1f;
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    first = Math.imul(first ^ code, 0x01_00_01_93);
    second = Math.imul(second ^ code, 0x01_00_01_93);
  }
  const hex = (value: number) => (value >>> 0).toString(16).padStart(8, '0');
  return `${hex(first)}${hex(second)}${text.length.toString(16)}`;
}

/**
 * Emits the check of an object's fields, as {@link compileFields} runs it, and
 * returns the variable that holds its data. `open` holds the schemas being
 * emitted, so a schema that holds itself stays with the walk.
 */
function emitFields(
  source: CheckSource,
  schema: SchemaDefinition,
  input: string,
  coerceStrings: boolean,
  open: Set<SchemaDefinition>,
): string | undefined {
  if (open.has(schema)) return undefined;
  open.add(schema);
  const data = source.name('o');
  source.lines.push(
    `${source.typed ? `const ${data}: Record<string, unknown> = {};` : `const ${data} = {};`} // exception: ${CHECKED_VALUE}`,
  );
  for (const [key, prop] of Object.entries(schema)) {
    const descriptor = getDescriptor(prop);
    const name = JSON.stringify(key);
    const raw = source.name('f');
    source.lines.push(`let ${raw} = ${input}[${name}];`);
    if (descriptor?.default !== undefined) {
      source.lines.push(`if (${raw} === undefined || ${raw} === null) ${raw} = ${source.value(descriptor.default)};`);
    }
    if (isRequiredField(descriptor)) {
      source.lines.push(`if (${raw} === undefined || ${raw} === null) return undefined;`);
    } else {
      source.lines.push(`if (${raw} !== undefined && ${raw} !== null) {`);
    }
    const checked = emitValue(source, prop, raw, coerceStrings, open);
    if (checked === undefined) return undefined;
    source.lines.push(`${data}[${name}] = ${checked};`);
    if (!isRequiredField(descriptor)) source.lines.push('}');
  }
  open.delete(schema);
  return data;
}

/**
 * Emits the check of one value held in `input`, in the order of the branches
 * {@link compileValue} takes (array, map, nested object, then scalar), and
 * returns the variable that holds the checked value.
 */
function emitValue(
  source: CheckSource,
  prop: SchemaPrimitive,
  input: string,
  coerceStrings: boolean,
  open: Set<SchemaDefinition>,
): string | undefined {
  const descriptor = getDescriptor(prop);
  if (descriptor?.array && descriptor.items) {
    const items = source.name('a');
    const index = source.name('i');
    const item = source.name('e');
    source.lines.push(
      `if (!Array.isArray(${input})) return undefined;`,
      `${source.typed ? `const ${items}: unknown[] = [];` : `const ${items} = [];`} // exception: ${CHECKED_VALUE}`,
      `for (let ${index} = 0; ${index} < ${input}.length; ${index}++) {`,
      `const ${item} = ${input}[${index}];`,
    );
    const checked = emitValue(source, descriptor.items as SchemaPrimitive, item, coerceStrings, open);
    if (checked === undefined) return undefined;
    source.lines.push(`${items}.push(${checked});`, '}');
    return items;
  }
  if (descriptor?.map && descriptor.mapValue) {
    const map = source.name('m');
    const keys = source.name('y');
    const index = source.name('j');
    const key = source.name('n');
    const entry = source.name('e');
    source.lines.push(
      `if (typeof ${input} !== "object" || ${input} === null || Array.isArray(${input})) return undefined;`,
      `${
        source.typed
          ? `const ${map}: Record<string, unknown> = Object.create(null);`
          : `const ${map} = Object.create(null);`
      } // exception: ${CHECKED_VALUE}`,
      `const ${keys} = Object.keys(${input}); // exception: the keys of a map the input carries, read once per map`,
      `for (let ${index} = 0; ${index} < ${keys}.length; ${index}++) {`,
      `const ${key} = ${keys}[${index}];`,
      `const ${entry} = ${input}[${key}];`,
    );
    const checked = emitValue(source, descriptor.mapValue as SchemaPrimitive, entry, coerceStrings, open);
    if (checked === undefined) return undefined;
    source.lines.push(`${map}[${key}] = ${checked};`, '}');
    return map;
  }
  const nested = descriptor?.schema ?? (isNestedSchema(prop) ? prop : undefined);
  if (nested) {
    source.lines.push(
      `if (typeof ${input} !== "object" || ${input} === null || Array.isArray(${input})) return undefined;`,
    );
    return emitFields(source, nested as SchemaDefinition, input, coerceStrings, open);
  }
  const expectedType = baseTypeName(prop);
  if (!COMPILED_BASE_TYPES.has(expectedType)) return undefined;
  return emitScalar(source, expectedType, descriptor?.constraints ?? [], input, coerceStrings);
}

/** The base type check of each generated scalar: the code that is true for a value `checkBaseType` rejects. */
const GENERATED_TYPE_REJECTS: Readonly<Record<string, (value: string) => string>> = {
  string: (value) => `typeof ${value} !== "string"`,
  number: (value) => `typeof ${value} !== "number" || ${value} !== ${value}`,
  boolean: (value) => `typeof ${value} !== "boolean"`,
};

/**
 * Emits the check of a scalar as {@link compileScalar} runs it: coercion when
 * asked, the base type, each constraint. On a string, the bound of a
 * `MinLength` or `MaxLength` constraint is tested in the code
 * ({@link emitLengthTest}); any other constraint is called.
 */
function emitScalar(
  source: CheckSource,
  expectedType: string,
  constraints: readonly SchemaConstraint[],
  input: string,
  coerceStrings: boolean,
): string {
  const rejects = GENERATED_TYPE_REJECTS[expectedType] as (value: string) => string;
  if (constraints.length === 0 && !coerceStrings) {
    source.lines.push(`if (${rejects(input)}) return undefined;`);
    return input;
  }
  const value = source.name('s');
  source.lines.push(`let ${value} = ${input};`);
  if (coerceStrings && expectedType === 'number') {
    const parsed = source.name('p');
    source.lines.push(
      `if (typeof ${value} === "string") { const ${parsed} = Number(${value}); if (${parsed} === ${parsed}) ${value} = ${parsed}; }`,
    );
  } else if (coerceStrings && expectedType === 'boolean') {
    source.lines.push(`if (${value} === "true") ${value} = true; else if (${value} === "false") ${value} = false;`);
  }
  source.lines.push(`if (${rejects(value)}) return undefined;`);
  for (const constraint of constraints) {
    const length = expectedType === 'string' ? lengthBoundOf(constraint) : undefined;
    source.lines.push(
      length === undefined
        ? `if (!${source.value(constraint)}.validate(${value})) return undefined;`
        : `if (!(${emitLengthTest(source, length, value)})) return undefined;`,
    );
  }
  return value;
}

/**
 * The test of a length bound on the string `value`, with the expression of the
 * `validate` of `MinLength` and `MaxLength`: a string has between `length / 2`
 * and `length` characters, so most strings are decided without counting. The
 * bound and `codePointLength` are read from constants. A shared `validate`
 * closure has one JIT profile for each length constraint of each schema and for
 * the walk; the test in the code has the profile of its own field.
 */
function emitLengthTest(source: CheckSource, length: LengthBound, value: string): string {
  const n = source.value(length.n);
  const count = source.value(codePointLength);
  return length.bound === 'min'
    ? `${value}.length >= 2 * ${n} || (${value}.length >= ${n} && ${count}(${value}) >= ${n})`
    : `${value}.length <= ${n} || (${value}.length <= 2 * ${n} && ${count}(${value}) <= ${n})`;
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
    Object.freeze(NO_ERRORS);
    known.set(schema, 'seen-once');
    return undefined;
  }
  const compiled = compileAcceptedInput(schema, { coerce: coerceStrings });
  known.set(schema, compiled ?? 'walk');
  return compiled;
}

/**
 * What a compiled check returns for a value `validateSchema` reports an error
 * for: an object of this module's own, which no input can be. An object
 * literal, not a `Symbol()` call, which a bundle that never validates would
 * keep.
 */
const REJECTED: object = {};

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
