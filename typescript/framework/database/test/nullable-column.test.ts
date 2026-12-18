import { describe, expect } from 'bun:test';
import { DateIso, Optional } from '@putnami/runtime';
import { specTest } from '@putnami/spectest';
import { EntityHelper } from '../src/metadata/entity.helper';
import { Column, type InferTable, Key, Table } from '../src/table';

/**
 * A nullable column holds `T | null`, as PostgreSQL does: its property is
 * required in the inferred entity, a `NULL` read from a row is `null`, and a
 * save takes `null` and sends it as the column's value. The inferred type is
 * also held at compile time by `src/table/table-inference.check.ts`; the live
 * round trip through PostgreSQL is in `repository.test.ts` and
 * `repository-save.live.test.ts`.
 */
const Profiles = Table('nullable_profiles', {
  id: Key(String),
  name: Column(String),
  bio: Column(Optional(String)),
  age: Column(Optional(Number)),
  seenAt: Column(Optional(DateIso), { columnName: 'seen_at' }),
});

type Profile = InferTable<typeof Profiles>;

describe('a nullable column', () => {
  specTest(
    'infers T | null and round-trips NULL as null',
    {
      feature: 'typescript/relational-persistence',
      requirement: 'nullable-column-reads-null',
      check: 'a-nullable-column-infers-t-or-null-and-round-trips-null',
    },
    () => {
      const helper = new EntityHelper(Profiles);
      const row = { id: 'p1', name: 'Ada', bio: null, age: null, seenAt: null };

      // Every read path gives null for NULL: the client's row, a driver row, a compiled find's row.
      const expected: Profile = { id: 'p1', name: 'Ada', bio: null, age: null, seenAt: null };
      expect(helper.toEntity<Profile>({ id: 'p1', name: 'Ada', bio: null, age: null, seen_at: null })).toEqual(
        expected,
      );
      expect(helper.driverEntities<Profile>([{ id: 'p1', name: 'Ada', bio: null, age: null, seen_at: null }])).toEqual([
        expected,
      ]);
      expect(helper.selectedEntities<Profile>([{ ...row }])).toEqual([expected]);
      for (const entity of [helper.toEntity<Profile>({ ...row }), helper.selectedEntity<Profile>([{ ...row }])]) {
        expect(entity?.bio).toBeNull();
        expect(entity?.age).toBeNull();
        expect(entity?.seenAt).toBeNull();
        expect(entity && Object.keys(entity)).toEqual(['id', 'name', 'bio', 'age', 'seenAt']);
      }

      // A save takes null, and writes it as the column's value.
      expect(helper.validateEntity({ id: 'p1', bio: null, age: null, seenAt: null })).toEqual([]);
      expect(helper.validateFullEntity({ ...expected })).toEqual([]);
      expect(helper.toDatabaseValue('bio', null)).toBeNull();
      expect(helper.toDatabaseValue('seenAt', null)).toBeNull();

      // A NOT NULL column still refuses null.
      expect(helper.validateEntity({ id: 'p1', name: null })).not.toEqual([]);
    },
  );
});
