import type { SchemaPrimitive } from '@putnami/runtime';
import { EntityHelper, entityHelper } from '../metadata/entity.helper';
import { assertSafeIdentifier, quoteIdentifier } from '../metadata/identifier';
import { Column, isKeyDefinition, type TableDefinition } from '../table';
import type { DatabaseValue } from '../type.type';
import { clientColumnKey } from './sql-query';

/**
 * Typed selections of a raw query (requirement typed-selections of
 * specs/typed-sql-selections.json): `sql.columns`, `sql.nested` and
 * `sql.alias` write a column list, and a row query whose template holds them
 * reads those columns as their table reads its entities. The SQL stays the
 * caller's: a selection names the columns of an alias the query joins; it
 * knows no relation and loads nothing.
 *
 * Each selected column is written under the name it is read back by: the
 * property for `columns`, `name.property` for `nested`, the name for `alias`.
 * The client's row keys of those names are then read, per row, into one row
 * of the table's columns, which the table's {@link EntityHelper.toEntity}
 * reads; every other column of the row is kept as the client gives it.
 */

/** The longest name PostgreSQL keeps whole, in bytes: a longer output name comes back truncated. */
const MAX_IDENTIFIER_BYTES = 63;

/** One column a selection reads: its key in the client's row, its table column and its property. */
interface SelectedField {
  readonly key: string;
  readonly column: string;
  readonly property: string;
}

/** What one selection reads into a row: the fields of a table, at the top level or under a name. */
interface SelectionGroup {
  readonly helper: EntityHelper<TableDefinition>;
  readonly fields: readonly SelectedField[];
  /** The field of the row the fields go under, or undefined for the top level. */
  readonly name: string | undefined;
  /** For an optional nested row, the key of the column that is true when the joined row is absent. */
  readonly absent: string | undefined;
}

/** A selection: the column list it writes, and what it reads back. */
export class Selection {
  constructor(
    /** The column list, as SQL text: every name in it is a checked, quoted identifier. */
    readonly text: string,
    readonly group: SelectionGroup,
  ) {}
}

/** `name` as the output name of a selected column, quoted: refused past what PostgreSQL keeps whole. */
function outputName(name: string): string {
  if (Buffer.byteLength(name) > MAX_IDENTIFIER_BYTES) {
    throw new Error(
      `database: the selected column name "${name}" is longer than ${MAX_IDENTIFIER_BYTES} bytes, which PostgreSQL truncates; use a shorter name`,
    );
  }
  return `"${name}"`;
}

/**
 * A selection of `table`'s columns under the query alias `alias`, written
 * `"alias"."column" AS "<prefix><property>"`; an optional nested one adds
 * the column that tells an absent joined row: its first key `IS NULL`, else
 * every selected column `IS NULL`.
 */
function tableSelection(
  table: TableDefinition,
  alias: string,
  properties: readonly string[] | undefined,
  name: string | undefined,
  optional: boolean,
): Selection {
  const helper = entityHelper(table);
  const source = quoteIdentifier(alias, 'selection alias');
  const prefix = name === undefined ? '' : `${name}.`;
  const names = properties ?? Object.keys(table.schema);
  if (names.length === 0) {
    throw new Error(`database: a selection of table "${table.tableName}" names no column`);
  }
  const fields: SelectedField[] = [];
  const columns: string[] = [];
  for (const property of names) {
    // columnName throws for a property the table does not hold.
    const column = helper.columnName(property);
    assertSafeIdentifier(property, `property "${property}" of table "${table.tableName}"`);
    const output = `${prefix}${property}`;
    columns.push(`${source}.${quoteIdentifier(column, `column of "${property}"`)} AS ${outputName(output)}`);
    fields.push({ key: clientColumnKey(output), column, property });
  }
  let absent: string | undefined;
  if (optional) {
    const key = Object.keys(table.schema).find((property) => isKeyDefinition(table.schema[property]));
    const tested = key === undefined ? fields.map((field) => field.column) : [helper.columnName(key)];
    const output = `${prefix}$absent`;
    const test = tested.map((column) => `${source}.${quoteIdentifier(column, 'column')} IS NULL`).join(' AND ');
    columns.push(`(${test}) AS ${outputName(output)}`);
    absent = clientColumnKey(output);
  }
  return new Selection(columns.join(', '), { helper, fields, name, absent });
}

/** `sql.columns`: see {@link import('../sql-client').SqlClient.columns}. */
export function selectColumns(table: TableDefinition, alias: string, properties?: readonly string[]): Selection {
  return tableSelection(table, alias, properties, undefined, false);
}

/** `sql.nested`: see {@link import('../sql-client').SqlClient.nested}. */
export function selectNested(
  name: string,
  table: TableDefinition,
  alias: string,
  properties?: readonly string[],
  options?: { readonly optional?: boolean },
): Selection {
  assertSafeIdentifier(name, 'nested selection name');
  return tableSelection(table, alias, properties, name, options?.optional === true);
}

/** `sql.alias`: see {@link import('../sql-client').SqlClient.alias}. */
export function selectAlias(name: string, type: SchemaPrimitive): Selection {
  assertSafeIdentifier(name, 'selection alias name');
  const output = outputName(name);
  // A table of the one column: its value is read as a column of `type` is.
  const table: TableDefinition = {
    __table: 'putnami:table',
    tableName: 'selection',
    schema: { [name]: Column(type) },
    options: {},
  };
  return new Selection(output, {
    helper: new EntityHelper(table),
    fields: [{ key: clientColumnKey(name), column: name, property: name }],
    name: undefined,
    absent: undefined,
  });
}

/** How the rows of a template that holds selections are read. */
export interface SelectionPlan {
  /** The group that reads each key of the client's row a selection wrote. */
  readonly byKey: ReadonlyMap<string, SelectionGroup>;
  /** The row fields the selections give: a column of the row under one of these names is not kept. */
  readonly outputs: ReadonlySet<string>;
}

/**
 * The plan of the selections among `values`, or undefined when none is one.
 * Two selections that would give one row field twice fail here, before the
 * statement is sent: name a subset of columns, or nest one of the tables.
 */
export function selectionPlan(values: readonly unknown[]): SelectionPlan | undefined {
  const groups: SelectionGroup[] = [];
  for (const value of values) {
    if (value instanceof Selection) groups.push(value.group);
  }
  if (groups.length === 0) return undefined;
  const byKey = new Map<string, SelectionGroup>();
  const outputs = new Set<string>();
  for (const group of groups) {
    const names = group.name === undefined ? group.fields.map((field) => field.property) : [group.name];
    for (const name of names) {
      if (outputs.has(name)) {
        throw new Error(
          `database: two selections of one query both give the row field "${name}"; select a subset of columns, or nest one table`,
        );
      }
      outputs.add(name);
    }
    for (const field of group.fields) byKey.set(field.key, group);
    if (group.absent !== undefined) byKey.set(group.absent, group);
  }
  return { byKey, outputs };
}

/** One row of a selection's table columns, read by its table: the fields it selected, or null for an absent joined row. */
function readGroup(group: SelectionGroup, row: Record<string, unknown>): Record<string, unknown> | null {
  if (group.absent !== undefined && row[group.absent] === true) return null;
  const columns: Record<string, DatabaseValue> = {};
  for (const field of group.fields) columns[field.column] = row[field.key] as DatabaseValue;
  const entity = group.helper.toEntity<Record<string, unknown>>(columns);
  const read: Record<string, unknown> = {};
  for (const field of group.fields) read[field.property] = entity[field.property];
  return read;
}

/**
 * What builds one row out of a client row of a result's columns: a column
 * kept under its key, or a group read in place of its first key.
 */
type Step =
  | { readonly key: string; readonly group?: undefined }
  | { readonly key?: undefined; readonly group: SelectionGroup };

/**
 * The steps of the rows whose columns are `keys`, in order: each selection's
 * group at its first column; every other column kept, unless a selection
 * gives the same row field, which wins.
 */
function stepsOf(plan: SelectionPlan, keys: readonly string[]): Step[] {
  const steps: Step[] = [];
  const placed = new Set<SelectionGroup>();
  for (const key of keys) {
    const group = plan.byKey.get(key);
    if (group === undefined) {
      if (!plan.outputs.has(key)) steps.push({ key });
    } else if (!placed.has(group)) {
      placed.add(group);
      steps.push({ group });
    }
  }
  return steps;
}

function readRow(steps: readonly Step[], row: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const step of steps) {
    if (step.group === undefined) {
      out[step.key] = row[step.key];
    } else {
      const read = readGroup(step.group, row);
      if (step.group.name !== undefined) out[step.group.name] = read;
      else if (read !== null) Object.assign(out, read);
    }
  }
  return out;
}

/**
 * The client rows of a row query read by `plan`, keeping the result's `count`
 * and `command`. The rows of one statement hold the same columns: the steps
 * are built once, from the first row.
 */
export function readSelectedRows(plan: SelectionPlan, rows: unknown): unknown {
  if (!Array.isArray(rows)) return rows;
  const result = rows as unknown[] & { count?: number; command?: string };
  const out = new Array(result.length) as unknown[] & { count?: number; command?: string };
  let steps: Step[] | undefined;
  for (let i = 0; i < result.length; i++) {
    const row = result[i];
    if (row !== null && typeof row === 'object' && !Array.isArray(row)) {
      steps ??= stepsOf(plan, Object.keys(row));
      out[i] = readRow(steps, row as Record<string, unknown>);
    } else {
      out[i] = row;
    }
  }
  out.count = result.count;
  out.command = result.command;
  return out;
}
