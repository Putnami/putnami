import { describe, expect, it } from 'bun:test';
import { tryContext } from '@putnami/runtime';
import { carried, carry } from '../../src/http/route-continuations';

describe('the context a generated route carries for its continuations', () => {
  it('hands each continuation the context its request carried, whatever order the values settle in', async () => {
    const answered = (settled: unknown) => [carried<{ id: number }>().id, settled];
    const failed = (error: unknown) => [carried<{ id: number }>().id, (error as Error).message];
    let releaseFirst: (value: string) => void = () => {};
    const first = carry(
      { id: 1 },
      new Promise<string>((resolve) => {
        releaseFirst = resolve;
      }),
      answered,
      failed,
    );
    const second = carry({ id: 2 }, Promise.reject(new Error('second')), answered, failed);
    const thenable = {
      // biome-ignore lint/suspicious/noThenProperty: a handler may answer a thenable that is not a promise
      then: (resolve: (value: string) => void) => resolve('thenable'),
    } as PromiseLike<string>;
    const third = carry({ id: 3 }, thenable, answered, failed);
    expect(await second).toEqual([2, 'second']);
    expect(await third).toEqual([3, 'thenable']);
    releaseFirst('first');
    expect(await first).toEqual([1, 'first']);
  });

  it('is not the async context of the application, and leaves none behind', async () => {
    const seen = await carry(
      { id: 1 },
      Promise.resolve('value'),
      () => tryContext(),
      () => 'failed',
    );
    expect(seen).toBeUndefined();
    expect(carried()).toBeUndefined();
  });
});
