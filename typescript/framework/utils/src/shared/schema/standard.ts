import type { StandardJSONSchemaV1, StandardSchemaV1 } from '@standard-schema/spec';
import type { ValidationError } from './validate';

export type { StandardJSONSchemaV1, StandardSchemaV1 };

/** The output type a Standard Schema validator produces: what a handler reads. */
export type InferStandardOutput<T extends StandardSchemaV1> = StandardSchemaV1.InferOutput<T>;

/** A Standard Schema validator that also converts itself to JSON Schema. */
export type StandardJsonSchemaValidator = StandardSchemaV1 & StandardJSONSchemaV1;

/**
 * Whether a value is a Standard Schema validator (Zod, Valibot, …):
 * it carries `~standard` at version 1 with a `validate` function. A native
 * schema is a plain record of constructors and descriptors, so it never does.
 */
export function isStandardSchema(value: unknown): value is StandardSchemaV1 {
  if ((typeof value !== 'object' && typeof value !== 'function') || value === null) return false;
  const props = (value as { '~standard'?: unknown })['~standard'];
  return (
    typeof props === 'object' &&
    props !== null &&
    (props as { version?: unknown }).version === 1 &&
    typeof (props as { validate?: unknown }).validate === 'function'
  );
}

/** Whether a Standard Schema validator implements the Standard JSON Schema interface. */
export function hasStandardJsonSchema(value: StandardSchemaV1): value is StandardJsonSchemaValidator {
  const converter = (value['~standard'] as { jsonSchema?: unknown }).jsonSchema;
  return (
    typeof converter === 'object' &&
    converter !== null &&
    typeof (converter as { input?: unknown }).input === 'function' &&
    typeof (converter as { output?: unknown }).output === 'function'
  );
}

/** What a Standard Schema validation settles to: the output value, or one error per issue. */
export type StandardOutcome =
  | { readonly value: unknown; readonly errors?: undefined }
  | { readonly value?: undefined; readonly errors: ValidationError[] };

/**
 * Validate a value with a Standard Schema validator. The outcome is
 * synchronous when the validator answers synchronously, so a caller that
 * needs no promise pays for none. Each issue becomes one
 * {@link ValidationError} whose field is the label followed by the issue's
 * path, in the notation the native validator uses (`body.items[0].name`).
 */
export function validateStandard(
  schema: StandardSchemaV1,
  value: unknown,
  label: string,
): StandardOutcome | Promise<StandardOutcome> {
  const result = schema['~standard'].validate(value);
  if (result instanceof Promise) return result.then((settled) => standardOutcome(settled, label));
  return standardOutcome(result, label);
}

function standardOutcome(result: StandardSchemaV1.Result<unknown>, label: string): StandardOutcome {
  if (!result.issues) return { value: result.value };
  return { errors: standardIssueErrors(result.issues, label) };
}

/** One {@link ValidationError} per Standard Schema issue, its field the issue's path under the label. */
export function standardIssueErrors(issues: readonly StandardSchemaV1.Issue[], label: string): ValidationError[] {
  const errors: ValidationError[] = [];
  for (const issue of issues) {
    let field = label;
    for (const segment of issue.path ?? []) {
      const key = typeof segment === 'object' && segment !== null ? segment.key : segment;
      field += typeof key === 'number' ? `[${key}]` : `.${String(key)}`;
    }
    errors.push({ field, message: `${field}: ${issue.message}` });
  }
  return errors;
}
