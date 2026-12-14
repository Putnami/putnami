import { describe, expect, it } from 'bun:test';
import { DateIso, Int, Optional } from '@putnami/runtime';
import { Column, Key, Table } from '../src';
import { EntityHelper } from '../src/metadata';

/**
 * A compiled find reads its rows with the reader of the shape it selects
 * (EntityHelper.selectedEntities): what it makes of each row is what
 * driverEntities makes of it, a row it does not read in place included.
 */

const CREATED = new Date('2026-01-02T03:04:05.000Z');

const Items = Table('selected_items', {
  id: Key(String),
  ownerId: Column(String, { columnName: 'owner_id' }),
  label: Column(Optional(String)),
  size: Column(Int),
  price: Column(Number, { columnType: 'NUMERIC' }),
  tags: Column(String, { fromDatabase: (value) => (typeof value === 'string' ? value.split(',') : value) }),
  scores: Column(Optional(String)),
  createdAt: Column(DateIso, { columnName: 'created_at' }),
});

/** A row as a compiled find of Items selects it: each column under its property, in schema order. */
function selectedRow(id: string): Record<string, unknown> {
  return {
    id,
    ownerId: 'o1',
    label: null,
    size: 3,
    price: '12.50',
    tags: 'a,b',
    scores: new Int32Array([1, 2]),
    createdAt: CREATED,
  };
}

const read = { tags: ['a', 'b'], price: 12.5, scores: [1, 2], createdAt: CREATED.toISOString() };

describe('EntityHelper.selectedEntities', () => {
  it('reads each row in place, as driverEntities reads it', () => {
    const helper = new EntityHelper(Items);
    const rows = [selectedRow('i1'), selectedRow('i2')];
    const copies = [selectedRow('i1'), selectedRow('i2')];

    const entities = helper.selectedEntities<Record<string, unknown>>(rows);

    expect(entities[0]).toBe(rows[0] as Record<string, unknown>);
    expect(entities[1]).toBe(rows[1] as Record<string, unknown>);
    expect(entities).toEqual(new EntityHelper(Items).driverEntities(copies));
    expect(entities[0]).toEqual({ ...selectedRow('i1'), ...read });
  });

  it('reads the first row alone for a find of one entity, and nothing from no row', () => {
    const helper = new EntityHelper(Items);
    const row = selectedRow('i1');

    expect(helper.selectedEntity<Record<string, unknown>>([row, selectedRow('i2')])).toBe(row);
    expect(row).toEqual({ ...selectedRow('i1'), ...read });
    expect(helper.selectedEntity([])).toBeUndefined();
  });

  it('copies a row that lacks a column, or is not a plain object, as driverEntities does', () => {
    const helper = new EntityHelper(Items);
    const { label: _label, ...lacking } = selectedRow('i1');
    const inherited = Object.assign(Object.create({ inherited: true }), selectedRow('i2'));

    const lackingRead = helper.selectedEntities<Record<string, unknown>>([{ ...lacking }]);
    const inheritedRead = helper.selectedEntities<Record<string, unknown>>([inherited]);

    expect(lackingRead).toEqual(new EntityHelper(Items).driverEntities([{ ...lacking }]));
    expect(lackingRead[0]).not.toHaveProperty('label');
    expect(inheritedRead).toEqual(
      new EntityHelper(Items).driverEntities([Object.assign(Object.create({ inherited: true }), selectedRow('i2'))]),
    );
    expect(inheritedRead[0]).not.toBe(inherited);
  });

  it('reads only the first `count` rows', () => {
    const helper = new EntityHelper(Items);

    expect(helper.selectedEntities([selectedRow('i1'), selectedRow('i2')], 1)).toHaveLength(1);
  });

  it('reads with driverEntities a table whose find selects every column', () => {
    // Two fields read from one column: no list of names reads a row in place, and a find selects `*`.
    const Shared = Table('selected_shared', {
      id: Key(String),
      ownerId: Column(String, { columnName: 'owner' }),
      owner: Column(String),
    });
    const helper = new EntityHelper(Shared);
    const rows = [{ id: 'i1', owner: 'o1' }];

    expect(helper.inPlaceOutputs()).toBeUndefined();
    expect(helper.selectedEntities(rows)).toEqual(new EntityHelper(Shared).driverEntities([{ id: 'i1', owner: 'o1' }]));
  });
});
