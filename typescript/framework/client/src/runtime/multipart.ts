import { ClientRequestEncodingError } from './errors';

/**
 * Multipart request bodies.
 *
 * A multipart operation's body is a flat record: each file is a `Blob`, each
 * other field a scalar, and a list sends every item as its own part under the
 * field's name. A part carries no JSON: a scalar travels as its text, the way
 * the provider reads a form field.
 */

/** A value one part of a multipart body can carry. */
export type MultipartValue = Blob | string | number | bigint | boolean;

/** Build the `FormData` a generated multipart method sends; the runtime then lets `fetch` write its boundary. */
export function multipartBody(
  body: Readonly<Record<string, MultipartValue | readonly MultipartValue[] | null | undefined>> | undefined,
): FormData {
  const form = new FormData();
  for (const [name, value] of Object.entries(body ?? {})) {
    if (value === undefined || value === null) continue;
    for (const item of Array.isArray(value) ? value : [value]) appendPart(form, name, item);
  }
  return form;
}

function appendPart(form: FormData, name: string, value: unknown): void {
  if (value instanceof Blob) {
    form.append(name, value);
    return;
  }
  if (
    typeof value === 'string' ||
    typeof value === 'number' ||
    typeof value === 'bigint' ||
    typeof value === 'boolean'
  ) {
    form.append(name, String(value));
    return;
  }
  throw new ClientRequestEncodingError(`multipart field ${JSON.stringify(name)} is not a file or a scalar`);
}
