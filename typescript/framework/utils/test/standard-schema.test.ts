import { describe, expect, test } from 'bun:test';
import {
  hasStandardJsonSchema,
  isStandardSchema,
  type StandardSchemaV1,
  standardIssueErrors,
  validateStandard,
} from '../src/index';
import { Int } from '../src/shared/schema';

function validator(
  validate: StandardSchemaV1['~standard']['validate'],
  extra: Record<string, unknown> = {},
): StandardSchemaV1 {
  return { '~standard': { version: 1, vendor: 'test', validate, ...extra } };
}

describe('Standard Schema helpers', () => {
  test('recognizes a Standard Schema validator and nothing else', () => {
    expect(isStandardSchema(validator((value) => ({ value })))).toBe(true);
    const callable = Object.assign(() => undefined, {
      '~standard': { version: 1, vendor: 'test', validate: (value: unknown) => ({ value }) },
    });
    expect(isStandardSchema(callable)).toBe(true);
    expect(isStandardSchema({ id: Int })).toBe(false);
    expect(isStandardSchema(null)).toBe(false);
    expect(isStandardSchema('text')).toBe(false);
    expect(isStandardSchema({ '~standard': { version: 2, validate: () => ({}) } })).toBe(false);
    expect(isStandardSchema({ '~standard': { version: 1 } })).toBe(false);
    expect(isStandardSchema({ '~standard': null })).toBe(false);
  });

  test('tells whether a validator converts itself to JSON Schema', () => {
    const converter = { input: () => ({}), output: () => ({}) };
    expect(hasStandardJsonSchema(validator((value) => ({ value }), { jsonSchema: converter }))).toBe(true);
    expect(hasStandardJsonSchema(validator((value) => ({ value })))).toBe(false);
    expect(hasStandardJsonSchema(validator((value) => ({ value }), { jsonSchema: { input: () => ({}) } }))).toBe(false);
  });

  test('settles synchronously for a synchronous validator', () => {
    const outcome = validateStandard(
      validator((value) => ({ value: { seen: value } })),
      1,
      'body',
    );
    expect(outcome).toEqual({ value: { seen: 1 } });
  });

  test('settles through a promise for an asynchronous validator', async () => {
    const outcome = validateStandard(
      validator(async () => ({ issues: [{ message: 'nope' }] })),
      1,
      'query',
    );
    expect(outcome).toBeInstanceOf(Promise);
    expect(await outcome).toEqual({ errors: [{ field: 'query', message: 'query: nope' }] });
  });

  test('names each issue by its path under the label', () => {
    expect(
      standardIssueErrors(
        [
          { message: 'required', path: ['name'] },
          { message: 'too small', path: ['items', 1, { key: 'qty' }] },
          { message: 'odd', path: [Symbol.for('s')] },
          { message: 'whole' },
        ],
        'body',
      ),
    ).toEqual([
      { field: 'body.name', message: 'body.name: required' },
      { field: 'body.items[1].qty', message: 'body.items[1].qty: too small' },
      { field: 'body.Symbol(s)', message: 'body.Symbol(s): odd' },
      { field: 'body', message: 'body: whole' },
    ]);
  });
});
