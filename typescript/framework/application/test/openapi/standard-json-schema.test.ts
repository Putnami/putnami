import { describe, expect, test } from 'bun:test';
import type { StandardSchemaV1 } from '@putnami/utils';
import { standardJsonSchema } from '../../src/openapi/standard-json-schema';

/** A validator whose conversion answers `schema` for the targets it accepts. */
function converting(schema: unknown, accepts: readonly string[] = ['openapi-3.0', 'draft-07']): StandardSchemaV1 {
  const convert = ({ target }: { target: string }) => {
    if (!accepts.includes(target)) throw new Error(`unsupported target ${target}`);
    return schema as Record<string, unknown>;
  };
  return {
    '~standard': {
      version: 1,
      vendor: 'hand',
      validate: (value: unknown) => ({ value }),
      jsonSchema: { input: convert, output: convert },
    },
  } as StandardSchemaV1;
}

const strict = (schema: unknown, accepts?: readonly string[]) =>
  standardJsonSchema(converting(schema, accepts), 'input', 'endpoint POST /x body', true);
const lenient = (schema: unknown) => standardJsonSchema(converting(schema), 'output', 'endpoint GET /x returns', false);

describe('the JSON Schema of a Standard Schema validator', () => {
  test('falls back to draft-07 and reads its spellings', () => {
    const schema = strict(
      {
        $schema: 'http://json-schema.org/draft-07/schema#',
        type: 'object',
        properties: {
          name: { type: ['string', 'null'] },
          kind: { const: 'a' },
          size: { type: 'number', exclusiveMinimum: 0, exclusiveMaximum: 10 },
          id: { type: 'string', format: 'ipv4' },
          when: { type: 'string', format: 'date-time' },
        },
        required: ['name'],
      },
      ['draft-07'],
    );
    expect(schema).toEqual({
      type: 'object',
      properties: {
        name: { type: 'string', nullable: true },
        kind: { type: 'string', enum: ['a'] },
        size: { type: 'number', minimum: 0, exclusiveMinimum: true, maximum: 10, exclusiveMaximum: true },
        id: { type: 'string' },
        when: { type: 'string', format: 'date-time' },
      },
      required: ['name'],
    });
  });

  test('reads nulls in an enum, a type or a branch as nullable', () => {
    expect(strict({ enum: ['a', null] })).toEqual({ type: 'string', enum: ['a'], nullable: true });
    expect(strict({ anyOf: [{ type: 'string' }, { type: 'null' }] })).toEqual({ type: 'string', nullable: true });
    expect(strict({ oneOf: [{ type: 'string' }, { enum: [null] }] })).toEqual({ type: 'string', nullable: true });
    expect(strict({ type: 'null' })).toEqual({ 'x-putnami-json': 'any' } as never);
    expect(strict({ anyOf: [{ type: 'string' }, { type: 'number' }] })).toEqual({
      oneOf: [{ type: 'string' }, { type: 'number' }],
    });
    expect(strict({ type: ['string', 'number'] })).toEqual({ oneOf: [{ type: 'string' }, { type: 'number' }] });
    expect(strict({ anyOf: [] })).toEqual({ 'x-putnami-json': 'any' } as never);
    // A generated client reads null on the union node: a null branch, or a
    // branch's own nullable, is hoisted there.
    expect(strict({ anyOf: [{ type: 'string' }, { type: 'number' }, { type: 'null' }] })).toEqual({
      oneOf: [{ type: 'string' }, { type: 'number' }],
      nullable: true,
    });
    expect(strict({ anyOf: [{ type: 'string', nullable: true }, { type: 'number' }] })).toEqual({
      oneOf: [{ type: 'string' }, { type: 'number' }],
      nullable: true,
    });
    expect(
      strict({
        oneOf: [
          { type: 'string', nullable: true },
          { type: 'number', nullable: true },
        ],
      }),
    ).toEqual({
      oneOf: [{ type: 'string' }, { type: 'number' }],
      nullable: true,
    });
    expect(() => strict({ anyOf: [{ type: 'string', nullable: true }, { type: 'string' }] })).toThrow('may overlap');
    expect(lenient({ anyOf: [{ type: 'string' }, { type: 'number' }, { type: 'null' }] })).toEqual({
      oneOf: [{ type: 'string' }, { type: 'number' }],
      nullable: true,
    });
  });

  test('inlines local references and refuses a recursive or missing one', () => {
    expect(
      strict({
        type: 'object',
        properties: { a: { $ref: '#/$defs/A' }, b: { $ref: '#/definitions/B', description: 'b' } },
        $defs: { A: { type: 'string' } },
        definitions: { B: { type: 'boolean' } },
      }),
    ).toEqual({
      type: 'object',
      properties: { a: { type: 'string' }, b: { type: 'boolean', description: 'b' } },
    });
    expect(() => strict({ type: 'object', properties: { a: { $ref: '#/$defs/Missing' } } })).toThrow(
      'endpoint POST /x body at a: the schema references #/$defs/Missing, which it does not define',
    );
    expect(() => strict({ type: 'array', items: { $ref: '#' } })).toThrow('is recursive (#)');
  });

  test('publishes anyOf as oneOf only when its branches are disjoint', () => {
    const overlapping = { anyOf: [{ type: 'string', enum: ['auto'] }, { type: 'string' }] };
    expect(() => strict(overlapping)).toThrow('is a union whose branches may overlap (anyOf)');
    expect(lenient(overlapping)).toEqual({ anyOf: [{ type: 'string', enum: ['auto'] }, { type: 'string' }] });
    expect(() => strict({ anyOf: [{ type: 'integer' }, { type: 'number' }] })).toThrow('may overlap');
    expect(strict({ anyOf: [{ enum: ['a', 'b'] }, { enum: ['c'] }] })).toEqual({
      oneOf: [
        { type: 'string', enum: ['a', 'b'] },
        { type: 'string', enum: ['c'] },
      ],
    });
    expect(() => strict({ anyOf: [{ enum: ['a', 'b'] }, { enum: ['b'] }] })).toThrow('may overlap');
    const tagged = (tag: string) => ({
      type: 'object',
      properties: { kind: { const: tag }, value: { type: 'string' } },
      required: ['kind'],
    });
    expect(strict({ anyOf: [tagged('a'), tagged('b')] }).oneOf).toHaveLength(2);
    expect(() => strict({ anyOf: [tagged('a'), tagged('a')] })).toThrow('may overlap');
    // A discriminator that admits null in two branches tells neither apart.
    const nullableTag = (tag: string) => ({
      type: 'object',
      properties: { k: { enum: [tag, null] }, x: { type: 'string' } },
      required: ['k'],
    });
    expect(() => strict({ anyOf: [nullableTag('a'), nullableTag('b')] })).toThrow('may overlap');
    // A document without a client contract hoists a branch's null to the node too.
    expect(lenient({ anyOf: [{ type: 'string', nullable: true }, { type: 'string' }] })).toEqual({
      anyOf: [{ type: 'string' }, { type: 'string' }],
      nullable: true,
    });
    expect(
      lenient({
        oneOf: [
          { type: 'object', nullable: true },
          { type: 'array', items: { type: 'string' }, nullable: true },
        ],
      }),
    ).toEqual({
      oneOf: [{ type: 'object' }, { type: 'array', items: { type: 'string' } }],
      nullable: true,
    } as never);
    expect(() =>
      strict({ anyOf: [{ type: 'object', properties: { a: { type: 'string' } } }, { type: 'object' }] }),
    ).toThrow('may overlap');
    // Branches of other JSON types are disjoint, an object or an array among them.
    expect(strict({ anyOf: [{ type: 'string' }, { type: 'array', items: { type: 'string' } }] }).oneOf).toHaveLength(2);
    expect(
      strict({
        anyOf: [
          { type: 'object', properties: {} },
          { type: 'array', items: { type: 'string' } },
        ],
      }).oneOf,
    ).toHaveLength(2);
    expect(() => strict({ anyOf: [{ type: 'object' }, { type: 'object' }] })).toThrow('may overlap');
    expect(() => strict({ anyOf: [{ type: 'string' }, { description: 'anything' }] })).toThrow('may overlap');
    // A type list is a union like any other: integer and number overlap.
    expect(() => strict({ type: ['integer', 'number'] })).toThrow('may overlap');
    // Nested unions of literals are flattened, then checked.
    expect(
      strict({ anyOf: [{ anyOf: [{ const: 'a' }, { const: 'b' }] }, { const: 'c' }, { type: 'number' }] }),
    ).toEqual({
      oneOf: [
        { type: 'string', enum: ['a'] },
        { type: 'string', enum: ['b'] },
        { type: 'string', enum: ['c'] },
        { type: 'number' },
      ],
    });
    expect(() => strict({ anyOf: [{ anyOf: [{ const: 'a' }, { const: 'b' }] }, { const: 'a' }] })).toThrow(
      'may overlap',
    );
    // A library's oneOf already states its branches exclusive.
    expect(strict({ oneOf: [{ type: 'string', enum: ['auto'] }, { type: 'string' }] }).oneOf).toHaveLength(2);
  });

  test('keeps a single allOf member and refuses an intersection', () => {
    expect(strict({ allOf: [{ type: 'string' }] })).toEqual({ type: 'string' });
    expect(() => strict({ allOf: [{ type: 'string' }, { minLength: 1 }] })).toThrow('uses allOf');
    expect(lenient({ allOf: [{ type: 'string' }, { minLength: 1 }] })).toEqual({
      allOf: [{ type: 'string' }, { minLength: 1 }],
    } as never);
  });

  test('declares the width of an integer', () => {
    expect(strict({ type: 'integer', format: 'uint32' })).toEqual({ type: 'integer', format: 'uint32' });
    expect(strict({ type: 'integer', minimum: 0, maximum: 10 })).toEqual({
      type: 'integer',
      format: 'int32',
      minimum: 0,
      maximum: 10,
    });
    expect(strict({ type: 'integer' })).toEqual({ type: 'integer', format: 'int64' });
    expect(() => strict({ type: 'integer', maximum: 2 ** 63 })).toThrow('which is not an exact integer');
    expect(lenient({ type: 'integer', maximum: 2 ** 63 })).toEqual({ type: 'integer', format: 'int64' });
  });

  test('reads maps, arrays and opaque values', () => {
    expect(
      strict({ type: 'object', propertyNames: { type: 'string' }, additionalProperties: { type: 'number' } }),
    ).toEqual({ type: 'object', additionalProperties: { type: 'number' } });
    expect(strict({ additionalProperties: true })).toEqual({ type: 'object', additionalProperties: true });
    expect(strict({ type: 'array' })).toEqual({ type: 'array', items: { 'x-putnami-json': 'any' } } as never);
    expect(strict(true)).toEqual({ 'x-putnami-json': 'any' } as never);
    expect(strict({ title: 'Anything', description: 'any JSON', examples: [1] })).toEqual({
      'x-putnami-json': 'any',
      title: 'Anything',
      description: 'any JSON',
    } as never);
    expect(lenient({ description: 'any JSON' })).toEqual({ description: 'any JSON' });
  });

  test('refuses in a first-party contract what it cannot carry, and drops it elsewhere', () => {
    expect(() => strict({ type: 'array', items: [{ type: 'string' }] })).toThrow('uses items (a tuple)');
    expect(() => strict({ type: 'object', propertyNames: { pattern: '^a' } })).toThrow('uses propertyNames');
    expect(() =>
      strict({ type: 'object', properties: { a: { type: 'string' } }, additionalProperties: { type: 'number' } }),
    ).toThrow('declares named properties and a typed additionalProperties');
    expect(() => strict({ enum: ['a', 1] })).toThrow('is an enum of values of several types');
    expect(() => strict({ type: 'string', not: { const: 'x' } })).toThrow('uses not');
    expect(() => strict({ type: 'date' })).toThrow('has type "date"');
    expect(() => strict(false)).toThrow('is not a JSON Schema object');
    expect(
      lenient({ type: 'object', properties: { a: { type: 'string' } }, additionalProperties: { type: 'number' } }),
    ).toEqual({ type: 'object', properties: { a: { type: 'string' } }, additionalProperties: { type: 'number' } });
    expect(lenient({ type: 'string', not: { const: 'x' } })).toEqual({
      type: 'string',
      not: { type: 'string', enum: ['x'] },
    } as never);
    expect(lenient({ type: 'number', multipleOf: 5 })).toEqual({ type: 'number', multipleOf: 5 } as never);
    expect(lenient({ type: 'object', minProperties: 1, maxProperties: 3 })).toEqual({
      type: 'object',
      minProperties: 1,
      maxProperties: 3,
    } as never);
  });

  test('names the validator that cannot convert itself', () => {
    const bare = { '~standard': { version: 1, vendor: 'arktype', validate: (value: unknown) => ({ value }) } };
    expect(() => standardJsonSchema(bare as StandardSchemaV1, 'input', 'endpoint POST /x body', true)).toThrow(
      'endpoint POST /x body: the arktype validator does not implement the Standard JSON Schema interface',
    );
    expect(() => strict({ type: 'string' }, [])).toThrow(
      "endpoint POST /x body: the validator's input cannot be converted to JSON Schema: unsupported target draft-07",
    );
  });
});
