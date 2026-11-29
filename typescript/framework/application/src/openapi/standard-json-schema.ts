import { hasStandardJsonSchema, type StandardJSONSchemaV1, type StandardSchemaV1 } from '@putnami/utils';
import type { OpenApiSchema } from './openapi';

/**
 * The JSON Schema of a Standard Schema validator, in the closed subset an
 * OpenAPI 3.0 document and the first-party client contract carry (ADR 0010).
 *
 * The validator converts itself through the Standard JSON Schema interface:
 * `input` for a request slot, `output` for a response, with the `openapi-3.0`
 * target, and `draft-07` when the library refuses that one. The result is
 * then normalized: `const` becomes a one-value `enum`, a `null` type or
 * branch becomes `nullable` (on the union node, where a generated client
 * reads it), an `anyOf` whose branches are provably disjoint becomes
 * `oneOf`, a draft-07 numeric
 * `exclusiveMinimum` becomes a bound and a flag, a local `$ref` is inlined,
 * an empty schema becomes the opaque JSON value (`x-putnami-json`), and an
 * integer carries its declared width as the native `Int` does (ADR 0004 of
 * the client contract). Annotations a client does not read are dropped.
 *
 * In a first-party document (`strict`), a keyword the contract cannot carry,
 * or a union whose branches may overlap, fails with the keyword named.
 * Elsewhere the keywords OpenAPI 3.0 defines are kept, `anyOf` included, and
 * the others are dropped. A validator that does not implement the interface,
 * or whose conversion fails, fails in both.
 */
export function standardJsonSchema(
  validator: StandardSchemaV1,
  io: 'input' | 'output',
  where: string,
  strict: boolean,
): OpenApiSchema {
  if (!hasStandardJsonSchema(validator)) {
    const vendor = validator['~standard'].vendor;
    throw new Error(
      `${where}: the ${vendor} validator does not implement the Standard JSON Schema interface (~standard.jsonSchema), so its schema cannot be published; use a version of ${vendor} that does, or wrap it (Valibot: toStandardJsonSchema from @valibot/to-json-schema)`,
    );
  }
  const root = convert(validator, io, where);
  return new Normalizer(root, where, strict).schema(root, '');
}

function convert(validator: StandardJSONSchemaV1, io: 'input' | 'output', where: string): Record<string, unknown> {
  const converter = validator['~standard'].jsonSchema[io];
  try {
    return converter({ target: 'openapi-3.0' });
  } catch {
    try {
      return converter({ target: 'draft-07' });
    } catch (error) {
      const reason = error instanceof Error ? error.message : String(error);
      throw new Error(`${where}: the validator's ${io} cannot be converted to JSON Schema: ${reason}`);
    }
  }
}

type JsonObject = Record<string, unknown>;

/** Integer widths a contract declares (client contract ADR 0004). */
const INTEGER_WIDTHS = new Set(['int32', 'int64', 'uint32', 'uint64']);
/** String and number formats the client contract reads; another format is a hint the contract drops. */
const FORMATS = new Set(['float', 'double', 'byte', 'date', 'date-time', 'uuid', 'email', 'uri']);
/** Keywords copied as they are, once their value is checked by the client reader. */
const SCALAR_KEYWORDS = [
  'title',
  'description',
  'minLength',
  'maxLength',
  'pattern',
  'minItems',
  'maxItems',
  'uniqueItems',
  'readOnly',
  'writeOnly',
] as const;
/** Annotations a client never reads: dropped wherever they appear. */
const IGNORED_KEYWORDS = new Set([
  '$schema',
  '$id',
  '$comment',
  '$defs',
  'definitions',
  'examples',
  'example',
  'deprecated',
  'contentEncoding',
  'contentMediaType',
]);
/** Keywords this normalizer reads itself. */
const HANDLED_KEYWORDS = new Set([
  'type',
  'format',
  'nullable',
  '$ref',
  'properties',
  'required',
  'items',
  'additionalProperties',
  'propertyNames',
  'enum',
  'const',
  'oneOf',
  'anyOf',
  'allOf',
  'default',
  'minimum',
  'maximum',
  'exclusiveMinimum',
  'exclusiveMaximum',
  ...SCALAR_KEYWORDS,
]);
const SCALAR_TYPES = new Set(['string', 'number', 'integer', 'boolean', 'object', 'array']);
/**
 * Keywords OpenAPI 3.0 defines that the first-party contract cannot carry: a
 * document without a client contract keeps them, a subschema normalized.
 */
const OPENAPI_ONLY_KEYWORDS = new Set(['multipleOf', 'not', 'minProperties', 'maxProperties']);

class Normalizer {
  private readonly resolving = new Set<string>();

  constructor(
    private readonly root: JsonObject,
    private readonly where: string,
    private readonly strict: boolean,
  ) {}

  schema(input: unknown, path: string): OpenApiSchema {
    if (input === true) return this.opaque({});
    if (input === false || typeof input !== 'object' || input === null || Array.isArray(input)) {
      throw this.error(path, 'is not a JSON Schema object');
    }
    const node = input as JsonObject;
    if (typeof node['$ref'] === 'string') return this.reference(node, path);
    const out: Record<string, unknown> = {};
    let nullable = node['nullable'] === true;

    for (const key of Object.keys(node)) {
      if (HANDLED_KEYWORDS.has(key) || IGNORED_KEYWORDS.has(key)) continue;
      this.unsupported(path, key);
      if (OPENAPI_ONLY_KEYWORDS.has(key)) {
        out[key] = key === 'not' ? this.schema(node[key], `${path}.not`) : node[key];
      }
    }
    for (const key of SCALAR_KEYWORDS) if (node[key] !== undefined) out[key] = node[key];

    // A type list carries `null` as one more type; anything else in it is a union.
    let type = node['type'];
    if (Array.isArray(type)) {
      const types = type.filter((entry) => entry !== 'null');
      nullable ||= types.length < type.length;
      if (types.length === 1) type = types[0];
      else if (types.length === 0) type = undefined;
      else
        return this.withNullable(
          this.union(
            types.map((entry) => ({ ...node, type: entry })),
            path,
            false,
          ),
          nullable,
        );
    }
    if (type === 'null') {
      nullable = true;
      type = undefined;
    }
    if (type !== undefined) {
      if (typeof type !== 'string' || !SCALAR_TYPES.has(type))
        throw this.error(path, `has type ${JSON.stringify(type)}`);
      out['type'] = type;
    }

    const values =
      node['const'] !== undefined ? [node['const']] : Array.isArray(node['enum']) ? node['enum'] : undefined;
    if (values) {
      const present = values.filter((value) => value !== null);
      nullable ||= present.length < values.length;
      out['enum'] = present;
      if (out['type'] === undefined) out['type'] = enumType(present);
    }

    const exclusive = Array.isArray(node['oneOf']);
    const branches = (exclusive ? node['oneOf'] : node['anyOf']) as unknown[] | undefined;
    if (Array.isArray(branches)) {
      const kept = branches.filter((branch) => !isNullSchema(branch));
      nullable ||= kept.length < branches.length;
      const union = this.union(kept, path, exclusive);
      return this.withNullable(Object.keys(out).length === 0 ? union : { ...out, ...union }, nullable);
    }
    if (Array.isArray(node['allOf'])) {
      if (node['allOf'].length === 1 && Object.keys(out).length === 0) {
        return this.withNullable(this.schema(node['allOf'][0], `${path}.allOf.0`), nullable);
      }
      this.unsupported(path, 'allOf');
      out['allOf'] = node['allOf'].map((member, index) => this.schema(member, `${path}.allOf.${index}`));
    }

    this.format(node, out, path);
    this.bounds(node, out, path);
    this.object(node, out, path);
    if (node['items'] !== undefined) {
      if (Array.isArray(node['items'])) this.unsupported(path, 'items (a tuple)');
      else out['items'] = this.schema(node['items'], `${path}.items`);
    }
    if (out['type'] === 'array' && out['items'] === undefined) out['items'] = this.opaque({});
    if (node['default'] !== undefined) out['default'] = node['default'];

    if (out['type'] === undefined && out['enum'] !== undefined && this.strict) {
      throw this.error(path, 'is an enum of values of several types, which a contract cannot carry');
    }
    if (out['type'] === undefined && out['enum'] === undefined) return this.withNullable(this.opaque(out), false);
    return this.withNullable(out as OpenApiSchema, nullable);
  }

  private reference(node: JsonObject, path: string): OpenApiSchema {
    const ref = node['$ref'] as string;
    if (this.resolving.has(ref)) {
      throw this.error(path, `is recursive (${ref}); a recursive schema cannot be published in a contract`);
    }
    const target = this.resolve(ref, path);
    this.resolving.add(ref);
    try {
      const { $ref: _ref, ...siblings } = node;
      const resolved = this.schema({ ...target, ...siblings }, path);
      return resolved;
    } finally {
      this.resolving.delete(ref);
    }
  }

  private resolve(ref: string, path: string): JsonObject {
    if (ref === '#') return this.root;
    const match = /^#\/(\$defs|definitions|components\/schemas)\/([^/]+)$/.exec(ref);
    const container = match ? (match[1] === 'components/schemas' ? undefined : this.root[match[1]]) : undefined;
    const target =
      match && typeof container === 'object' && container !== null
        ? (container as JsonObject)[decodeURIComponent(match[2]).replace(/~1/g, '/').replace(/~0/g, '~')]
        : undefined;
    if (typeof target !== 'object' || target === null)
      throw this.error(path, `references ${ref}, which it does not define`);
    return target as JsonObject;
  }

  /**
   * A union. The library's `oneOf` states its branches exclusive and stays
   * `oneOf`. An `anyOf` lets a value match several branches, while a
   * generated client decodes a value by its one matching branch: a
   * first-party document publishes it as `oneOf` only when its branches are
   * provably disjoint, and refuses it otherwise; another document keeps it.
   */
  private union(branches: unknown[], path: string, exclusive = true): OpenApiSchema {
    const keyword = exclusive ? 'oneOf' : 'anyOf';
    const normalized = branches.map((branch, index) => this.schema(branch, `${path}.${keyword}.${index}`));
    // A client reads null on the union node and decodes any other value to
    // exactly one branch (and OpenAPI's oneOf refuses a null two branches
    // admit): in every document, nested unions are flattened and a branch's
    // null is hoisted to the node.
    let nullable = false;
    const schemas: OpenApiSchema[] = [];
    const add = (schema: OpenApiSchema) => {
      const { nullable: branchNullable, ...rest } = schema;
      nullable ||= branchNullable === true;
      const keys = Object.keys(rest);
      if (rest.oneOf && keys.length === 1) for (const nested of rest.oneOf) add(nested);
      else schemas.push(rest);
    };
    for (const schema of normalized) add(schema);
    const flag = nullable ? { nullable: true } : {};
    if (schemas.length === 1) return { ...schemas[0], ...flag };
    if (schemas.length === 0) return this.opaque({});
    if (exclusive || disjoint(schemas)) return { oneOf: schemas, ...flag };
    if (!this.strict) return { anyOf: schemas, ...flag };
    throw this.error(
      path,
      'is a union whose branches may overlap (anyOf), which a generated client cannot decode to one branch; make the branches disjoint, such as a discriminated union',
    );
  }

  private format(node: JsonObject, out: Record<string, unknown>, path: string): void {
    const format = node['format'];
    if (out['type'] === 'integer') {
      out['format'] = typeof format === 'string' && INTEGER_WIDTHS.has(format) ? format : inferredWidth(node);
      // A bound outside the safe-integer range was rounded by the library, and
      // the width already states the natural range.
      for (const bound of ['minimum', 'maximum'] as const) {
        const value = node[bound];
        if (typeof value === 'number' && !Number.isSafeInteger(value)) {
          if (this.strict) throw this.error(path, `has ${bound} ${value}, which is not an exact integer`);
        }
      }
      return;
    }
    if (typeof format === 'string' && FORMATS.has(format)) out['format'] = format;
  }

  private bounds(node: JsonObject, out: Record<string, unknown>, _path: string): void {
    for (const [bound, exclusive] of [
      ['minimum', 'exclusiveMinimum'],
      ['maximum', 'exclusiveMaximum'],
    ] as const) {
      const value = node[bound];
      const flag = node[exclusive];
      if (typeof flag === 'number') {
        // Draft 07 spells an exclusive bound as its value.
        out[bound] = flag;
        out[exclusive] = true;
      } else {
        if (typeof value === 'number' && (out['type'] !== 'integer' || Number.isSafeInteger(value))) out[bound] = value;
        if (flag === true) out[exclusive] = true;
      }
    }
  }

  private object(node: JsonObject, out: Record<string, unknown>, path: string): void {
    if (node['properties'] !== undefined) {
      const properties: Record<string, OpenApiSchema> = {};
      for (const [name, child] of Object.entries(node['properties'] as JsonObject)) {
        properties[name] = this.schema(child, `${path}.${name}`);
      }
      out['properties'] = properties;
      out['type'] ??= 'object';
    }
    if (Array.isArray(node['required']) && node['required'].length > 0) out['required'] = [...node['required']];
    if (node['propertyNames'] !== undefined) {
      const names = node['propertyNames'] as JsonObject;
      if (!(Object.keys(names).length === 1 && names['type'] === 'string')) this.unsupported(path, 'propertyNames');
    }
    const extra = node['additionalProperties'];
    if (extra === undefined) return;
    if (typeof extra === 'boolean') {
      out['additionalProperties'] = extra;
    } else if (out['properties'] !== undefined && this.strict) {
      throw this.error(
        path,
        'declares named properties and a typed additionalProperties, which a contract cannot carry',
      );
    } else {
      out['additionalProperties'] = this.schema(extra, `${path}.additionalProperties`);
    }
    out['type'] ??= 'object';
  }

  /**
   * A schema with no type: in a first-party document, the opaque JSON value
   * with only its annotations kept; elsewhere, the schema as it stands.
   */
  private opaque(annotations: Record<string, unknown>): OpenApiSchema {
    if (!this.strict) return { ...annotations } as OpenApiSchema;
    const out: Record<string, unknown> = { 'x-putnami-json': 'any' };
    if (annotations['title'] !== undefined) out['title'] = annotations['title'];
    if (annotations['description'] !== undefined) out['description'] = annotations['description'];
    return out as OpenApiSchema;
  }

  private withNullable(schema: OpenApiSchema, nullable: boolean): OpenApiSchema {
    if (!nullable || (schema as Record<string, unknown>)['x-putnami-json'] !== undefined) return schema;
    // On a union, the flag sits on the node, where a generated client reads null.
    return { ...schema, nullable: true };
  }

  private unsupported(path: string, keyword: string): void {
    if (this.strict) throw this.error(path, `uses ${keyword}, which a first-party contract cannot carry`);
  }

  private error(path: string, message: string): Error {
    return new Error(`${this.where}${path ? ` at ${path.slice(1)}` : ''}: the schema ${message}`);
  }
}

/**
 * The width of an integer whose library states no format: int32 when both
 * bounds fit it, as Zod's `int32()` declares them, int64 otherwise, the
 * native default.
 */
function inferredWidth(node: JsonObject): string {
  const { minimum, maximum } = node;
  const fits = (value: unknown) => typeof value === 'number' && value >= -2_147_483_648 && value <= 2_147_483_647;
  return fits(minimum) && fits(maximum) ? 'int32' : 'int64';
}

/**
 * Whether no non-null value matches two of the branches. The branches are
 * grouped by JSON type (number and integer are one); a group of one branch
 * overlaps no other, a group of several is disjoint when they are all enums
 * whose values no other lists, or objects whose required discriminator
 * property lists values no other lists. A branch with no type may match
 * anything, and is never disjoint.
 */
function disjoint(schemas: OpenApiSchema[]): boolean {
  const groups = new Map<string, OpenApiSchema[]>();
  for (const schema of schemas) {
    if (schema.type === undefined) return false;
    const kind = schema.type === 'integer' ? 'number' : schema.type;
    groups.set(kind, [...(groups.get(kind) ?? []), schema]);
  }
  for (const [kind, group] of groups) {
    if (group.length === 1) continue;
    if (group.every((schema) => schema.enum !== undefined)) {
      if (!valuesDisjoint(group.map((schema) => schema.enum as unknown[]))) return false;
    } else if (kind !== 'object' || !discriminated(group)) {
      return false;
    }
  }
  return true;
}

/**
 * Whether objects are told apart by a required, non-nullable property each
 * lists distinct values for: a property that admits null in two branches
 * tells neither apart from the other.
 */
function discriminated(schemas: OpenApiSchema[]): boolean {
  if (!schemas.every((schema) => schema.properties)) return false;
  return Object.keys(schemas[0].properties ?? {}).some((name) =>
    schemas.every(
      (schema) =>
        schema.required?.includes(name) &&
        schema.properties?.[name]?.enum !== undefined &&
        schema.properties?.[name]?.nullable !== true,
    )
      ? valuesDisjoint(schemas.map((schema) => schema.properties?.[name]?.enum as unknown[]))
      : false,
  );
}

function valuesDisjoint(lists: unknown[][]): boolean {
  const seen = new Set<string>();
  for (const list of lists) {
    const own = new Set(list.map((value) => JSON.stringify(value)));
    for (const value of own) {
      if (seen.has(value)) return false;
    }
    for (const value of own) seen.add(value);
  }
  return true;
}

function isNullSchema(value: unknown): boolean {
  if (typeof value !== 'object' || value === null) return false;
  const node = value as JsonObject;
  if (node['type'] === 'null') return Object.keys(node).every((key) => key === 'type' || IGNORED_KEYWORDS.has(key));
  return Array.isArray(node['enum']) && node['enum'].length === 1 && node['enum'][0] === null;
}

function enumType(values: unknown[]): string | undefined {
  const types = new Set(values.map((value) => (typeof value === 'number' ? 'number' : typeof value)));
  if (types.size !== 1) return undefined;
  const [type] = types;
  return type === 'string' || type === 'number' || type === 'boolean' ? type : undefined;
}
