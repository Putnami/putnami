import type { EntityHelper } from '../metadata';
import { clientRow, clientRows } from '../postgres/sql-query';
import type { TableDefinition } from '../table';
import type { DatabaseValue } from '../type.type';

/**
 * The entity of the first row of a row query's driver result, as
 * `EntityHelper.driverEntities` reads it, or `undefined` when the result has
 * no row: a find of one entity reads its row with no array of entities. It
 * is a function of this module, not a method of the helper, so the helper's
 * public surface stays as it is; the two steps it shares with `driverEntities`
 * are the helper's private ones. The package index does not export it.
 */
export function driverEntity<T extends TableDefinition, E>(helper: EntityHelper<T>, result: unknown): E | undefined {
  if (Array.isArray(result)) {
    if (result.length === 0) return undefined;
    const first: unknown = result[0];
    if (first !== null && typeof first === 'object' && !Array.isArray(first)) {
      // biome-ignore lint/complexity/useLiteralKeys: the helper's private steps, shared with driverEntities.
      const shape = helper['driverShapeOf'](first as Record<string, unknown>);
      // biome-ignore lint/complexity/useLiteralKeys: as above.
      return (helper['readDriverRow'](first, shape) ?? helper.toEntity(clientRow(first, shape.columns) as never)) as E;
    }
  }
  const rows = clientRows(result) as ArrayLike<Record<string, DatabaseValue>>;
  return rows.length > 0 ? helper.toEntity<E>(rows[0] as Record<string, DatabaseValue>) : undefined;
}
