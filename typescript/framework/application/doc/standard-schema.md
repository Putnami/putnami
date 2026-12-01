# Standard Schema validators

`.params()`, `.query()`, `.headers()`, `.cookies()`, `.body()` and `.returns()` accept a
[Standard Schema](https://standardschema.dev) validator in place of a native
schema. Zod 4 and Valibot 1 are tested; another library that implements the
Standard Schema and Standard JSON Schema interfaces works the same way. The validator types the handler's
context, validates the request itself, and publishes its JSON Schema in the
OpenAPI document and the generated client.

```typescript
import { endpoint } from '@putnami/application';
import { z } from 'zod';

export default endpoint()
  .params(z.object({ id: z.coerce.number().int() }))
  .query(z.object({ verbose: z.enum(['yes', 'no']).optional() }))
  .body(z.object({ name: z.string().min(1), tags: z.array(z.string()).default([]) }))
  .returns(z.object({ id: z.number(), name: z.string() }))
  .handle(async (ctx) => {
    const { name } = await ctx.body(); // { name: string; tags: string[] }
    return { id: ctx.params.id, name }; // ctx.params.id: number
  });
```

A slot holds one schema: a native one or a validator, and the last call wins.
Slots mix freely, such as native params with a Zod body.

## What the request reaches

| Slot | The validator receives | The handler reads |
|------|------------------------|-------------------|
| `.params()` | The path parameters, as strings | `ctx.params` |
| `.query()` | The query parameters, as strings | `ctx.queryParams()` |
| `.headers()` | Every request header, as a string keyed by its lowercase name | `ctx.headerParams()` |
| `.cookies()` | Every request cookie, as a string; a signed one once verified | `ctx.cookieParams()` |
| `.body()` | The parsed body: JSON, or form fields as strings | `await ctx.body()` |
| `.returns()` | The handler's result, in development only | — |

Params, query, headers and cookies reach the validator as raw strings: coerce them in the
validator (`z.coerce.number()`, `v.pipe(v.string(), v.transform(Number))`).
The validator's output replaces the slot, so a default or a transform is what
the handler reads.

A rejected input answers 400, as a native schema does, with one error per
issue: its `field` is the slot followed by the issue's path
(`body.items[1].qty`). An asynchronous validator (Zod's async refinements)
delays the handler until it settles; a synchronous one costs no promise.

A `.returns()` validator checks the handler's result in development and logs
a mismatch, like a native `returns` schema; production runs no check.

## The published contract

The OpenAPI document and the generated client read the validator's JSON
Schema through the [Standard JSON Schema](https://standardschema.dev/json-schema)
interface, where the document is built: at build time, and when the
`openapi()` plugin builds its document at startup ([ADR 0010](adr/0010-a-standard-schema-validator-publishes-the-json-schema-it-declares.md)):
the `input` schema for params, query, headers and body, the `output` schema for
`returns`. Zod 4 implements it on every schema. A Valibot schema is wrapped
once:

```typescript
import { endpoint } from '@putnami/application';
import { toStandardJsonSchema } from '@valibot/to-json-schema';
import * as v from 'valibot';

const Order = toStandardJsonSchema(v.object({ title: v.string(), count: v.optional(v.number(), 1) }));

export default endpoint()
  .body(Order)
  .handle(async (ctx) => {
    const { title, count } = await ctx.body(); // { title: string; count: number }
    return { title, count };
  });
```

Params, query, headers and cookies publish one parameter per property, so their validator
describes an object. A headers validator names its properties in lowercase, the names it
receives: publication refuses a mixed-case one, which would never match a request. Publication fails, naming the route, when:

- the validator does not implement the Standard JSON Schema interface;
- the library cannot convert it, such as a Zod `transform` in `returns`;
- in a first-party document (`api({ client })`), the schema uses a keyword
  the client contract cannot carry: `multipleOf`, `not`, a tuple, a
  recursive schema, an intersection, or a union whose
  branches may overlap.

A generated client decodes a union value to exactly one branch, so a
first-party document publishes a union (`anyOf`) as `oneOf` only when its
branches are provably disjoint: each of another JSON type, enums of distinct
values, or objects told apart by a required property of distinct values
(`z.discriminatedUnion`). Nested unions are flattened first, and a branch's
null is published on the union node, where a generated client reads it:
`z.union([z.string().nullable(), z.number()])` publishes as a nullable
`oneOf` of a string and a number. `z.union([z.literal('auto'), z.string()])`,
whose branches both accept `'auto'`, is refused. A document without a client
contract keeps `anyOf` and the other keywords OpenAPI 3.0 defines
(`multipleOf`, `not`, `minProperties`, `maxProperties`, `allOf`); it drops a
tuple, which OpenAPI 3.0 cannot express.

`const` is published as a one-value `enum`, and a value the validator
accepts whatever it is (`z.unknown()`) as an opaque JSON value. An integer
carries its width as a native `Int` does: `z.int32()` publishes as `int32`
and a generated client reads it as a `number`; `z.int()`, bounded to the
safe-integer range, publishes as `int64`, which a generated client reads as a
`bigint`, like a native `Int`.

## Limits

- Stream endpoints (`Stream()`), `.headers()`, `.response()` and
  `.mayThrowDetails()` take native schemas only.
- A protobuf descriptor (`proto()`, gRPC, Connect) cannot carry a validator:
  its generation fails on such an endpoint. Declare the slots with native
  schemas to serve the operation over gRPC or Connect.

## Cost

The framework carries the Standard Schema interfaces as its own types, with no
dependency, and imports no validator library: an application loads Zod or Valibot only when its own
code imports it. The framework's own Standard Schema modules load with the
package, but the request path of an endpoint that declares no validator runs
nothing new and keeps the compiled native validation. An endpoint that
declares one pays its library's validation. `bench/standard-schema/standard-schema-cpu.ts` measures the CPU per request of
one operation validated natively, with Zod and with Valibot: params, query and
a three-field JSON body, the server in production mode on its own CPU, a
separate load process, 3 rounds of 10 s with the route order rotated.

| Validation | CPU per request | Rounds |
|------------|-----------------|--------|
| Native, compiled | 18.0 µs | 16.3, 18.9, 18.0 |
| Zod 4.6 | 18.3 µs | 17.3, 18.3, 24.1 |
| Valibot 1.5 | 19.3 µs | 19.3, 19.0, 20.5 |

Measured on Bun 1.4.5, a shared 4 vCPU Intel Xeon @ 2.10 GHz, highest load1
3.1. The rounds of one route spread over several microseconds on this
host, wider than the differences between the medians: the three paths cost
the same order of CPU for this operation, and this run ranks none of them.
