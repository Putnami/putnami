import { describe, expect, it } from 'bun:test';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { specTest } from '@putnami/spectest';
import {
  type AcceptedInput,
  ArrayOf,
  type BuiltCheck,
  bindAcceptedInput,
  Constrained,
  compileAcceptedInput,
  compileSchema,
  Default,
  Desc,
  Email,
  emitAcceptedInput,
  Int,
  MapOf,
  MaxLength,
  Min,
  MinLength,
  Optional,
  type SchemaConstraint,
  type SchemaDefinition,
  type SchemaDescriptor,
  type SchemaPrimitive,
  Uuid,
  type ValidationError,
  validateSchema,
} from '../src/shared/schema';
import { compileAcceptedInputTree } from '../src/shared/schema/validate';

const id = '550e8400-e29b-41d4-a716-446655440000';
/** One character, two code units: a surrogate pair. */
const face = '\u{1F600}';

/** Schemas with the inputs to check them on, valid and not. */
const cases: { schema: SchemaDefinition; coerce: boolean; inputs: unknown[] }[] = [
  {
    schema: { id: Uuid },
    coerce: true,
    inputs: [{ id }, { id: 'not-a-uuid' }, {}, { id: null }, { id: 7 }, null, 'text', [id]],
  },
  {
    schema: { page: Default(Int, 1), size: Optional(Min(1)), active: Boolean, q: Optional(String) },
    coerce: true,
    inputs: [
      { page: '3', size: '10', active: 'true', q: 'x' },
      { active: 'false' },
      { page: '1.5', active: 'true' },
      { page: 'abc', active: 'true' },
      { size: '0', active: 'true' },
      { active: 'yes' },
      { page: null, size: undefined, active: true },
      {},
    ],
  },
  {
    schema: {
      title: MaxLength(200),
      description: Default(String, ''),
      priority: Default(Int, 1),
      email: Optional(Email),
    },
    coerce: false,
    inputs: [
      { title: 'Write the report' },
      { title: 'Write', description: 'd', priority: 3, email: 'a@example.com' },
      { title: 'x'.repeat(201) },
      { title: 'Write', priority: '3' },
      { title: 'Write', priority: 1.5 },
      { title: 'Write', email: 'not-an-email' },
      { title: 'Write', extra: 'ignored' },
      { description: 'no title' },
      { title: 'Write', amount: Number.NaN },
    ],
  },
  {
    schema: { amount: Number, label: Default(String, null as unknown as string) },
    coerce: false,
    inputs: [{ amount: 1 }, { amount: Number.NaN }, { amount: '1' }, { amount: 2, label: 'l' }],
  },
  {
    schema: { tags: ArrayOf(String), ids: Optional(ArrayOf(Int)), flags: ArrayOf(Boolean) },
    coerce: true,
    inputs: [
      { tags: ['a', 'b'], ids: ['1', 2], flags: ['true', false] },
      { tags: [], flags: [] },
      { tags: ['a', null], flags: [] },
      { tags: 'a', flags: [] },
      { tags: ['a'], ids: ['1.5'], flags: [] },
      { flags: [] },
    ],
  },
  {
    schema: { prices: MapOf(String, Number), labels: Optional(MapOf(String, MaxLength(3))) },
    coerce: false,
    inputs: [
      { prices: { a: 1, b: 2 } },
      { prices: {}, labels: { x: 'abc' } },
      { prices: { a: '1' } },
      { prices: { a: 1 }, labels: { x: 'abcd' } },
      { prices: [1, 2] },
      { prices: JSON.parse('{"__proto__": 1, "constructor": 2}') },
      { prices: { a: undefined } },
    ],
  },
  {
    // Length bounds count characters: a surrogate pair counts once, and so does a lone surrogate.
    schema: {
      title: Constrained(MinLength(2), MaxLength(4)),
      code: Optional(MaxLength(0)),
      note: Optional(MinLength(0)),
      size: Optional({ ...MinLength(1), baseType: 'number' }),
    },
    coerce: true,
    inputs: [
      { title: 'ab' },
      { title: 'a' },
      { title: 'abcd' },
      { title: 'abcde' },
      { title: face },
      { title: face + face },
      { title: face.repeat(4) },
      { title: face.repeat(5) },
      { title: `a${face}b` },
      { title: '\uD83Da' },
      { title: 'abc\uDE00\uD83D' },
      { title: 'ab', code: '' },
      { title: 'ab', code: 'x' },
      { title: 'ab', note: '' },
      { title: 'ab', size: 5 },
      { title: 42 },
      { title: 'ab', code: 7 },
    ],
  },
  {
    schema: {
      name: String,
      owner: { id: Int, email: Optional(Email) },
      address: Desc('Where it ships', { city: String, zip: Default(String, '00000') }),
      items: ArrayOf({ sku: String, quantity: Min(1) }),
      limits: Default({ max: Int }, { max: 10 }),
    },
    coerce: false,
    inputs: [
      { name: 'n', owner: { id: 1 }, address: { city: 'c' }, items: [{ sku: 's', quantity: 2 }] },
      {
        name: 'n',
        owner: { id: 1, email: 'a@example.com' },
        address: { city: 'c', zip: '1' },
        items: [],
        limits: { max: 3 },
      },
      { name: 'n', owner: { id: 1.5 }, address: { city: 'c' }, items: [] },
      { name: 'n', owner: [], address: { city: 'c' }, items: [] },
      { name: 'n', owner: { id: 1 }, address: null, items: [] },
      { name: 'n', owner: { id: 1 }, address: { city: 'c' }, items: [{ sku: 's', quantity: 0 }] },
      { name: 'n', owner: { id: 1 }, address: { city: 'c' }, items: [null] },
      { name: 'n', owner: { id: 1 }, address: { city: 'c' }, items: [], limits: { max: 'x' } },
    ],
  },
];

/** The two forms of the check: generated from source on this runtime, and the closure tree of a runtime that refuses it. */
const forms: { name: string; compile: (schema: SchemaDefinition, coerce: boolean) => AcceptedInput | undefined }[] = [
  { name: 'generated', compile: (schema, coerce) => compileAcceptedInput(schema, { coerce }) },
  { name: 'closure tree', compile: compileAcceptedInputTree },
];

/** What the generic walk alone answers: a new schema object each call, so validateSchema compiles nothing. */
function walk(schema: SchemaDefinition, input: unknown, coerce: boolean) {
  return validateSchema({ ...schema }, input, { coerce, label: 'field' });
}

describe('compileAcceptedInput', () => {
  for (const form of forms) {
    for (const [index, { schema, coerce, inputs }] of cases.entries()) {
      specTest(
        `${form.name}: accepts what the walk accepts, with the same data, and nothing else (case ${index})`,
        {
          feature: 'typescript/declarative-schema',
          requirement: 'compiled-parity',
          check: 'valid-input-agrees-inline',
        },
        () => {
          const accepted = form.compile(schema, coerce);
          expect(accepted).toBeDefined();
          for (const input of inputs) {
            const generic = walk(schema, input, coerce);
            const data = accepted?.(input);
            if (generic.errors.length > 0) {
              expect(data).toBeUndefined();
            } else {
              // The same fields, in the same order, with the same values.
              expect(data).toEqual(generic.data);
              expect(Object.keys(data ?? {})).toEqual(Object.keys(generic.data));
            }
          }
        },
      );
    }
  }

  it('generates the check on this runtime: its code names the fields, and holds no default', () => {
    const accepted = compileAcceptedInput({ title: String, label: Default(String, 'default label') });
    expect(accepted?.toString()).toContain('input["title"]');
    expect(accepted?.toString()).not.toContain('default label');
    expect(accepted?.({ title: 't' })).toEqual({ title: 't', label: 'default label' });
  });

  it('writes any field name into the generated code as a string literal', () => {
    const names = [
      'a"b',
      'a\\b',
      "it's",
      'line\nbreak',
      '\u2028',
      '</script>',
      '${x}',
      '__proto__x',
      'constructor',
      '',
    ];
    const schema: SchemaDefinition = {};
    const input: Record<string, unknown> = {};
    for (const [index, name] of names.entries()) {
      schema[name] = Int;
      input[name] = index;
    }
    for (const form of forms) {
      const accepted = form.compile(schema, false);
      expect(accepted?.(input)).toEqual(walk(schema, input, false).data);
      expect(accepted?.({ ...input, constructor: 'x' })).toBeUndefined();
    }
  });

  it('runs each constraint of a field, in order, on the coerced value', () => {
    const seen: unknown[] = [];
    const recorded = (name: string, accepts: boolean): SchemaConstraint => ({
      name,
      message: `fails ${name}`,
      validate: (value) => {
        seen.push([name, value]);
        return accepts;
      },
    });
    const schema = { n: { ...Int, constraints: [recorded('first', true), recorded('second', true)] } };
    for (const form of forms) {
      seen.length = 0;
      expect(form.compile(schema, true)?.({ n: '4' })).toEqual({ n: 4 });
      expect(seen).toEqual([
        ['first', 4],
        ['second', 4],
      ]);
    }
    const refusing = { n: { ...Int, constraints: [recorded('refuses', false), recorded('never', true)] } };
    for (const form of forms) {
      seen.length = 0;
      expect(form.compile(refusing, true)?.({ n: '4' })).toBeUndefined();
      expect(seen).toEqual([['refuses', 4]]);
    }
  });

  it('tests the bounds of MinLength and MaxLength in the generated code, and calls a constraint built elsewhere', () => {
    const bounded = compileAcceptedInput({ title: Constrained(MinLength(1), MaxLength(3)) });
    expect(bounded?.toString()).not.toContain('.validate(');
    expect(bounded?.({ title: 'abc' })).toEqual({ title: 'abc' });
    expect(bounded?.({ title: 'abcd' })).toBeUndefined();
    // The name and value of MinLength(1), another rule: its own validate decides.
    const lookalike: SchemaConstraint = {
      name: 'minLength',
      value: 1,
      message: 'must be ok',
      validate: (value) => value === 'ok',
    };
    const custom = compileAcceptedInput({ title: { ...MinLength(1), constraints: [lookalike] } });
    expect(custom?.toString()).toContain('.validate(');
    expect(custom?.({ title: 'ok' })).toEqual({ title: 'ok' });
    expect(custom?.({ title: 'abc' })).toBeUndefined();
  });

  it('accepts the valid inputs it was built for', () => {
    expect(compileAcceptedInput({ id: Uuid }, { coerce: true })?.({ id })).toEqual({ id });
    expect(compileAcceptedInput({ page: Default(Int, 1) }, { coerce: true })?.({ page: '2' })).toEqual({ page: 2 });
  });

  it('reads a null, undefined or non-object input as validateSchema does', () => {
    const nonObjects: unknown[] = [null, undefined, 'text', 42, true, [], [id]];
    const optional = { q: Optional(String), page: Default(Int, 1) };
    const accepted = compileAcceptedInput(optional, { coerce: true });
    for (const input of nonObjects) {
      const generic = validateSchema(optional, input, { coerce: true });
      expect(generic.errors).toEqual([]);
      expect(accepted?.(input)).toEqual({ page: 1 });
      expect(accepted?.(input)).toEqual(generic.data);
    }

    const required = compileAcceptedInput({ id: Uuid }, { coerce: true });
    for (const input of nonObjects) {
      expect(validateSchema({ id: Uuid }, input, { coerce: true }).errors).not.toEqual([]);
      expect(required?.(input)).toBeUndefined();
    }
  });

  it('compiles no field of a base type other than string, number or boolean', () => {
    // A descriptor of another base type: `validateSchema` alone knows what it accepts.
    const ofBaseType = (baseType: string): SchemaDescriptor => ({ ...MinLength(1), baseType });
    expect(compileAcceptedInput({ meta: {} })).toBeUndefined();
    expect(compileAcceptedInput({ when: Date as unknown as SchemaPrimitive })).toBeUndefined();
    expect(compileAcceptedInput({ payload: ofBaseType('object') })).toBeUndefined();
    expect(compileAcceptedInput({ day: ofBaseType('date') })).toBeUndefined();
    expect(compileAcceptedInput({ id: Uuid, day: Optional(ofBaseType('date')) })).toBeUndefined();
    expect(compileAcceptedInput({ title: ofBaseType('string'), done: Boolean })).toBeDefined();
  });

  it('compiles no schema that holds itself, which the walk validates as before', () => {
    const node: SchemaDefinition = { name: String };
    node['children'] = Optional(ArrayOf(node));
    expect(compileAcceptedInput(node)).toBeUndefined();
    const input = { name: 'root', children: [{ name: 'leaf' }] };
    for (let call = 0; call < 3; call++) {
      expect(validateSchema(node, input)).toEqual({ data: input, errors: [] });
    }
  });

  it('leaves an array with holes to validateSchema, which skips the holes', () => {
    const schema = { tags: ArrayOf(String) };
    // biome-ignore lint/suspicious/noSparseArray: the hole is the case under test
    const input = { tags: [, 'a'] };
    expect(compileAcceptedInput(schema)?.(input)).toBeUndefined();
    for (let call = 0; call < 3; call++) {
      expect(validateSchema(schema, input).errors).toEqual([]);
    }
  });

  it('compiles a schema that holds the same nested schema twice', () => {
    const address = { city: String };
    expect(
      compileAcceptedInput({ home: address, work: address })?.({ home: { city: 'a' }, work: { city: 'b' } }),
    ).toEqual({ home: { city: 'a' }, work: { city: 'b' } });
  });

  it('compiles no schema with a value of another base type at any depth', () => {
    expect(compileAcceptedInput({ tags: ArrayOf({}) })).toBeUndefined();
    expect(compileAcceptedInput({ when: { at: Date as unknown as SchemaPrimitive } })).toBeUndefined();
    expect(compileAcceptedInput({ meta: MapOf(String, Date as unknown as SchemaPrimitive) })).toBeUndefined();
  });

  it('returns new arrays and maps, never the input ones', () => {
    const input = { tags: ['a'], prices: { a: 1 } };
    const data = compileAcceptedInput({ tags: ArrayOf(String), prices: MapOf(String, Number) })?.(input);
    expect(data?.['tags']).not.toBe(input.tags);
    expect(Object.getPrototypeOf(data?.['prices'])).toBeNull();
  });
});

describe('validateSchema with a compiled check', () => {
  /** A schema that counts the reads of its keys: the walk reads them on every call, the compiler once. */
  function counted(schema: SchemaDefinition): { schema: SchemaDefinition; reads: () => number } {
    let reads = 0;
    const proxy = new Proxy(schema, {
      ownKeys(target) {
        reads++;
        return Reflect.ownKeys(target);
      },
    });
    return { schema: proxy, reads: () => reads };
  }

  it('walks the schema at the first call, then compiles it once and reuses the check', () => {
    const { schema, reads } = counted({ title: String, done: Optional(Boolean) });
    for (let call = 0; call < 5; call++) {
      expect(validateSchema(schema, { title: 't', done: true })).toEqual({
        data: { title: 't', done: true },
        errors: [],
      });
    }
    // The first call walks, the second compiles: no later call reads the keys again.
    expect(reads()).toBe(2);
  });

  it('reports the errors of the walk for an input the compiled check rejects', () => {
    const schema = { title: String, tags: ArrayOf(Int) };
    const walked = validateSchema(schema, { tags: [1, 'x'] }, { label: 'body' });
    for (let call = 0; call < 3; call++) {
      expect(validateSchema(schema, { tags: [1, 'x'] }, { label: 'body' })).toEqual(walked);
    }
    expect(walked.errors).toEqual([
      { field: 'body.title', message: 'body.title is required' },
      { field: 'body.tags[1]', message: 'body.tags[1] must be of type number' },
    ]);
  });

  it('keeps the checks with and without coercion apart', () => {
    const schema = { page: Int };
    for (let call = 0; call < 3; call++) {
      expect(validateSchema(schema, { page: '2' }, { coerce: true })).toEqual({ data: { page: 2 }, errors: [] });
      expect(validateSchema(schema, { page: '2' }).errors).toHaveLength(1);
    }
  });

  it('returns new data on every call, and one frozen empty errors array for a valid input', () => {
    const schema = { title: String };
    const first = validateSchema(schema, { title: 't' });
    first.data['title'] = 'changed';
    expect(Object.isFrozen(first.errors)).toBe(true);
    expect(() => (first.errors as ValidationError[]).push({ field: 'x', message: 'x' })).toThrow(TypeError);
    for (let call = 0; call < 3; call++) {
      const result = validateSchema(schema, { title: 't' });
      expect(result).toEqual({ data: { title: 't' }, errors: [] });
      // The walk of the first call and the compiled check of the later ones give the same array.
      expect(result.errors).toBe(first.errors);
    }
  });

  it('returns new errors for every rejected input', () => {
    const schema = { title: String };
    for (let call = 0; call < 3; call++) {
      const first = validateSchema(schema, {});
      const second = validateSchema(schema, {});
      expect(first.errors).toEqual([{ field: 'field.title', message: 'field.title is required' }]);
      expect(second.errors).not.toBe(first.errors);
      expect(Object.isFrozen(first.errors)).toBe(false);
    }
  });
});

/** Imports the checks a build would write, as a generated module: no function is built from source. */
async function importBuiltChecks(
  sources: readonly string[],
): Promise<((values: readonly unknown[]) => AcceptedInput)[]> {
  const dir = mkdtempSync(join(tmpdir(), 'built-checks-'));
  try {
    const file = join(dir, 'checks.ts');
    writeFileSync(file, `export const checks = [\n${sources.join(',\n')}\n];\n`);
    return ((await import(file)) as { checks: ((values: readonly unknown[]) => AcceptedInput)[] }).checks;
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

/** Runs `action` with the global Function constructor refusing to build anything. */
function withoutFunctionFromSource<T>(action: () => T): T {
  const original = globalThis.Function;
  globalThis.Function = new Proxy(original, {
    construct() {
      throw new Error('a function was built from source');
    },
    apply() {
      throw new Error('a function was built from source');
    },
  });
  try {
    return action();
  } finally {
    globalThis.Function = original;
  }
}

describe('checks written at build', () => {
  specTest(
    'a typed check written at build accepts what the compiled validator accepts, with the same data',
    {
      feature: 'typescript/declarative-schema',
      requirement: 'build-time-checks',
      check: 'a-build-time-check-agrees-with-the-compiled-validator',
    },
    async () => {
      const emitted = cases.map(({ schema, coerce }) => emitAcceptedInput(schema, { coerce, typed: true }));
      const factories = await importBuiltChecks(emitted.map((e) => e?.source ?? 'undefined'));
      cases.forEach(({ schema, coerce, inputs }, index) => {
        const source = emitted[index] as NonNullable<(typeof emitted)[number]>;
        // The typed source has the digest of the plain one.
        expect(source.digest).toBe(emitAcceptedInput(schema, { coerce })?.digest as string);
        const built: BuiltCheck = { digest: source.digest, create: factories[index] };
        const accepted = bindAcceptedInput(schema, built, { coerce }) as AcceptedInput;
        const compiled = compileAcceptedInput(schema, { coerce }) as AcceptedInput;
        for (const input of inputs) expect(accepted(input)).toEqual(compiled(input));
      });
    },
  );

  specTest(
    'a check written at build is bound at start without building a function from source',
    {
      feature: 'typescript/declarative-schema',
      requirement: 'build-time-checks',
      check: 'a-build-time-check-builds-no-function-from-source',
    },
    async () => {
      const schema = { email: Email, name: Constrained(MinLength(1)), age: Default(Int, 7) };
      const emitted = emitAcceptedInput(schema) as NonNullable<ReturnType<typeof emitAcceptedInput>>;
      const [create] = await importBuiltChecks([emitted.source]);
      const accepted = withoutFunctionFromSource(() =>
        bindAcceptedInput(schema, { digest: emitted.digest, create }),
      ) as AcceptedInput;
      expect(accepted({ email: 'a@b.co', name: 'n' })).toEqual({ email: 'a@b.co', name: 'n', age: 7 });
      expect(accepted({ email: 'nope', name: 'n' })).toBeUndefined();
    },
  );

  specTest(
    'a check written for another schema is refused, and the schema is compiled again',
    {
      feature: 'typescript/declarative-schema',
      requirement: 'build-time-checks',
      check: 'a-check-emitted-for-another-schema-is-refused',
    },
    async () => {
      const before = { name: String };
      const after = { name: Constrained(MinLength(3)) };
      const emitted = emitAcceptedInput(before) as NonNullable<ReturnType<typeof emitAcceptedInput>>;
      const [create] = await importBuiltChecks([emitted.source]);
      expect(emitAcceptedInput(after)?.digest).not.toBe(emitted.digest);
      const accepted = bindAcceptedInput(after, { digest: emitted.digest, create }) as AcceptedInput;
      // The stale check would accept a short name; the schema of today refuses it.
      expect(accepted({ name: 'ab' })).toBeUndefined();
      expect(accepted({ name: 'abc' })).toEqual({ name: 'abc' });
    },
  );
});

describe('checks written at build, bound to the values of today', () => {
  it('reads the bound of a length constraint from the schema it is bound to, not the one it was written for', async () => {
    const built = emitAcceptedInput({ name: Constrained(MinLength(1)) }) as NonNullable<
      ReturnType<typeof emitAcceptedInput>
    >;
    const today = { name: Constrained(MinLength(3)) };
    // The same code: only the bound, a value, differs.
    expect(emitAcceptedInput(today)?.digest).toBe(built.digest);
    const [create] = await importBuiltChecks([built.source]);
    const accepted = bindAcceptedInput(today, { digest: built.digest, create }) as AcceptedInput;
    expect(accepted({ name: 'ab' })).toBeUndefined();
    expect(accepted({ name: 'abc' })).toEqual({ name: 'abc' });
  });
});

describe('compileSchema', () => {
  specTest(
    'check says whether validateSchema accepts the value',
    {
      feature: 'typescript/declarative-schema',
      requirement: 'compiled-schema',
      check: 'check-agrees-with-validate-schema',
    },
    () => {
      for (const { schema, coerce, inputs } of cases) {
        const compiled = compileSchema(schema, { coerce });
        for (const input of inputs) expect(compiled.check(input)).toBe(walk(schema, input, coerce).errors.length === 0);
      }
      // A schema the compiled check does not cover is checked by the walk.
      const dated = compileSchema({ at: Date as unknown as SchemaPrimitive });
      expect(dated.check({ at: new Date() })).toBe(
        validateSchema({ at: Date as unknown as SchemaPrimitive }, { at: new Date() }).errors.length === 0,
      );
    },
  );

  specTest(
    'errors lists the errors validateSchema reports',
    {
      feature: 'typescript/declarative-schema',
      requirement: 'compiled-schema',
      check: 'errors-are-the-errors-validate-schema-reports',
    },
    () => {
      for (const { schema, coerce, inputs } of cases) {
        const compiled = compileSchema(schema, { coerce, label: 'item' });
        for (const input of inputs) {
          expect(compiled.errors(input)).toEqual(
            validateSchema({ ...schema }, input, { coerce, label: 'item' }).errors,
          );
        }
      }
      const valid = compileSchema({ title: String }).errors({ title: 't' });
      expect(valid).toHaveLength(0);
      expect(Object.isFrozen(valid)).toBe(true);
    },
  );
});

describe('validateSchema with compile: false', () => {
  it('validates with the walk alone, and compiles no check for the schema', () => {
    const schema = { title: String, count: Default(Int, 1) };
    const original = globalThis.Function;
    let built = 0;
    globalThis.Function = new Proxy(original, {
      construct(target, args) {
        if (args.some((arg) => typeof arg === 'string' && arg.includes('acceptedInput'))) built++;
        return Reflect.construct(target, args);
      },
    });
    try {
      for (let i = 0; i < 3; i++) {
        expect(validateSchema(schema, { title: 't' }, { compile: false })).toEqual({
          data: { title: 't', count: 1 },
          errors: [],
        });
      }
      expect(validateSchema(schema, {}, { compile: false }).errors).toHaveLength(1);
    } finally {
      globalThis.Function = original;
    }
    expect(built).toBe(0);
  });
});
