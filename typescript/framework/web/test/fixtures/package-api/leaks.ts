import type { Location, NavigateFunction, Path as RouterPath, RouteObject } from './react-router';

// Exports that each name a React Router type where the API walk must find it.
// Only test/utils/package-api.ts compiles this module; nothing runs it.

interface Deep {
  a: { b: { c: { d: { e: { f: { g: { h: Location } } } } } } };
}

/** Reached at its second level, after the walk met `Location` deeper elsewhere. */
export interface Shallow {
  deep: Deep;
  near: { location: Location };
}

/** Only nine levels down, with nothing nearer. */
export interface OnlyDeep {
  a: { b: { c: { d: { e: { f: { g: { h: { i: Location } } } } } } } };
}

/** Behind an index signature. */
export interface ByKey {
  [key: string]: NavigateFunction;
}

/** In a generic default. */
export type WithDefault<T = RouteObject> = { value: T };

/** In a function's type-parameter constraint. */
export declare function constrained<T extends RouteObject>(value: T): void;

/** In a conditional type's branch. */
export type Cond<T> = T extends string ? Location : never;

/** In a function's conditional return type. */
export declare function cond<T>(value: T): [T] extends [string] ? Location : RouterPath;

/** In a mapped type's template. */
export type Mapped<K extends string> = { [P in K]: Location };

/** In what an interface extends. */
export interface Ext extends RouterPath {}

/** Behind an indexed access in a conditional type. */
export declare function idx<T extends { a: unknown }>(value: T): T['a'] extends string ? NavigateFunction : null;

/** In a conditional type over a template literal. */
export type Tmpl<T extends string> = `${T}` extends 'x' ? Location : never;

/** In a protected member a subclass reads. */
export declare class Guarded {
  protected location: Location;
}

/** Names no React Router type. */
export interface Clean {
  pathname: string;
}
