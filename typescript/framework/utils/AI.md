# @putnami/utils

Shared utilities used across the Putnami framework. No internal dependencies.

## Methods

| Import | Holds |
|--------|-------|
| `@putnami/utils` | String, object, array, URL and HTML helpers; type guards and assertions; the schema vocabulary (`String`, `Uuid`, `Optional(T)`, …) the framework re-exports. Browser-safe, the server build adds the Bun helpers |
| `@putnami/utils/hooks` | Server only: the JSONL hook protocol, `HookContext` / `HookEvent`, the event emitters and the command runner the extension system uses |

## Structure

- **Shared** — helpers safe for both browser and server
- **Server** — Bun-specific utilities
- **Client** — browser-specific utilities

## Exports

Import from `@putnami/utils`:

- String/object utilities
- Type guards and assertion helpers
- Schema validation helpers, and the Standard Schema ones: `isStandardSchema(value)`, `hasStandardJsonSchema(validator)`, `validateStandard(validator, value, label)` and the `StandardSchemaV1` and `StandardJSONSchemaV1` types (copied from the specification, no dependency)
- Browser/server conditional exports (auto-resolved by bundler)

Import from `@putnami/utils/hooks` (server only):

- JSONL hook protocol — event emitters, command runner, and `HookContext`/`HookEvent` types (used by the extension system)

## Detailed Documentation

See `doc/` folder:
- `overview.md` — package structure
- `api-reference.md` — exported utilities
- `browser-vs-server.md` — conditional exports

## Maintained contract

This public package is `stable` in the workspace [support
catalog](../../../putnami.support.json). It owns the schema vocabulary the rest
of the framework re-exports; its behavior is defined by the
[declarative-schema specification](specs/declarative-schema.json).
Two rules govern every change here: a module under `src/shared` may not import a
Node built-in, because that import reaches every browser consumer; and the
compiled validator delegates any case it cannot reproduce exactly rather than
approximating it. On a server runtime, `compileAcceptedInput` generates its check
with `new Function` from the source `emitAcceptedInput` writes; a build writes the
same source into generated modules, and `bindAcceptedInput` binds it to the
schema at start with no function built from source, refusing a check whose
digest is another schema's. The closure tree in `validate.ts` stays the reference
form, and a change to one needs the same change in the other. `compileSchema` is
the public compiled check (`check`, `errors`) a service uses on its own data. Before v1.0, follow the workspace
[migration-based compatibility policy](../../../RELEASE.md); do not infer strict
compatibility between every `0.x` minor.
