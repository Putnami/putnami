import {
  type SchemaDefinition,
  type SchemaPrimitive,
  type ValidationError,
  Optional,
  baseTypeName,
  isSchemaDescriptor,
  validateSchema,
} from '@putnami/runtime';
import { type AcceptedInput, compileAcceptedInput } from '@putnami/utils';
import { RepositoryError, RepositoryErrorCode } from '../errors';
import { clientColumnKey, clientRow, clientRows, clientValue, fromCamel } from '../postgres/sql-query';
import { type ColumnOptions, isKeyDefinition, type KeyOptions, type TableDefinition, type TableField } from '../table';
import type { DatabaseValue } from '../type.type';
import { assertSafeIdentifier } from './identifier';

/** Check if a schema type has a DateIso constraint (handles Optional(DateIso) too) */
function isDateIsoType(type: SchemaPrimitive): boolean {
  if (!isSchemaDescriptor(type)) return false;
  return type.constraints?.some((c) => c.name === 'dateIso') === true;
}

/**
 * Check whether a schema type resolves to a JS number (`Number`, `Int`, and
 * their `Optional`/constrained wrappers). NUMERIC columns are read back as
 * lossless strings by the driver; columns declared as numbers are coerced to a
 * JS number here so existing numeric round-trips keep working, while columns
 * declared as `String` keep the exact decimal string.
 */
function isNumericType(type: SchemaPrimitive): boolean {
  return baseTypeName(type) === 'number';
}

/**
 * Helper class for entity transformations.
 * Reads metadata from a TableDefinition (no reflect-metadata).
 */
export class EntityHelper<T extends TableDefinition> {
  /** How each field of the schema is read from a row, in schema order; built on the first row. */
  private readers: readonly FieldReader[] | undefined;
  /** Where each field is read in a driver row of the last column list read: one list per table. */
  private driverShape: DriverShape | undefined;
  /** The shape of the rows of a compiled find that selects {@link inPlaceOutputs}, `null` when it selects `*`. */
  private selectedShape: DriverShape | null | undefined;
  /** The check of each field compiled on its own, `undefined` for a field none compiles; built on the first validation. */
  private fieldChecks: ReadonlyMap<string, AcceptedInput | undefined> | undefined;
  /** The check of the full schema, `null` when it holds a field none compiles; built on the first full validation. */
  private fullCheck: AcceptedInput | null | undefined;
  /** The sequences of own keys the entities validated held, each with its check: see acceptsFields. */
  private keySequences: KeySequence | undefined;
  private keySequenceCount = 0;

  constructor(private tableDef: T) {
    assertSafeIdentifier(tableDef.tableName, 'tableName');
    for (const [prop, field] of Object.entries(tableDef.schema)) {
      const columnName = (field as TableField).options.columnName ?? prop;
      assertSafeIdentifier(columnName, `column "${prop}"`);
    }
  }

  /** The database table name */
  get tableName(): string {
    return this.tableDef.tableName;
  }

  /** Named datasource (e.g., 'auth', 'analytics'). Undefined for default. */
  get db(): string | undefined {
    return this.tableDef.options.db;
  }

  /**
   * Get the database column name for a property.
   *
   * Throws for unknown properties: their names would otherwise be interpolated
   * verbatim into SQL identifiers (WHERE/INSERT clauses), allowing identifier
   * injection. Known column names are validated as safe identifiers at
   * construction.
   */
  columnName(propertyKey: string): string {
    const field = this.tableDef.schema[propertyKey] as TableField | undefined;
    if (!field) {
      throw new RepositoryError(
        `Unknown property "${propertyKey}" on table "${this.tableName}". Valid properties: ${Object.keys(this.tableDef.schema).join(', ')}`,
        RepositoryErrorCode.Unknown,
      );
    }
    return field.options.columnName ?? propertyKey;
  }

  /** All database column names */
  get columnNames(): string[] {
    return Object.keys(this.tableDef.schema).map((prop) => this.columnName(prop));
  }

  /** Extract primary key values from an entity */
  extractKeys(entity: Record<string, unknown>): Record<string, DatabaseValue> {
    const keys: Record<string, DatabaseValue> = {};

    for (const [prop, field] of Object.entries(this.tableDef.schema)) {
      if (isKeyDefinition(field)) {
        const columnName = (field.options as KeyOptions).columnName ?? prop;
        keys[columnName] = entity[prop] as DatabaseValue;
      }
    }

    return keys;
  }

  /** Get the set of property names that are primary keys */
  get keyProperties(): Set<string> {
    const keys = new Set<string>();
    for (const [prop, field] of Object.entries(this.tableDef.schema)) {
      if (isKeyDefinition(field)) {
        keys.add(prop);
      }
    }
    return keys;
  }

  /** Get the column options for a property (column or key) */
  getColumnOptions(propertyKey: string): ColumnOptions | undefined {
    const field = this.tableDef.schema[propertyKey] as TableField | undefined;
    return field?.options;
  }

  /** Build a SchemaDefinition from the table schema (maps property names to SchemaPrimitives) */
  get schemaDefinition(): SchemaDefinition {
    const def: SchemaDefinition = {};
    for (const [prop, field] of Object.entries(this.tableDef.schema)) {
      def[prop] = field.type;
    }
    return def;
  }

  /** Convert an entity value to a database value, applying toDatabase transform or auto-coercion */
  toDatabaseValue(propertyKey: string, value: unknown): unknown {
    const field = this.tableDef.schema[propertyKey] as TableField | undefined;
    if (!field) return value;
    if (field.options.toDatabase) return field.options.toDatabase(value);
    if (value instanceof Date && isDateIsoType(field.type)) return value.toISOString();
    return value;
  }

  /** Check if a property name exists in the table schema */
  hasProperty(name: string): boolean {
    return name in this.tableDef.schema;
  }

  /** Validate a partial entity against the table schema. Only validates provided fields. */
  validateEntity(entity: Record<string, unknown>): readonly ValidationError[] {
    if (this.acceptsFields(entity)) {
      return NO_ERRORS;
    }
    // Build a schema containing only the fields present in the entity
    const partialSchema: SchemaDefinition = {};
    const schemaDef = this.schemaDefinition;
    for (const key of Object.keys(entity)) {
      if (key in schemaDef) {
        partialSchema[key] = schemaDef[key];
      }
    }
    const { errors } = validateSchema(partialSchema, entity, { label: this.tableName });
    return errors;
  }

  /**
   * Validate an entity against the full table schema, including required field checks.
   * Auto-generated keys and columns with SQL defaults are treated as optional.
   * Use this for insert-style validation where all required fields must be present.
   */
  validateFullEntity(entity: Record<string, unknown>): readonly ValidationError[] {
    if (this.fullCheck === undefined) {
      this.fullCheck = compileAcceptedInput(this.fullSchemaDefinition()) ?? null;
    }
    if (this.fullCheck !== null && this.fullCheck(entity) !== undefined) {
      return NO_ERRORS;
    }
    const { errors } = validateSchema(this.fullSchemaDefinition(), entity, { label: this.tableName });
    return errors;
  }

  /** The schema {@link validateFullEntity} validates against. */
  private fullSchemaDefinition(): SchemaDefinition {
    const fullSchema: SchemaDefinition = {};
    for (const [prop, field] of Object.entries(this.tableDef.schema)) {
      let type: SchemaPrimitive = field.type;

      const hasAutoGenerate = isKeyDefinition(field) && field.options.autoGenerate === true;
      const hasSqlDefault = field.options.default !== undefined;
      const alreadyOptional = isSchemaDescriptor(type) && type.optional === true;

      if ((hasAutoGenerate || hasSqlDefault) && !alreadyOptional) {
        type = Optional(type);
      }

      fullSchema[prop] = type;
    }
    return fullSchema;
  }

  /**
   * Whether {@link validateEntity} reports no error for `entity`, read from a
   * check compiled once per sequence of the entity's own keys: the fields it
   * validates are the entity's own keys the schema holds, checked together in
   * one pass, as `validateEntity` checks them each on its own. False as soon
   * as one fails, for a field no check compiles, and for a key the schema
   * object only inherits (`constructor`, …), which `validateEntity` also
   * reads: `validateEntity` then validates and reports as it always did.
   */
  private acceptsFields(entity: Record<string, unknown>): boolean {
    let node = this.keySequences ?? this.keySequenceRoot();
    for (const key in entity) {
      if (!Object.hasOwn(entity, key)) continue;
      let next = node.next.get(key);
      if (next === undefined) {
        next = this.nextKeySequence(node, key);
        if (next === undefined) return this.acceptsEachField(entity);
      }
      node = next;
    }
    if (node.refused) return false;
    if (node.fields.length === 0) return true;
    if (node.check === undefined) {
      const partial: SchemaDefinition = {};
      for (const field of node.fields) partial[field] = (this.tableDef.schema[field] as TableField).type;
      node.check = compileAcceptedInput(partial) ?? null;
    }
    return node.check !== null && node.check(entity) !== undefined;
  }

  private keySequenceRoot(): KeySequence {
    this.keySequences = { next: new Map(), fields: [], refused: false, check: undefined };
    return this.keySequences;
  }

  /** The sequence `node` followed by `key`, kept while the table holds fewer than {@link MAX_KEY_SEQUENCES}. */
  private nextKeySequence(node: KeySequence, key: string): KeySequence | undefined {
    if (this.keySequenceCount >= MAX_KEY_SEQUENCES) return undefined;
    const checks = this.fieldChecks ?? this.buildFieldChecks();
    const inSchema = checks.has(key);
    const next: KeySequence = {
      next: new Map(),
      fields: inSchema ? [...node.fields, key] : node.fields,
      refused: node.refused || (inSchema ? checks.get(key) === undefined : key in Object.prototype),
      check: undefined,
    };
    node.next.set(key, next);
    this.keySequenceCount++;
    return next;
  }

  /** {@link acceptsFields} with each field checked on its own: the entity of a table past its kept sequences. */
  private acceptsEachField(entity: Record<string, unknown>): boolean {
    const checks = this.fieldChecks ?? this.buildFieldChecks();
    for (const key of Object.keys(entity)) {
      const check = checks.get(key);
      if (check !== undefined) {
        if (check(entity) === undefined) return false;
      } else if (checks.has(key) || key in Object.prototype) {
        return false;
      }
    }
    return true;
  }

  private buildFieldChecks(): ReadonlyMap<string, AcceptedInput | undefined> {
    const checks = new Map<string, AcceptedInput | undefined>();
    for (const [prop, field] of Object.entries(this.tableDef.schema)) {
      checks.set(prop, compileAcceptedInput({ [prop]: field.type }));
    }
    this.fieldChecks = checks;
    return checks;
  }

  /** Convert a database row to an entity object */
  toEntity<E = unknown>(row: Record<string, DatabaseValue>): E {
    const readers = this.readers ?? this.buildReaders();
    const entity: Record<string, unknown> = {};

    for (let i = 0; i < readers.length; i++) {
      const reader = readers[i] as FieldReader;

      // Try column name first, then property name (for camel transform)
      let value = row[reader.column];
      if (value === undefined && reader.column !== reader.prop) {
        value = row[reader.prop];
      }

      if (value !== undefined) {
        entity[reader.prop] = entityValue(reader, value);
      }
    }

    return entity as E;
  }

  /**
   * @internal The entities of a row query's driver result: for each row, what
   * {@link toEntity} makes of the row the client hands out (camelCase keys,
   * typed arrays as plain arrays), read from the driver's row in one copy.
   *
   * The column each field is read from is resolved once per column list, the
   * first row's, as the client names them: the last column whose camelCase
   * name is the field's column, else the last one whose camelCase name is its
   * property. Like the client, it relies on every row of a result having the
   * first row's columns; a row that lacks one it reads, or a result whose
   * first row is not a plain object, is converted as the client converts it.
   * With `count`, only the entities of the first `count` rows.
   */
  driverEntities<E = unknown>(result: unknown, count = Number.POSITIVE_INFINITY): E[] {
    if (!Array.isArray(result)) {
      return this.clientEntities(result, count);
    }
    const first: unknown = result[0];
    if (first === null || typeof first !== 'object' || Array.isArray(first)) {
      return this.clientEntities(result, count);
    }
    const shape = this.driverShapeOf(first as Record<string, unknown>);
    const entities = new Array<E>(Math.min(result.length, count));
    for (let i = 0; i < entities.length; i++) {
      const row: unknown = result[i];
      entities[i] = (this.readDriverRow(row, shape) ?? this.toEntity(clientRow(row, shape.columns) as never)) as E;
    }
    return entities;
  }

  /**
   * @internal The entities of the driver result of a compiled find (see
   * find-statement.ts), as {@link driverEntities} reads them: its rows hold
   * the columns {@link inPlaceOutputs} names, in order, as the statement
   * selects them, so no column list is read from its first row, and each row
   * is read in place by the reader of that shape. A row it does not read
   * (not a plain object, or a column with no value) is read as
   * {@link driverEntities} reads a row of its own columns. A find that
   * selects `*` reads its result with {@link driverEntities}. With `count`,
   * only the entities of the first `count` rows.
   */
  selectedEntities<E = unknown>(result: unknown, count = Number.POSITIVE_INFINITY): E[] {
    const shape = this.selectedShape === undefined ? this.selectShape() : this.selectedShape;
    if (shape === null || !Array.isArray(result)) return this.driverEntities<E>(result, count);
    const entities = new Array<E>(Math.min(result.length, count));
    for (let i = 0; i < entities.length; i++) {
      entities[i] = this.selectedRow(result[i], shape) as E;
    }
    return entities;
  }

  /**
   * @internal The entity of the first row of a compiled find's driver result,
   * as {@link selectedEntities} reads it, or `undefined` when it has none: a
   * find of one entity reads its row with no array of entities.
   */
  selectedEntity<E = unknown>(result: unknown): E | undefined {
    const shape = this.selectedShape === undefined ? this.selectShape() : this.selectedShape;
    if (shape === null || !Array.isArray(result)) return this.driverEntities<E>(result, 1)[0];
    return result.length === 0 ? undefined : (this.selectedRow(result[0], shape) as E);
  }

  /** One row of a compiled find's result: read in place by `shape`'s reader, else as a row of its own columns. */
  private selectedRow(row: unknown, shape: DriverShape): unknown {
    const read = this.readDriverRow(row, shape);
    if (read !== undefined) return read;
    if (row === null || typeof row !== 'object' || Array.isArray(row)) {
      return this.clientEntities([row], 1)[0];
    }
    const own = this.driverShapeOf(row as Record<string, unknown>);
    return this.readDriverRow(row, own) ?? this.toEntity(clientRow(row, own.columns) as never);
  }

  /** Builds {@link selectedShape}: the in-place shape of the columns a compiled find selects, or `null`. */
  private selectShape(): DriverShape | null {
    const outputs = this.inPlaceOutputs();
    const shape =
      outputs === undefined || outputs.length === 0
        ? undefined
        : driverShape([...outputs], this.readers ?? this.buildReaders());
    const read = shape?.inPlace ? compileInPlaceReader(shape.props, shape.asIs, shape.converted) : undefined;
    this.selectedShape = shape !== undefined && read !== undefined ? { ...shape, read } : null;
    return this.selectedShape;
  }

  /** The entities of a driver result read as the client's rows: the path of any result {@link driverEntities} does not read itself. */
  private clientEntities<E>(result: unknown, count: number): E[] {
    const rows = clientRows(result) as ArrayLike<Record<string, DatabaseValue>>;
    const entities = new Array<E>(Math.min(rows.length, count));
    for (let i = 0; i < entities.length; i++) {
      entities[i] = this.toEntity<E>(rows[i] as Record<string, DatabaseValue>);
    }
    return entities;
  }

  /**
   * The {@link DriverShape} of the columns of `row`, its own keys in order,
   * kept while the column list read stays the same. The kept list is checked
   * against the row's keys as they are walked: the common read copies none.
   */
  private driverShapeOf(row: Record<string, unknown>): DriverShape {
    const kept = this.driverShape;
    if (kept !== undefined && hasColumns(row, kept.columns)) {
      return kept;
    }
    const columns = Object.keys(row);
    if (kept !== undefined && sameColumns(kept.columns, columns)) {
      return kept;
    }
    const shape = driverShape(columns, this.readers ?? this.buildReaders());
    this.driverShape = shape;
    return shape;
  }

  /**
   * One driver row as {@link toEntity} reads the client's copy of it, or
   * undefined when the row is not a plain object or lacks a column it reads.
   * A field's `fromDatabase` runs once every column was found, so a row read
   * the client's way instead never runs it twice.
   */
  private readDriverRow(row: unknown, shape: DriverShape): unknown {
    if (row === null || typeof row !== 'object' || Array.isArray(row)) return undefined;
    if (shape.inPlace && Object.getPrototypeOf(row) === Object.prototype) {
      const read =
        shape.read !== undefined
          ? shape.read(row as Record<string, unknown>)
          : readInPlace(row as Record<string, unknown>, shape);
      if (read !== undefined) return read;
    }
    const entity: Record<string, unknown> = {};
    const sources = shape.sources;
    let transforms = false;
    for (let i = 0; i < sources.length; i++) {
      const source = sources[i] as DriverSource;
      const value = driverValue(row as Record<string, unknown>, source);
      if (value === MISSING) return undefined;
      if (value === undefined) continue;
      if (source.reader.options.fromDatabase) {
        transforms = true;
        entity[source.reader.prop] = value;
      } else {
        entity[source.reader.prop] = entityValue(source.reader, value as DatabaseValue);
      }
    }
    if (transforms) transformFields(entity, sources);
    return entity;
  }

  /**
   * @internal The name each field's column can be selected under, in schema
   * order, so that a row of them is read in place as its entity, with the
   * value each field reads from a row of every column of the table; or
   * undefined when no such names exist (a field read from another field's
   * column, a name the client does not keep as it is, a name past 63 bytes).
   * A compiled find then selects `*`.
   */
  inPlaceOutputs(): readonly string[] | undefined {
    const readers = this.readers ?? this.buildReaders();
    const columns = readers.map((reader) => fromCamel(reader.column));
    const outputs = readers.map((reader) => reader.prop);
    const whole = driverShape(columns, readers);
    const aliased = driverShape(outputs, readers);
    if (!aliased.inPlace) return undefined;
    for (let i = 0; i < readers.length; i++) {
      const name = outputs[i] as string;
      if (name === '' || Buffer.byteLength(name) > MAX_IDENTIFIER_BYTES) return undefined;
      if (Buffer.byteLength(columns[i] as string) > MAX_IDENTIFIER_BYTES) return undefined;
      // A row of every column gives the field its own column's value.
      const source = whole.sources[i] as DriverSource;
      const read = source.column ?? source.property;
      if (read !== columns[i]) return undefined;
    }
    return outputs;
  }

  private buildReaders(): readonly FieldReader[] {
    const readers: FieldReader[] = [];
    for (const [prop, field] of Object.entries(this.tableDef.schema)) {
      readers.push({
        prop,
        column: field.options.columnName ?? prop,
        options: field.options,
        dateIso: isDateIsoType(field.type),
        numeric: isNumericType(field.type),
      });
    }
    this.readers = readers;
    return readers;
  }
}

/**
 * A column value as the entity holds it: the field's fromDatabase transform
 * if it has one, else a Date as an ISO string for a DateIso column, else a
 * NUMERIC string as a number for a column declared as a number.
 */
function entityValue(reader: FieldReader, value: DatabaseValue): unknown {
  if (reader.options.fromDatabase) {
    return reader.options.fromDatabase(value);
  }
  if (reader.dateIso && value instanceof Date) {
    return value.toISOString();
  }
  if (reader.numeric && typeof value === 'string') {
    // NUMERIC arrives as a lossless string; a column declared as a number
    // opts into JS-number semantics, so coerce it back here.
    return Number(value);
  }
  return value;
}

/** How {@link EntityHelper.toEntity} reads one field of a row. */
interface FieldReader {
  readonly prop: string;
  readonly column: string;
  /** The field's options, read on each row as the field's own: `fromDatabase` is called on them. */
  readonly options: ColumnOptions;
  readonly dateIso: boolean;
  readonly numeric: boolean;
}

/** Where {@link EntityHelper.driverEntities} reads one field in a driver row. */
interface DriverSource {
  readonly reader: FieldReader;
  /** The driver column the client names as the field's column, if any. */
  readonly column: string | undefined;
  /** The driver column the client names as the field's property, read when the first gives nothing. */
  readonly property: string | undefined;
}

/** The fields of an entity as read from the rows of one column list. */
interface DriverShape {
  /** The column list, as the driver names the columns of a row. */
  readonly columns: readonly string[];
  readonly sources: readonly DriverSource[];
  /**
   * Whether a row of these columns holds the entity's keys, in its order:
   * each column is the property of the field read at its place, and nothing
   * else. Such a row becomes its entity in place, with no copy.
   */
  readonly inPlace: boolean;
  /** The property of each field, in order: the columns a row read in place must all hold. */
  readonly props: readonly string[];
  /**
   * The properties of the fields a row read in place holds as the driver gave
   * them, but for the client's conversion of an object (see `clientValue`):
   * no `fromDatabase`, not a DateIso, not a number.
   */
  readonly asIs: readonly string[];
  /** The sources of every other field, read as {@link EntityHelper.readDriverRow} reads them. */
  readonly converted: readonly DriverSource[];
  /**
   * {@link readInPlace} of this shape, compiled: set on the shape of a
   * compiled find's rows, which a table keeps for good, where the runtime
   * builds functions from source. A shape of a column list read from a row
   * changes with the statement, and is read by the loop.
   */
  readonly read: InPlaceReader | undefined;
}

/** Reads one plain row in place, or answers undefined with the row untouched: see {@link readInPlace}. */
type InPlaceReader = (row: Record<string, unknown>) => unknown;

/** Whether a row read in place holds the value of `reader`'s field as the driver gave it, but for an object's conversion. */
function readAsIs(reader: FieldReader): boolean {
  return !reader.options.fromDatabase && !reader.dateIso && !reader.numeric;
}

/** The one driver column a source reads, or undefined when it reads two. */
function soleColumn(source: DriverSource): string | undefined {
  if (source.column !== undefined) return source.property === undefined ? source.column : undefined;
  return source.property;
}

/**
 * `row`, a plain driver row whose columns are its entity's properties in
 * order (a shape {@link DriverShape.inPlace}), made its entity in place: each
 * value as {@link EntityHelper.readDriverRow} reads it into a copy. Undefined,
 * the row untouched, when a column has no value: the copy then leaves its
 * field out.
 */
function readInPlace(row: Record<string, unknown>, shape: DriverShape): unknown {
  const props = shape.props;
  for (let i = 0; i < props.length; i++) {
    if (row[props[i] as string] === undefined) return undefined;
  }
  // A primitive or null is what the client hands out: only an object can be converted.
  const asIs = shape.asIs;
  for (let i = 0; i < asIs.length; i++) {
    const prop = asIs[i] as string;
    const value = row[prop];
    if (typeof value === 'object' && value !== null) {
      const plain = clientValue(value);
      if (plain !== value) row[prop] = plain;
    }
  }
  return shape.converted.length === 0 ? row : convertInPlace(row, shape.converted);
}

/** The fields of `converted` of a row read in place, read as {@link EntityHelper.readDriverRow} reads them: `row`. */
function convertInPlace(row: Record<string, unknown>, converted: readonly DriverSource[]): unknown {
  let transforms = false;
  for (let i = 0; i < converted.length; i++) {
    const reader = (converted[i] as DriverSource).reader;
    const value = row[reader.prop];
    const plain = clientValue(value);
    if (reader.options.fromDatabase) {
      transforms = true;
      if (plain !== value) row[reader.prop] = plain;
    } else {
      const read = entityValue(reader, plain as DatabaseValue);
      if (read !== value) row[reader.prop] = read;
    }
  }
  if (transforms) transformFields(row, converted);
  return row;
}

/**
 * {@link readInPlace} of one shape as one function: each column read once,
 * under its own name, where the loop reads each under a name it holds in a
 * variable. It reads what readInPlace reads, in the same order, and answers
 * the same. Undefined when the runtime builds no function from source: the
 * shape is then read by readInPlace.
 */
function compileInPlaceReader(
  props: readonly string[],
  asIs: readonly string[],
  converted: readonly DriverSource[],
): InPlaceReader | undefined {
  if (props.length === 0) return undefined;
  const at = (prop: string): string => `row[${JSON.stringify(prop)}]`;
  const lines: string[] = [];
  for (let i = 0; i < props.length; i++) lines.push(`const v${i} = ${at(props[i] as string)};`);
  lines.push(`if (${props.map((_, i) => `v${i} === undefined`).join(' || ')}) return undefined;`);
  for (const prop of asIs) {
    const i = props.indexOf(prop);
    lines.push(
      `if (typeof v${i} === 'object' && v${i} !== null) { const c = plain(v${i}); if (c !== v${i}) ${at(prop)} = c; }`,
    );
  }
  lines.push(converted.length === 0 ? 'return row;' : 'return convert(row);');
  const convert = (row: Record<string, unknown>): unknown => convertInPlace(row, converted);
  try {
    const factory = new Function('plain', 'convert', `return function readRow(row) {\n${lines.join('\n')}\n};`);
    return factory(clientValue, convert) as InPlaceReader;
  } catch {
    // A runtime that refuses code from source reads the shape with the loop.
    return undefined;
  }
}

/** The longest identifier PostgreSQL keeps whole, in bytes: a longer name comes back truncated. */
const MAX_IDENTIFIER_BYTES = 63;

/** What {@link driverValue} answers for a row that lacks a column it reads. */
const MISSING: unique symbol = Symbol('missing column');

/** The errors of every valid entity: one frozen empty array, as `validateSchema` gives a valid input. */
const NO_ERRORS: readonly ValidationError[] = Object.freeze([]);

/**
 * The value of one field in a driver row, as the client hands it out: the
 * field's column, else its property when the column gives nothing;
 * {@link MISSING} when the row lacks the column it reads.
 */
function driverValue(record: Record<string, unknown>, source: DriverSource): unknown {
  let value: unknown;
  if (source.column !== undefined) {
    value = record[source.column];
    if (value === undefined && !Object.hasOwn(record, source.column)) return MISSING;
    value = clientValue(value);
  }
  if (value === undefined && source.property !== undefined) {
    value = record[source.property];
    if (value === undefined && !Object.hasOwn(record, source.property)) return MISSING;
    value = clientValue(value);
  }
  return value;
}

/** Runs the `fromDatabase` of each field `entity` holds, on the value read for it. */
function transformFields(entity: Record<string, unknown>, sources: readonly DriverSource[]): void {
  for (let i = 0; i < sources.length; i++) {
    const reader = (sources[i] as DriverSource).reader;
    const value = entity[reader.prop];
    if (reader.options.fromDatabase && value !== undefined) {
      entity[reader.prop] = entityValue(reader, value as DatabaseValue);
    }
  }
}

/** The {@link DriverShape} of `columns` for the fields `readers` read. */
function driverShape(columns: string[], readers: readonly FieldReader[]): DriverShape {
  const keys = columns.map(clientColumnKey);
  const lastColumn = (key: string): string | undefined => {
    for (let j = keys.length - 1; j >= 0; j--) {
      if (keys[j] === key) return columns[j];
    }
    return undefined;
  };
  const sources = readers.map(
    (reader): DriverSource => ({
      reader,
      column: lastColumn(reader.column),
      property: reader.column === reader.prop ? undefined : lastColumn(reader.prop),
    }),
  );
  let inPlace = sources.length === columns.length;
  for (let i = 0; inPlace && i < sources.length; i++) {
    const source = sources[i] as DriverSource;
    inPlace = source.reader.prop === columns[i] && soleColumn(source) === columns[i];
  }
  const props = sources.map((source) => source.reader.prop);
  const asIs = sources.filter((source) => readAsIs(source.reader)).map((source) => source.reader.prop);
  const converted = sources.filter((source) => !readAsIs(source.reader));
  return { columns, sources, inPlace, props, asIs, converted, read: undefined };
}

/**
 * Whether the keys a `for...in` walk of `row` gives are exactly `columns`, in
 * order. For a driver row, a plain object with no enumerable inherited key,
 * that walk is the row's own keys, as `Object.keys` lists them. The walk does
 * not tell an own key from an inherited one, so a row that inherits a column
 * would pass too; any walk that is not `columns` answers false, and the caller
 * lists the keys.
 */
function hasColumns(row: Record<string, unknown>, columns: readonly string[]): boolean {
  let j = 0;
  for (const key in row) {
    if (j >= columns.length || columns[j] !== key) return false;
    j++;
  }
  return j === columns.length;
}

function sameColumns(kept: readonly string[], columns: readonly string[]): boolean {
  if (kept.length !== columns.length) return false;
  for (let j = 0; j < columns.length; j++) {
    if (kept[j] !== columns[j]) return false;
  }
  return true;
}

/** The sequences of own keys one table keeps the check of; past it, each field is checked on its own. */
const MAX_KEY_SEQUENCES = 256;

/** A sequence of an entity's own keys: the schema fields it names, in order, and their check. */
interface KeySequence {
  readonly next: Map<string, KeySequence>;
  readonly fields: readonly string[];
  /** Whether a key of it has no check: a field none compiles, or a key the schema only inherits. */
  readonly refused: boolean;
  /** The check of its fields together, `null` when none compiles; built at its first validation. */
  check: AcceptedInput | null | undefined;
}

/** The helper of each table definition: a repository built per request reuses it. */
const helpers = new WeakMap<TableDefinition, EntityHelper<TableDefinition>>();

/** The entity helper of a table definition, built and validated once per definition. */
export const entityHelper = <T extends TableDefinition>(tableDef: T): EntityHelper<T> => {
  let helper = helpers.get(tableDef) as EntityHelper<T> | undefined;
  if (helper === undefined) {
    helper = new EntityHelper(tableDef);
    helpers.set(tableDef, helper as unknown as EntityHelper<TableDefinition>);
  }
  return helper;
};
