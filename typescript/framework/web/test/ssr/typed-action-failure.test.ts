/**
 * A failed action carries typed data: `invalid()` answers it with its status,
 * and `ActionResult` types both branches, its failure by default as before.
 * The type assertions are checked by the test type check; the runtime
 * expectations hold the values they narrow.
 */
import { describe, expect, it } from 'bun:test';
import { HttpResponse } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import type { ActionFailure, ActionResult } from '../../src/client/hooks/use-action-data.hook';
import { useActionData } from '../../src/client/hooks/use-action-data.hook';
import { invalid } from '../../src/ssr/action';

const spec = (check: string) => ({
  feature: 'typescript/web-application-delivery',
  requirement: 'typed-action-failure',
  check,
});

/** Whether two types are the same, for a compile-time assertion. */
type Equal<A, B> = (<T>() => T extends A ? 1 : 2) extends <T>() => T extends B ? 1 : 2 ? true : false;
const assertType = <T extends true>(value: T) => value;

interface Created {
  id: string;
}
interface TitleError {
  title: string;
  error: string;
}

describe('invalid()', () => {
  specTest(
    "answers the failure's data with its status, 422 by default",
    spec('invalid-fails-an-action-with-its-data-and-status'),
    async () => {
      const failed = invalid({ title: '   ', error: 'Title is required.' });
      const conflict = invalid({ error: 'Taken.' }, { status: 409, headers: { 'Set-Cookie': 'tried=1' } });

      expect(failed).toBeInstanceOf(HttpResponse);
      expect(failed.status).toBe(422);
      expect(failed.rawData()).toEqual({ title: '   ', error: 'Title is required.' });
      expect(await failed.get().json()).toEqual({ title: '   ', error: 'Title is required.' });
      expect(conflict.status).toBe(409);
      expect(conflict.getHeader('Set-Cookie')).toBe('tried=1');
      expect(conflict.getHeader('Content-Type')).toBe('application/json');
    },
  );

  it('accepts an interface as the data', () => {
    const data: TitleError = { title: '', error: 'Required.' };
    expect(invalid(data).rawData()).toEqual(data);
  });

  it('refuses a status that is no failure', () => {
    expect(() => invalid({ error: 'x' }, { status: 200 })).toThrow(RangeError);
    expect(() => invalid({ error: 'x' }, { status: 302 })).toThrow(RangeError);
  });
});

describe('ActionResult', () => {
  specTest(
    'types the failure branch with the data it names',
    spec('the-failure-branch-of-an-action-result-takes-a-type'),
    () => {
      const result = { ok: false, status: 422, title: '   ', error: 'Title is required.' } as ActionResult<
        Created,
        TitleError
      >;
      if (result.ok) {
        assertType<Equal<typeof result.id, string>>(true);
        throw new Error('the result is a failure');
      }
      assertType<Equal<typeof result.title, string>>(true);
      assertType<Equal<typeof result.error, string>>(true);
      assertType<Equal<typeof result.status, number>>(true);
      // @ts-expect-error the success data is not on the failure branch
      void result.id;
      expect([result.title, result.error]).toEqual(['   ', 'Title is required.']);
    },
  );

  specTest(
    'keeps its failure shape when the type names none',
    spec('an-action-result-keeps-its-default-failure'),
    () => {
      assertType<Equal<ActionResult<Created>, ActionResult<Created, ActionFailure>>>(true);
      const result = { ok: false, status: 400, errors: { title: ['Required.'] } } as ActionResult<Created>;
      if (result.ok) throw new Error('the result is a failure');
      assertType<Equal<typeof result.error, string | undefined>>(true);
      assertType<Equal<typeof result.errors, Record<string, string[]> | undefined>>(true);
      // @ts-expect-error the default failure carries no other field
      void result.title;
      expect(result.errors?.['title']).toEqual(['Required.']);
    },
  );

  it('is what useActionData returns for both parameters', () => {
    assertType<
      Equal<ReturnType<typeof useActionData<Created, TitleError>>, ActionResult<Created, TitleError> | undefined>
    >(true);
    assertType<Equal<ReturnType<typeof useActionData<Created>>, ActionResult<Created> | undefined>>(true);
    expect(typeof useActionData).toBe('function');
  });
});
