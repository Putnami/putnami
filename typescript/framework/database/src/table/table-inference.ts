import type { InferPrimitive, SchemaDescriptor } from '@putnami/runtime';
import type { ColumnDefinition, KeyDefinition, TableDefinition, TableField } from './table-definition';

/**
 * Whether a column is nullable: Optional() types its descriptor
 * `SchemaDescriptor<T | undefined>`, and its `optional` flag only as `boolean`.
 * A descriptor of unknown type admits undefined too, but stays NOT NULL.
 */
type IsNullableColumn<P> = P extends SchemaDescriptor
  ? unknown extends InferPrimitive<P>
    ? false
    : undefined extends InferPrimitive<P>
      ? true
      : false
  : false;

/**
 * Infer the TypeScript type of a single TableField (Column or Key). A nullable
 * column, `Column(Optional(T))`, holds `T | null`: PostgreSQL stores and
 * returns `NULL`, never an absent value.
 */
export type InferField<F extends TableField> =
  F extends KeyDefinition<infer P>
    ? InferPrimitive<P>
    : F extends ColumnDefinition<infer P>
      ? IsNullableColumn<P> extends true
        ? Exclude<InferPrimitive<P>, undefined> | null
        : InferPrimitive<P>
      : never;

/** Flatten an intersection to a clean object type */
type Simplify<T> = { [K in keyof T]: T[K] } & {};

/**
 * Infer the full entity type from a TableDefinition: every field is a
 * required property, and a nullable column's property is typed `T | null`.
 */
export type InferTable<T extends TableDefinition> =
  T extends TableDefinition<infer S> ? Simplify<{ [K in keyof S]: InferField<S[K]> }> : never;
