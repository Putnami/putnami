import { ArrayOf, DateIso, Optional } from '@putnami/runtime';
import { Column, Key, Table } from './table-builders';
import type { InferTable } from './table-inference';

/**
 * Compile-time regression gate: a nullable column, `Column(Optional(T))`,
 * infers as a required `T | null` property, never an optional `T | undefined`
 * one. This file fails `build~types` when the inference drifts. It is
 * type-only coverage: nothing here runs, and nothing is re-exported from the
 * package index.
 */
const Profiles = Table('inference_check_profiles', {
  id: Key(String),
  name: Column(String),
  bio: Column(Optional(String)),
  age: Column(Optional(Number)),
  seenAt: Column(Optional(DateIso)),
  tags: Column(Optional(ArrayOf(String))),
});

type Profile = InferTable<typeof Profiles>;

type Equals<A, B> = (<T>() => T extends A ? 1 : 2) extends <T>() => T extends B ? 1 : 2 ? true : false;

const exact: Equals<
  Profile,
  {
    id: string;
    name: string;
    bio: string | null;
    age: number | null;
    seenAt: string | null;
    tags: string[] | null;
  }
> = true;
void exact;

// A nullable property is required: an entity that omits it is not a Profile.
// @ts-expect-error bio is required, typed string | null
const missing: Profile = { id: 'p1', name: 'Ada', age: null, seenAt: null, tags: null };
void missing;

// undefined is not a database value.
// @ts-expect-error bio is string | null, not undefined
const absent: Profile = { id: 'p1', name: 'Ada', bio: undefined, age: null, seenAt: null, tags: null };
void absent;
