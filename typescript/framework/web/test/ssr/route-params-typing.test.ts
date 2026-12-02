/**
 * The path parameters of a route reach a loader and an action as a
 * `Record<string, string>`, always defined: `ctx.params['id']` compiles with no
 * check, and `ctx.params.id` compiles once `.params({ id: String })` declares it.
 * The type assertions are checked by the test type check; the runtime
 * expectations hold the values they read.
 */
import { describe, expect, it } from 'bun:test';
import { action } from '../../src/ssr/action';
import { loader } from '../../src/ssr/loader';

/** Whether two types are the same, for a compile-time assertion. */
type Equal<A, B> = (<T>() => T extends A ? 1 : 2) extends <T>() => T extends B ? 1 : 2 ? true : false;
const assertType = <T extends true>(value: T) => value;

function context(params: Record<string, string>) {
  return { params, queryParams: () => ({}), user: undefined } as never;
}

describe('ctx.params of a route', () => {
  it('reads a parameter of an [id] loader with the bracket form and no check', async () => {
    const def = loader((ctx) => {
      assertType<Equal<typeof ctx.params, Record<string, string>>>(true);
      const id: string = ctx.params['id'];
      return { id };
    });
    const built = loader().handle((ctx) => {
      assertType<Equal<typeof ctx.params, Record<string, string>>>(true);
      return { id: ctx.params['id'] };
    });

    expect(await def.handler(context({ id: '7' }))).toEqual({ id: '7' });
    expect(await built.handler(context({ id: '7' }))).toEqual({ id: '7' });
  });

  it('reads a parameter of an [id] action with the bracket form and no check', async () => {
    const def = action((ctx) => {
      assertType<Equal<typeof ctx.params, Record<string, string>>>(true);
      return { id: ctx.params['id'] };
    });
    const built = action().handle((ctx) => {
      assertType<Equal<typeof ctx.params, Record<string, string>>>(true);
      return { id: ctx.params['id'] };
    });

    expect(await def.handler(context({ id: '7' }))).toEqual({ id: '7' });
    expect(await built.handler(context({ id: '7' }))).toEqual({ id: '7' });
  });

  it('types ctx.params.id once .params({ id: String }) declares it', async () => {
    const def = loader()
      .params({ id: String })
      .handle((ctx) => {
        assertType<Equal<typeof ctx.params.id, string>>(true);
        return { id: ctx.params.id };
      });
    const act = action()
      .params({ id: String })
      .handle((ctx) => {
        assertType<Equal<typeof ctx.params.id, string>>(true);
        return { id: ctx.params.id };
      });

    expect(await def.handler(context({ id: '7' }))).toEqual({ id: '7' });
    expect(await act.handler(context({ id: '7' }))).toEqual({ id: '7' });
  });

  it('rejects the dot form on an undeclared parameter', () => {
    loader((ctx) => {
      // @ts-expect-error the parameters are an index signature: no property access without .params()
      return ctx.params.id;
    });
  });
});
