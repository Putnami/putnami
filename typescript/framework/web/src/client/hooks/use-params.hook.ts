import { useParams as useRouterParams } from 'react-router';
import type { Params } from '../../shared/router.types';

/**
 * Returns the params the current location matched, by name. Name the params
 * as keys (`useParams<'id'>()`) or as a record (`useParams<{ id: string }>()`).
 */
export function useParams<ParamsOrKey extends string | Record<string, string | undefined> = string>(): Readonly<
  [ParamsOrKey] extends [string] ? Params<ParamsOrKey> : Partial<ParamsOrKey>
> {
  return useRouterParams() as Readonly<[ParamsOrKey] extends [string] ? Params<ParamsOrKey> : Partial<ParamsOrKey>>;
}
