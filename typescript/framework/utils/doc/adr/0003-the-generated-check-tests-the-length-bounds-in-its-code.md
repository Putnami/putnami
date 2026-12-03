# ADR 0003 — The generated check tests the length bounds in its code

- **Status**: accepted
- **Scope**: `@putnami/utils` (`typescript/framework/utils`),
  `src/shared/schema/schema.ts` and `src/shared/schema/validate.ts`; extends
  [ADR 0002](0002-a-server-runtime-generates-the-accepted-input-check.md).

## Context

The check that ADR 0002 generates calls each constraint of a field:
`if (!k0.validate(s2)) return undefined;`. The `validate` of `MinLength` is
one closure code for each `MinLength` of each schema, and the walk also calls
it, with the values it rejects. JavaScriptCore keeps one profile for that
code. So the generated check of one field inherits the calls of all the
others.

## Decision

1. **The generated check writes the bound of `MinLength` and `MaxLength` in
   its code**, with the expression of their `validate`. The bound and
   `codePointLength` are constants: no schema value enters the code
   (ADR 0002).
2. **By identity, not by name.** `MinLength` and `MaxLength` record each
   constraint they build in a module `WeakMap`. A constraint built
   elsewhere, even one named `minLength`, is called.
3. **On a string only.** The check writes the bound only when the base type
   of the scalar is `string`. The base type test before it then makes sure
   that the value is a string, as the `typeof` test of `validate` does.
4. **The closure tree and the walk do not change**: they call `validate`.

## Consequences

- A change to the expression of `MinLength` or `MaxLength` needs the same
  change in `emitLengthTest`. The parity suite fails until both agree.
- The items of the bench route `POST /tasks/check`: 1 000 items of
  `{ title: Constrained(MinLength(1), MaxLength(200)), done: Optional(Boolean) }`,
  900 valid, read from JSON, validated with `validateSchema`. Mac M1 Pro, Bun
  1.4.5. Metric: instructions retired per item, whole process
  (`proc_pid_rusage`), 5 rounds, order flipped each round, branch minus main:

  | Case | main | branch | paired difference: median, mean (min..max) |
  |---|---|---|---|
  | the generated check, called directly | 159 | 153 | −5, −5.8 (−10..−4) |
  | `validateSchema`, valid items, after a warm-up on all items | 384 | 367 | −20, −28.8 (−84..−3) |
  | `validateSchema`, all items | 927 | 898 | −33, −29.8 (−39..−14) |

- Tests: `test/accepted-input.test.ts` runs both forms of the check on length
  bounds, surrogate pairs and lone surrogates, and checks that a constraint
  named `minLength` that `MinLength` did not build runs its own `validate`.
