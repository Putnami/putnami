import {
  detectFileType,
  FILE_HEAD_BYTES,
  type FileMeta,
  HttpException,
  isNestedSchema,
  isSchemaDescriptor,
  matchesFileType,
  type SchemaDefinition,
  type SchemaPrimitive,
  type ValidationError,
} from '@putnami/runtime';
import { FORM_DATA } from '../../http/http-context.builder';
import type { BodyContentType } from './endpoint.types';
import { validationFailure } from './validate';

/**
 * Uploaded files of a multipart body.
 *
 * `File()` is checked in two steps. Its presence, its `Blob` type and its byte
 * bound are synchronous, so they run with the rest of the body schema. Its
 * media type is read from the file's leading bytes, which is a read of the
 * part, so it runs after: only a body the schema already accepts pays for it.
 */

/** One file field of a body schema: a single part, or a list of parts. */
export interface FileField {
  readonly key: string;
  readonly file: FileMeta;
  readonly list: boolean;
}

function fileMetaOf(prop: SchemaPrimitive | undefined): FileMeta | undefined {
  return isSchemaDescriptor(prop) ? prop.file : undefined;
}

/** The file fields at the top of a body schema; empty when it declares none. */
export function fileFieldsOf(schema: SchemaDefinition): FileField[] {
  const fields: FileField[] = [];
  for (const [key, prop] of Object.entries(schema)) {
    const single = fileMetaOf(prop);
    if (single) {
      fields.push({ key, file: single, list: false });
      continue;
    }
    const items = isSchemaDescriptor(prop) && prop.array ? fileMetaOf(prop.items) : undefined;
    if (items) fields.push({ key, file: items, list: true });
  }
  return fields;
}

/** Whether a File appears anywhere under a schema, nested objects and maps included. */
function containsFile(prop: SchemaPrimitive | undefined): boolean {
  if (prop === undefined) return false;
  if (isSchemaDescriptor(prop)) {
    if (prop.file) return true;
    return (
      containsFile(prop.items) || containsFile(prop.mapValue) || (prop.schema ? containsAnyFile(prop.schema) : false)
    );
  }
  return isNestedSchema(prop) ? containsAnyFile(prop) : false;
}

function containsAnyFile(schema: SchemaDefinition): boolean {
  return Object.values(schema).some(containsFile);
}

/**
 * The content type a body schema is parsed under: a body with a File field is
 * multipart unless it says otherwise, and a File outside a multipart body, or
 * below its top level, is refused where it is declared. A multipart part is a
 * scalar, a file or a list of them: a nested object or a map has no form
 * encoding, so a multipart body declaring one is refused too.
 */
export function resolveBodyContentType(
  schema: SchemaDefinition,
  declared: BodyContentType | undefined,
): BodyContentType | undefined {
  const topLevel = fileFieldsOf(schema);
  const nested = Object.entries(schema).some(
    ([key, prop]) => !topLevel.some((field) => field.key === key) && containsFile(prop),
  );
  if (nested) {
    throw new Error('File() is a part of a multipart body: declare it at the top level of the body, or in ArrayOf()');
  }
  const resolved = topLevel.length > 0 ? 'multipart/form-data' : declared;
  if (topLevel.length > 0 && declared !== undefined && declared !== 'multipart/form-data') {
    throw new Error(`File() travels only in a multipart/form-data body, not ${declared}`);
  }
  if (resolved === 'multipart/form-data') {
    for (const [key, prop] of Object.entries(schema)) {
      if (!isFormPart(prop)) {
        throw new Error(
          `multipart body field ${JSON.stringify(key)} is a nested object or a map; a part is a scalar, a File or a list of them`,
        );
      }
    }
  }
  return resolved;
}

/** Whether a field has a form encoding: a scalar, a file, or a list of either. */
function isFormPart(prop: SchemaPrimitive): boolean {
  if (isNestedSchema(prop)) return false;
  if (!isSchemaDescriptor(prop)) return true;
  if (prop.map || prop.schema) return false;
  if (prop.array)
    return (
      prop.items !== undefined &&
      !isNestedSchema(prop.items) &&
      !(isSchemaDescriptor(prop.items) && (prop.items.array || prop.items.map || prop.items.schema))
    );
  return true;
}

/** Refuse a File in a slot that is not a multipart body: it has no representation there. */
export function assertNoFile(schema: SchemaDefinition | undefined, slot: string): void {
  if (schema && containsAnyFile(schema)) {
    throw new Error(`File() is a part of a multipart request body; ${slot} cannot declare one`);
  }
}

/** Whether a body content type is a form, whose values arrive as strings. */
export function isFormContentType(contentType: BodyContentType | undefined): boolean {
  return contentType === 'application/x-www-form-urlencoded' || contentType === 'multipart/form-data';
}

/**
 * What a body schema asks of a parsed form, computed once per route: the
 * list fields, which read every part of their name, and the file fields. A
 * route whose schema declares neither pays nothing per request.
 */
export interface UploadPlan {
  readonly lists: readonly string[];
  readonly files: readonly FileField[];
}

/** The upload plan of a body schema, or `undefined` when it has no list and no file field. */
export function uploadPlanOf(schema: SchemaDefinition): UploadPlan | undefined {
  const lists = Object.entries(schema)
    .filter(([, prop]) => isSchemaDescriptor(prop) && prop.array)
    .map(([key]) => key);
  const files = fileFieldsOf(schema);
  return lists.length > 0 || files.length > 0 ? { lists, files } : undefined;
}

/** The part a browser sends for a file input left empty: no name, no content. */
function isEmptyFilePart(value: unknown): boolean {
  if (!(value instanceof Blob) || value.size !== 0) return false;
  // A runtime may parse a part with an empty filename as a nameless Blob.
  const name = (value as { name?: unknown }).name;
  return typeof name !== 'string' || name === '';
}

/**
 * Check a parsed form against its schema with `validate`, refusing a repeated
 * name on a single-value field: the form keeps every value of a repeated
 * name, and a field that holds one value cannot tell which of them the caller
 * meant. A list field, a single file field, which has its own rule, and a
 * name the schema does not declare are left to `validate`. A repeat is
 * reported together with the schema's errors on the other fields: `validate`
 * then reads each repeated field as its first value. `input` is what
 * `validate` reads, `raw` shaped for the schema; a body that is not a form
 * costs one lookup.
 */
export function checkFormFields<T>(
  schema: SchemaDefinition,
  raw: unknown,
  validate: (input: unknown) => T,
  input: unknown = raw,
): T {
  if (typeof raw !== 'object' || raw === null || !(FORM_DATA in raw)) return validate(input);
  const record = raw as Record<string, unknown>;
  const repeated: string[] = [];
  for (const key in record) {
    if (!Array.isArray(record[key]) || !Object.hasOwn(schema, key)) continue;
    const prop = schema[key];
    if (isSchemaDescriptor(prop) && (prop.array || prop.file)) continue;
    repeated.push(key);
  }
  if (repeated.length === 0) return validate(input);
  const single: Record<string, unknown> = { ...(input as Record<string, unknown>) };
  for (const key of repeated) single[key] = (record[key] as unknown[])[0];
  const errors: ValidationError[] = repeated.map((key) => ({
    field: `body.${key}`,
    message: `body.${key} must be a single value`,
  }));
  try {
    validate(single);
  } catch (error) {
    const others = (error instanceof HttpException ? (error.getResponse() as { errors?: unknown }) : undefined)?.errors;
    if (!Array.isArray(others)) throw error;
    const fields = new Set(errors.map((e) => e.field));
    for (const other of others as ValidationError[]) if (!fields.has(other.field)) errors.push(other);
  }
  throw validationFailure(errors);
}

/**
 * Shape a parsed form for its schema. A list field reads every value of its
 * name, and a single part is a list of one. The empty part a browser sends
 * for a file input left empty is no file at all.
 */
export function shapeFormInput(plan: UploadPlan, raw: unknown): unknown {
  if (typeof raw !== 'object' || raw === null) return raw;
  const form = (raw as { [FORM_DATA]?: FormData })[FORM_DATA];
  if (!form) return raw;
  const shaped: Record<string, unknown> = { ...(raw as Record<string, unknown>) };
  for (const key of plan.lists) {
    if (form.has(key)) shaped[key] = form.getAll(key);
  }
  for (const field of plan.files) {
    // A single-file field sent twice is ambiguous: neither part is the file.
    if (!field.list && form.getAll(field.key).filter((part) => !isEmptyFilePart(part)).length > 1) {
      const path = `body.${field.key}`;
      throw validationFailure([{ field: path, message: `${path} must be a single file` }]);
    }
    let value = shaped[field.key];
    if (!field.list && Array.isArray(value)) {
      // One file beside the empty part of a file input left empty reads as that file.
      value = value.find((part) => !isEmptyFilePart(part)) ?? value[0];
      shaped[field.key] = value;
    }
    if (field.list && Array.isArray(value)) {
      const parts = value.filter((part) => !isEmptyFilePart(part));
      if (parts.length > 0) shaped[field.key] = parts;
      else delete shaped[field.key];
    } else if (isEmptyFilePart(value)) {
      delete shaped[field.key];
    }
  }
  return shaped;
}

/**
 * Check the media type of each validated file from its leading bytes, and
 * name every field path whose content matches none of its declared types.
 */
export async function checkUploadedFileTypes(
  fields: readonly FileField[],
  data: Record<string, unknown>,
): Promise<ValidationError[]> {
  const checks: Promise<ValidationError | undefined>[] = [];
  for (const field of fields) {
    if (field.file.types.length === 0) continue;
    const value = data[field.key];
    if (field.list && Array.isArray(value)) {
      value.forEach((item, index) => {
        checks.push(checkFileType(field.file, item, `body.${field.key}[${index}]`));
      });
    } else if (!field.list && value !== undefined) {
      checks.push(checkFileType(field.file, value, `body.${field.key}`));
    }
  }
  if (checks.length === 0) return [];
  return (await Promise.all(checks)).filter((error): error is ValidationError => error !== undefined);
}

async function checkFileType(file: FileMeta, value: unknown, path: string): Promise<ValidationError | undefined> {
  if (!(value instanceof Blob)) return undefined;
  const head = new Uint8Array(await value.slice(0, FILE_HEAD_BYTES).arrayBuffer());
  const detected = file.detect?.(head) ?? detectFileType(head);
  if (detected !== undefined && matchesFileType(detected, file.types)) return undefined;
  return { field: path, message: `${path} must be a file of type ${file.types.join(', ')}` };
}
